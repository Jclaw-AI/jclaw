package worker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

const WorkbenchTokenCommandName = "issue-workbench-token"

var (
	workbenchTokenHashPattern     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	workbenchTokenHintPattern     = regexp.MustCompile(`^wbjc_…[A-Za-z0-9_-]{4}$`)
	workbenchTokenIssuedByPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,127}$`)
	workbenchTokenIDPattern       = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
)

type workbenchTokenOptions struct {
	generateOnly, list bool
	tokenSHA256, hint  string
	issuedBy, revoke   string
	days               int
}

func RunWorkbenchTokenCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var o workbenchTokenOptions
	fs := flag.NewFlagSet(WorkbenchTokenCommandName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&o.generateOnly, "generate-only", false, "不连库:本机生成一枚令牌,明文打到 stdout,sha256 与 hint 打到 stderr")
	fs.StringVar(&o.tokenSHA256, "token-sha256", "", "登记:本机 -generate-only 生成的令牌的 sha256")
	fs.StringVar(&o.hint, "token-hint", "", "登记时一并给出的 hint(wbjc_…末4位)")
	fs.StringVar(&o.issuedBy, "issued-by", "", "审计里的签发人(必填)")
	fs.IntVar(&o.days, "days", 365, "有效天数(1–730)")
	fs.BoolVar(&o.list, "list", false, "列出工作台凭据(不含哈希)")
	fs.StringVar(&o.revoke, "revoke", "", "吊销指定 id 的凭据")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "ERROR: 多余的参数: "+strings.Join(fs.Args(), " "))
		return 2
	}
	modes := 0
	for _, on := range []bool{o.generateOnly, o.list, o.revoke != "", o.tokenSHA256 != ""} {
		if on {
			modes++
		}
	}
	if modes != 1 {
		fmt.Fprintln(stderr, "ERROR: 必须且只能选一种:-generate-only / -token-sha256 / -list / -revoke")
		return 2
	}
	if o.generateOnly {
		return workbenchTokenGenerate(stdout, stderr)
	}
	if o.tokenSHA256 != "" {
		if !workbenchTokenHashPattern.MatchString(o.tokenSHA256) || !workbenchTokenHintPattern.MatchString(o.hint) || !workbenchTokenIssuedByPattern.MatchString(o.issuedBy) || o.days < 1 || o.days > 730 {
			fmt.Fprintln(stderr, "ERROR: -token-sha256 须为 64 位小写十六进制;-token-hint 形如 wbjc_…abcd;-issued-by 必填;-days 1–730")
			return 2
		}
	}
	if o.revoke != "" && (!workbenchTokenIDPattern.MatchString(o.revoke) || !workbenchTokenIssuedByPattern.MatchString(o.issuedBy)) {
		fmt.Fprintln(stderr, "ERROR: -revoke 须为凭据 id(uuid),并给出 -issued-by")
		return 2
	}

	config := ConfigFromEnv()
	if strings.TrimSpace(config.DatabaseURL) == "" {
		fmt.Fprintln(stderr, "ERROR: 没有数据库连接(JCLAW_DATABASE_URL)。登记 / 列出 / 吊销要在线上 worker 容器里跑")
		return 1
	}
	dbConfig := database.ConfigFromEnv()
	dbConfig.URL = config.DatabaseURL
	openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := database.Open(openCtx, dbConfig)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 连接数据库失败: %v\n", err)
		return 1
	}
	defer db.Close()
	switch {
	case o.list:
		return workbenchTokenList(ctx, db, stdout, stderr)
	case o.revoke != "":
		return workbenchTokenRevoke(ctx, db, o.revoke, o.issuedBy, stdout, stderr)
	default:
		return workbenchTokenRegister(ctx, db, o, stdout, stderr)
	}
}

func workbenchTokenGenerate(stdout, stderr io.Writer) int {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		fmt.Fprintf(stderr, "ERROR: 生成随机数失败: %v\n", err)
		return 1
	}
	token := "wbjc_" + base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(token))
	fmt.Fprintln(stdout, token)
	fmt.Fprintln(stderr, "sha256: "+hex.EncodeToString(sum[:]))
	fmt.Fprintln(stderr, "hint:   wbjc_…"+token[len(token)-4:])
	fmt.Fprintln(stderr, "明文只打在上面一行 stdout;请走既有密钥交付渠道放到工作台,不要贴进仓库 / Issue / 聊天 / 日志。")
	return 0
}

func workbenchTokenRegister(ctx context.Context, db *sql.DB, o workbenchTokenOptions, stdout, stderr io.Writer) int {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `
INSERT INTO service_tokens (service_id, token_hash, scopes, expires_at)
VALUES ($1, $2, ARRAY[$3]::text[], now() + make_interval(days => $4))
ON CONFLICT (token_hash) DO NOTHING
RETURNING CAST(id AS text)`, workbenchDailyServiceID, o.tokenSHA256, workbenchDailyScope, o.days).Scan(&id)
	if err == sql.ErrNoRows {
		fmt.Fprintln(stderr, "ERROR: 这枚令牌已登记过(哈希重复),请重新 -generate-only")
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: 登记失败: %v\n", err)
		return 1
	}
	if err := workbenchTokenAudit(ctx, tx, "workbench.token.issue", id, map[string]any{"issued_by": o.issuedBy, "hint": o.hint, "days": o.days, "scope": workbenchDailyScope}); err != nil {
		fmt.Fprintf(stderr, "ERROR: 写审计失败,已回滚: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "registered id=%s scope=%s days=%d hint=%s\n", id, workbenchDailyScope, o.days, o.hint)
	return 0
}

func workbenchTokenList(ctx context.Context, db *sql.DB, stdout, stderr io.Writer) int {
	rows, err := db.QueryContext(ctx, `
SELECT CAST(id AS text), created_at, COALESCE(expires_at::text, ''), COALESCE(revoked_at::text, '')
FROM service_tokens WHERE service_id = $1 ORDER BY created_at`, workbenchDailyServiceID)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	defer rows.Close()
	for rows.Next() {
		var id, expires, revoked string
		var created time.Time
		if err := rows.Scan(&id, &created, &expires, &revoked); err != nil {
			fmt.Fprintf(stderr, "ERROR: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "%s created=%s expires=%s revoked=%s\n", id, created.Format(time.RFC3339), firstString(expires, "-"), firstString(revoked, "-"))
	}
	if err := rows.Err(); err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	return 0
}

func workbenchTokenRevoke(ctx context.Context, db *sql.DB, id, issuedBy string, stdout, stderr io.Writer) int {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE service_tokens SET revoked_at = now() WHERE CAST(id AS text) = $1 AND service_id = $2 AND revoked_at IS NULL`, strings.ToLower(id), workbenchDailyServiceID)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	if n, _ := result.RowsAffected(); n == 0 {
		fmt.Fprintln(stderr, "ERROR: 没找到这枚未吊销的工作台凭据")
		return 1
	}
	if err := workbenchTokenAudit(ctx, tx, "workbench.token.revoke", id, map[string]any{"issued_by": issuedBy}); err != nil {
		fmt.Fprintf(stderr, "ERROR: 写审计失败,已回滚: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "revoked id=%s\n", id)
	return 0
}

func workbenchTokenAudit(ctx context.Context, tx *sql.Tx, action, id string, metadata map[string]any) error {
	raw, _ := json.Marshal(metadata)
	_, err := tx.ExecContext(ctx, `
INSERT INTO audit_events (action, target_type, target_id, reason, metadata, created_at)
VALUES ($1, 'service_token', $2, '', $3, CURRENT_TIMESTAMP)`, action, id, string(raw))
	return err
}
