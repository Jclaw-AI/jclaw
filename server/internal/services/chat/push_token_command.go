package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"regexp"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

const pushTokenCommandName = "issue-push-token"

var (
	pushTokenSHA256Pattern   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	pushTokenHintPattern     = regexp.MustCompile(`^cpush_…[A-Za-z0-9_-]{4}$`)
	pushTokenIssuedByPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,127}$`)
)

type pushTokenCommand struct {
	store    chatPushStore
	roles    func(ctx context.Context, username string) ([]string, error)
	mmReady  func(ctx context.Context, username string) (bool, string)
	audit    func(ctx context.Context, action, username string, metadata map[string]any) error
	now      func() time.Time
	executor func() string
}

func RunPushTokenCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, code := parsePushTokenFlags(args, stderr)
	if code >= 0 {
		return code
	}
	if opts.generateOnly {
		return runPushTokenGenerateOnly(stdout, stderr)
	}
	config := ConfigFromEnv()
	if strings.TrimSpace(config.DatabaseURL) == "" {
		fmt.Fprintln(stderr, "ERROR: 没有数据库连接(JCLAW_DATABASE_URL / DATABASE_URL)。这条命令要在线上 chat 容器里跑")
		return 1
	}
	dbConfig := database.ConfigFromEnv()
	dbConfig.Driver = firstNonEmpty(config.DatabaseDriver, dbConfig.Driver)
	dbConfig.URL = config.DatabaseURL
	openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := database.Open(openCtx, dbConfig)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 连接数据库失败: %v\n", err)
		return 1
	}
	defer db.Close()

	svc := &Service{config: config, db: db, push: newChatPushRuntime(), pushStore: &sqlChatPushStore{db: db}}
	cmd := &pushTokenCommand{
		store:   svc.pushStore,
		roles:   func(ctx context.Context, u string) ([]string, error) { return pushTokenRBACRoles(ctx, db, u) },
		mmReady: svc.chatPushMMTokenReady,
		audit: func(ctx context.Context, a, u string, m map[string]any) error {
			return pushTokenAudit(ctx, db, a, u, m)
		},
		now:      time.Now,
		executor: pushTokenExecutor,
	}
	return cmd.run(ctx, opts, stdout, stderr)
}

type pushTokenOptions struct {
	user, tokenSHA256, tokenHint, issuedBy         string
	rotate, revoke, noEnable, dryRun, generateOnly bool
}

func parsePushTokenFlags(args []string, stderr io.Writer) (pushTokenOptions, int) {
	var o pushTokenOptions
	fs := flag.NewFlagSet(pushTokenCommandName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.user, "user", "", "要开通推送的社长用户名(必填;必须是 boss/ceo 角色)")
	fs.BoolVar(&o.rotate, "rotate", false, "已有令牌时重置它(在线的 boss-mcp 会被 4401 断开)")
	fs.BoolVar(&o.revoke, "revoke", false, "吊销令牌并关闭推送")
	fs.BoolVar(&o.noEnable, "no-enable", false, "只签发令牌,不打开推送开关")
	fs.BoolVar(&o.dryRun, "dry-run", false, "只做全部检查,不写库、不生成令牌")
	fs.StringVar(&o.tokenSHA256, "token-sha256", "", "只传哈希:本地 -generate-only 生成的令牌的 sha256(明文不进服务器)")
	fs.StringVar(&o.tokenHint, "token-hint", "", "只传哈希时一并给出的 hint(cpush_…末4位)")
	fs.StringVar(&o.issuedBy, "issued-by", "", "审计里的签发人,默认 cli:<执行者>")
	fs.BoolVar(&o.generateOnly, "generate-only", false, "不连库:在本机生成一枚令牌,明文打到 stdout,sha256 与 hint 打到 stderr")
	if err := fs.Parse(args); err != nil {
		return o, 2
	}
	usage := func(msg string) (pushTokenOptions, int) {
		fmt.Fprintln(stderr, "ERROR: "+msg)
		fs.Usage()
		return o, 2
	}
	if fs.NArg() > 0 {
		return usage("多余的参数: " + strings.Join(fs.Args(), " "))
	}
	o.user = normalizeUsername(o.user)
	if o.generateOnly {
		if o.user != "" || o.rotate || o.revoke || o.noEnable || o.dryRun || o.tokenSHA256 != "" || o.tokenHint != "" || o.issuedBy != "" {
			return usage("-generate-only 不能和其他参数一起用(它不连库)")
		}
		return o, -1
	}
	if o.user == "" {
		return usage("-user 必填")
	}
	if o.revoke && (o.rotate || o.noEnable || o.tokenSHA256 != "" || o.tokenHint != "") {
		return usage("-revoke 不能和 -rotate / -no-enable / -token-sha256 / -token-hint 一起用")
	}
	if (o.tokenSHA256 == "") != (o.tokenHint == "") {
		return usage("-token-sha256 和 -token-hint 必须同时给")
	}
	if o.tokenSHA256 != "" && !pushTokenSHA256Pattern.MatchString(o.tokenSHA256) {
		return usage("-token-sha256 必须是 64 位小写十六进制")
	}
	if o.tokenHint != "" && !pushTokenHintPattern.MatchString(o.tokenHint) {
		return usage("-token-hint 必须形如 cpush_…abcd(用 -generate-only 输出的那一行)")
	}
	if o.issuedBy != "" && !pushTokenIssuedByPattern.MatchString(o.issuedBy) {
		return usage("-issued-by 格式不合法")
	}
	return o, -1
}

func runPushTokenGenerateOnly(stdout, stderr io.Writer) int {
	token, err := newChatPushToken()
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 生成令牌失败: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, token)
	fmt.Fprintln(stderr, "令牌已打印到 stdout(只此一次)。把下面两行交给有 prod 权限的人跑签发,明文不要交出去:")
	fmt.Fprintf(stderr, "  -token-sha256 %s\n", chatPushTokenHash(token))
	fmt.Fprintf(stderr, "  -token-hint %s\n", chatPushTokenHint(token))
	return 0
}

func (c *pushTokenCommand) run(ctx context.Context, o pushTokenOptions, stdout, stderr io.Writer) int {
	reject := func(format string, args ...any) int {
		fmt.Fprintf(stderr, "拒绝: "+format+"\n", args...)
		return 1
	}
	issuedBy := o.issuedBy
	if issuedBy == "" {
		issuedBy = "cli:" + c.executor()
	}

	roles, err := c.roles(ctx, o.user)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 查询 %s 的角色失败: %v\n", o.user, err)
		return 1
	}
	if !pushTokenRolesAllowed(roles) {
		actual := strings.Join(roles, ",")
		if actual == "" {
			actual = "无"
		}
		return reject("%s 不是 boss/ceo 角色(实际角色: %s)。推送只能给社长开通", o.user, actual)
	}
	sub, _, err := c.store.Get(ctx, o.user)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 读取推送设置失败: %v\n", err)
		return 1
	}

	if o.revoke {
		if o.dryRun {
			fmt.Fprintf(stderr, "dry-run ok: 将吊销 %s 的推送令牌(当前 %s)并关闭推送\n", o.user, describePushToken(sub))
			return 0
		}
		if _, err := c.store.ClearToken(ctx, o.user); err != nil {
			fmt.Fprintf(stderr, "ERROR: 吊销失败: %v\n", err)
			return 1
		}
		if _, err := c.store.SetEnabled(ctx, o.user, false); err != nil {
			fmt.Fprintf(stderr, "ERROR: 关闭推送失败(令牌已吊销): %v\n", err)
			return 1
		}
		c.writeAudit(ctx, stderr, "chat.push.token_revoked", o.user, map[string]any{"issued_by": issuedBy, "previous_token_hint": sub.TokenHint})
		fmt.Fprintf(stderr, "已吊销 %s 的推送令牌并关闭推送。在线连接最迟 %s 内被 4401 断开。\n", o.user, chatPushReconcileInterval)
		return 0
	}

	if ready, reason := c.mmReady(ctx, o.user); !ready {
		return reject("%s 的 Mattermost 令牌未就绪: %s\n需要管理员先用 jclaw-set-boss-mm-token 配置(Claude 不代填)", o.user, reason)
	}

	if sub.TokenHash != "" && !o.rotate {
		return reject("%s 已有推送令牌(%s)。确认要重置请加 -rotate——在线的 boss-mcp 会被 4401 断开、需要换新令牌", o.user, describePushToken(sub))
	}

	enable := !o.noEnable
	if o.dryRun {
		fmt.Fprintf(stderr, "dry-run ok: user=%s 角色=%s MM 令牌就绪;将%s令牌,推送开关→%s,issued_by=%s\n",
			o.user, strings.Join(roles, ","), map[bool]string{true: "重置", false: "签发"}[sub.TokenHash != ""],
			map[bool]string{true: "开", false: "保持 " + map[bool]string{true: "开", false: "关"}[sub.Enabled]}[enable], issuedBy)
		return 0
	}

	hashOnly := o.tokenSHA256 != ""
	token, hash, hint := "", o.tokenSHA256, o.tokenHint
	if !hashOnly {
		token, err = newChatPushToken()
		if err != nil {
			fmt.Fprintf(stderr, "ERROR: 生成令牌失败: %v\n", err)
			return 1
		}
		hash, hint = chatPushTokenHash(token), chatPushTokenHint(token)
	}
	if existing, found, err := c.store.ByTokenHash(ctx, hash); err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	} else if found && existing.Username != o.user {
		return reject("这个令牌哈希已经属于别人,请重新 -generate-only 生成一枚")
	}
	issuedAt := c.now().UTC()
	if _, err := c.store.SetToken(ctx, o.user, hash, hint, issuedAt); err != nil {
		fmt.Fprintf(stderr, "ERROR: 写入令牌失败: %v\n", err)
		return 1
	}
	if enable {
		if _, err := c.store.SetEnabled(ctx, o.user, true); err != nil {
			fmt.Fprintf(stderr, "ERROR: 打开推送失败(令牌已写入): %v\n", err)
			return 1
		}
	}
	action := "chat.push.token_issued"
	if sub.TokenHash != "" {
		action = "chat.push.token_rotated"
	}
	c.writeAudit(ctx, stderr, action, o.user, map[string]any{
		"issued_by": issuedBy, "token_hint": hint, "previous_token_hint": sub.TokenHint,
		"enabled_by_command": enable, "plaintext_printed_to_stdout": !hashOnly,
	})

	if !hashOnly {

		fmt.Fprintln(stdout, token)
	}
	fmt.Fprintf(stderr, "已为 %s %s推送令牌 %s(%s),推送开关:%s。issued_by=%s\n", o.user,
		map[bool]string{true: "重置", false: "签发"}[sub.TokenHash != ""], hint, issuedAt.In(chatPushJST).Format(time.RFC3339),
		map[bool]string{true: "开", false: "未改动(-no-enable)"}[enable], issuedBy)
	if sub.TokenHash != "" {
		fmt.Fprintf(stderr, "旧令牌已失效,在线连接最迟 %s 内被 4401 断开。\n", chatPushReconcileInterval)
	}
	if !hashOnly {
		fmt.Fprintln(stderr, "令牌明文已打印到 stdout(只此一次),请通过「凭据」交给社长 / boss-mcp,不要贴进聊天或工单。")
	}
	return 0
}

func (c *pushTokenCommand) writeAudit(ctx context.Context, stderr io.Writer, action, username string, metadata map[string]any) {
	if c.audit == nil {
		return
	}
	if err := c.audit(ctx, action, username, metadata); err != nil {

		fmt.Fprintf(stderr, "WARNING: 写审计失败: %v\n", err)
	}
}

func describePushToken(sub chatPushSubscription) string {
	if sub.TokenHash == "" {
		return "无令牌"
	}
	issued := "签发时间未知"
	if !sub.TokenIssuedAt.IsZero() {
		issued = "签发于 " + sub.TokenIssuedAt.In(chatPushJST).Format(time.RFC3339)
	}
	return "hint=" + sub.TokenHint + "," + issued + ",推送" + map[bool]string{true: "开", false: "关"}[sub.Enabled]
}

func pushTokenRolesAllowed(roles []string) bool {
	return chatPushAllowedRole(strings.Join(roles, ","))
}

func pushTokenRBACRoles(ctx context.Context, db *sql.DB, username string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
SELECT DISTINCT r.key
FROM users u
JOIN user_roles ur ON ur.user_id = u.id
JOIN roles r ON r.id = ur.role_id
WHERE lower(u.username) = lower($1)
  AND COALESCE(NULLIF(u.status, ''), 'active') NOT IN ('disabled', 'deleted')
ORDER BY r.key`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if key = strings.TrimSpace(key); key != "" {
			out = append(out, key)
		}
	}
	return out, rows.Err()
}

func pushTokenAudit(ctx context.Context, db *sql.DB, action, username string, metadata map[string]any) error {
	metadata["username"] = username
	body, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO audit_events (action, target_type, target_id, reason, metadata)
VALUES ($1, 'chat_push_subscription', $2, 'CLI push token issuance', $3::jsonb)`, action, username, string(body))
	return err
}

func pushTokenExecutor() string {
	for _, key := range []string{"SUDO_USER", "USER", "LOGNAME"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" && pushTokenIssuedByPattern.MatchString(v) {
			return v
		}
	}
	if u, err := user.Current(); err == nil && pushTokenIssuedByPattern.MatchString(u.Username) {
		return u.Username
	}
	return "unknown"
}
