package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

type auditRecord struct {
	action, username string
	metadata         map[string]any
}

type pushTokenCommandEnv struct {
	*pushTestEnv
	cmd      *pushTokenCommand
	roles    map[string][]string
	mmErr    string
	audits   []auditRecord
	execUser string
}

func newPushTokenCommandEnv(t *testing.T) *pushTokenCommandEnv {
	t.Helper()
	e := &pushTokenCommandEnv{
		pushTestEnv: newPushTestEnv(t, nil),
		roles:       map[string][]string{pushTestBoss: {"boss"}, "alice": {"member"}, "chief": {"ceo"}},
		execUser:    "ops-yamada",
	}
	e.cmd = &pushTokenCommand{
		store: e.store,
		roles: func(_ context.Context, u string) ([]string, error) { return e.roles[u], nil },
		mmReady: func(_ context.Context, u string) (bool, string) {
			if e.mmErr != "" {
				return false, e.mmErr
			}
			return true, ""
		},
		audit: func(_ context.Context, action, username string, m map[string]any) error {
			e.audits = append(e.audits, auditRecord{action, username, m})
			return nil
		},
		now:      func() time.Time { return time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC) },
		executor: func() string { return e.execUser },
	}
	return e
}

func (e *pushTokenCommandEnv) exec(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	opts, code := parsePushTokenFlags(args, &errb)
	if code >= 0 {
		return code, out.String(), errb.String()
	}
	if opts.generateOnly {
		return runPushTokenGenerateOnly(&out, &errb), out.String(), errb.String()
	}
	return e.cmd.run(context.Background(), opts, &out, &errb), out.String(), errb.String()
}

var pushTokenLine = regexp.MustCompile(`^cpush_[A-Za-z0-9_-]{43}\n$`)

func TestPushTokenCommandIssues(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	code, stdout, stderr := e.exec(t, "-user", pushTestBoss)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if !pushTokenLine.MatchString(stdout) {
		t.Fatalf("stdout 必须恰好是令牌一行,实际 %q", stdout)
	}
	token := strings.TrimSpace(stdout)
	if strings.Contains(stderr, token) {
		t.Fatal("stderr 里不许出现令牌明文")
	}
	sub, _, _ := e.store.Get(context.Background(), pushTestBoss)
	sum := sha256.Sum256([]byte(token))
	if sub.TokenHash != hex.EncodeToString(sum[:]) || !sub.Enabled {
		t.Fatalf("库里应是 sha256 且推送已开: %+v", sub)
	}
	if strings.Contains(sub.TokenHash+sub.TokenHint, token[len("cpush_"):len("cpush_")+20]) {
		t.Fatal("库里不许出现令牌明文")
	}
	if len(e.audits) != 1 || e.audits[0].action != "chat.push.token_issued" || e.audits[0].metadata["issued_by"] != "cli:ops-yamada" {
		t.Fatalf("审计 = %+v", e.audits)
	}
	for _, v := range e.audits[0].metadata {
		if s, ok := v.(string); ok && (strings.Contains(s, token) || s == sub.TokenHash) {
			t.Fatal("审计里不许出现令牌或哈希")
		}
	}

	conn, _, err := e.dial(t, token, "")
	if err != nil {
		t.Fatalf("命令签发的令牌应能连上: %v", err)
	}
	conn.Close()
}

func TestPushTokenCommandRejectsNonBoss(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	for _, u := range []string{"alice", "nobody"} {
		code, stdout, stderr := e.exec(t, "-user", u)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "不是 boss/ceo") {
			t.Fatalf("%s 应被拒: exit=%d stdout=%q stderr=%s", u, code, stdout, stderr)
		}
	}
	if len(e.store.rows) != 0 || len(e.audits) != 0 {
		t.Fatalf("被拒时不该写库或审计: %v %v", e.store.rows, e.audits)
	}
	if code, _, stderr := e.exec(t, "-user", "chief"); code != 0 {
		t.Fatalf("ceo 应能签发: %s", stderr)
	}
}

func TestPushTokenCommandRejectsWhenMMNotReady(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	e.mmErr = "Mattermost 令牌不可用（可能已过期或被吊销）"
	code, stdout, stderr := e.exec(t, "-user", pushTestBoss)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "已过期或被吊销") || !strings.Contains(stderr, "jclaw-set-boss-mm-token") {
		t.Fatalf("MM 未就绪应拒并说明: exit=%d stderr=%s", code, stderr)
	}
	if sub, _, _ := e.store.Get(context.Background(), pushTestBoss); sub.TokenHash != "" || sub.Enabled {
		t.Fatalf("被拒时不该写库: %+v", sub)
	}
}

func TestPushTokenCommandRotate(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	_, first, _ := e.exec(t, "-user", pushTestBoss)
	oldToken := strings.TrimSpace(first)
	before, _, _ := e.store.Get(context.Background(), pushTestBoss)

	code, stdout, stderr := e.exec(t, "-user", pushTestBoss)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "-rotate") || !strings.Contains(stderr, before.TokenHint) {
		t.Fatalf("已有令牌不带 -rotate 应拒并显示 hint: exit=%d stderr=%s", code, stderr)
	}
	if after, _, _ := e.store.Get(context.Background(), pushTestBoss); after.TokenHash != before.TokenHash {
		t.Fatal("被拒时令牌不该变")
	}

	conn, _, err := e.dial(t, oldToken, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	readPushFrame(t, conn)

	code, stdout, stderr = e.exec(t, "-user", pushTestBoss, "-rotate")
	if code != 0 || !pushTokenLine.MatchString(stdout) || strings.TrimSpace(stdout) == oldToken {
		t.Fatalf("-rotate 应签发新令牌: exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}
	if e.audits[len(e.audits)-1].action != "chat.push.token_rotated" {
		t.Fatalf("审计 action = %s", e.audits[len(e.audits)-1].action)
	}

	e.svc.reconcileChatPush(context.Background(), pushTestBoss)
	expectPushClose(t, conn, chatPushCloseRevoked)
	if _, res, err := e.dial(t, oldToken, ""); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("旧令牌应 401: %v %v", err, res)
	}
	if c, _, err := e.dial(t, strings.TrimSpace(stdout), ""); err != nil {
		t.Fatalf("新令牌应能连: %v", err)
	} else {
		c.Close()
	}
}

func TestPushTokenCommandRevoke(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	_, out, _ := e.exec(t, "-user", pushTestBoss)
	token := strings.TrimSpace(out)
	conn, _, err := e.dial(t, token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	readPushFrame(t, conn)

	code, stdout, stderr := e.exec(t, "-user", pushTestBoss, "-revoke")
	if code != 0 || stdout != "" {
		t.Fatalf("revoke exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}
	sub, _, _ := e.store.Get(context.Background(), pushTestBoss)
	if sub.TokenHash != "" || sub.Enabled {
		t.Fatalf("吊销后应无令牌且推送关闭: %+v", sub)
	}
	if e.audits[len(e.audits)-1].action != "chat.push.token_revoked" {
		t.Fatalf("审计 = %+v", e.audits)
	}
	e.svc.reconcileChatPush(context.Background(), pushTestBoss)
	expectPushClose(t, conn, chatPushCloseRevoked)
	if _, res, err := e.dial(t, token, ""); err == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("吊销后令牌应 401: %v %v", err, res)
	}
}

func TestPushTokenCommandNoEnableAndDryRun(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	code, stdout, stderr := e.exec(t, "-user", pushTestBoss, "-dry-run")
	if code != 0 || stdout != "" || !strings.Contains(stderr, "dry-run ok") {
		t.Fatalf("dry-run exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}
	if len(e.store.rows) != 0 || len(e.audits) != 0 {
		t.Fatal("dry-run 不该写任何东西")
	}
	if code, _, stderr := e.exec(t, "-user", pushTestBoss, "-no-enable"); code != 0 {
		t.Fatalf("-no-enable: %s", stderr)
	}
	sub, _, _ := e.store.Get(context.Background(), pushTestBoss)
	if sub.TokenHash == "" || sub.Enabled {
		t.Fatalf("-no-enable 应只签发不开: %+v", sub)
	}
}

func TestPushTokenCommandHashOnly(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	code, local, localErr := e.exec(t, "-generate-only")
	if code != 0 || !pushTokenLine.MatchString(local) {
		t.Fatalf("-generate-only exit=%d stdout=%q", code, local)
	}
	token := strings.TrimSpace(local)
	hash, hint := chatPushTokenHash(token), chatPushTokenHint(token)
	if !strings.Contains(localErr, hash) || !strings.Contains(localErr, hint) || strings.Contains(localErr, token) {
		t.Fatalf("-generate-only 的 stderr 应给出 sha256 与 hint、且不含明文: %s", localErr)
	}
	code, stdout, stderr := e.exec(t, "-user", pushTestBoss, "-token-sha256", hash, "-token-hint", hint, "-issued-by", "gha:example-user")
	if code != 0 || stdout != "" {
		t.Fatalf("只传哈希时 stdout 必须为空: exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}

	if strings.Contains(stderr, token) || strings.Contains(stderr, hash) {
		t.Fatalf("只传哈希时 stderr 不许含明文或哈希: %s", stderr)
	}
	a := e.audits[len(e.audits)-1]
	if a.metadata["issued_by"] != "gha:example-user" || a.metadata["plaintext_printed_to_stdout"] != false {
		t.Fatalf("审计 = %+v", a.metadata)
	}
	if c, _, err := e.dial(t, token, ""); err != nil {
		t.Fatalf("本地生成、只传哈希签发的令牌应能连: %v", err)
	} else {
		c.Close()
	}
}

func TestPushTokenCommandUsageErrors(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	for _, args := range [][]string{
		{},
		{"-rotate"},
		{"-user", pushTestBoss, "-revoke", "-rotate"},
		{"-user", pushTestBoss, "-token-sha256", strings.Repeat("a", 64)},
		{"-user", pushTestBoss, "-token-sha256", "XYZ", "-token-hint", "cpush_…abcd"},
		{"-user", pushTestBoss, "-token-sha256", strings.Repeat("a", 64), "-token-hint", "abcd"},
		{"-user", pushTestBoss, "-issued-by", "has space"},
		{"-generate-only", "-user", pushTestBoss},
		{"-user", pushTestBoss, "extra"},
	} {
		if code, stdout, _ := e.exec(t, args...); code != 2 || stdout != "" {
			t.Errorf("%v 应 exit 2 且无 stdout,实际 %d %q", args, code, stdout)
		}
	}
	if len(e.store.rows) != 0 {
		t.Fatal("用法错误不该写库")
	}
}

func TestPushTokenCommandAuditFailureIsVisible(t *testing.T) {
	e := newPushTokenCommandEnv(t)
	e.cmd.audit = func(context.Context, string, string, map[string]any) error { return errors.New("audit down") }
	code, stdout, stderr := e.exec(t, "-user", pushTestBoss)
	if code != 0 || !pushTokenLine.MatchString(stdout) || !strings.Contains(stderr, "WARNING: 写审计失败") {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
}
