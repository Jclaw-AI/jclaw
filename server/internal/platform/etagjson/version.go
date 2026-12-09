package etagjson

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Digest struct {
	table, where string
	exclude      []string
	tuples       bool
	raw          string
	org          bool
}

func RowsDigest(table, where string, excludeColumns ...string) Digest {
	return Digest{table: table, where: where, exclude: excludeColumns}
}

func TupleDigest(table, where string) Digest {
	return Digest{table: table, where: where, tuples: true}
}

func RawDigest(expr string) Digest {
	return Digest{raw: expr}
}

func (d Digest) sql(columns string) string {
	if d.raw != "" {
		return d.raw
	}
	row := "t::text"
	switch {
	case d.tuples:
		return "(SELECT count(*)::text || ':' || COALESCE(sum(hashtidextended(t.ctid, t.xmin::text::bigint)), 0)::text FROM " + d.table + " t " + d.where + ")"
	case len(d.exclude) > 0:
		row = "row(" + columns + ")::text"
	}
	return "(SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended(" + row + ", 0)), 0)::text FROM " + d.table + " t " + d.where + ")"
}

const versionColumnsTTL = 10 * time.Minute

type VersionQuery struct {
	name  string
	parts []Digest
	mu    sync.Mutex
	built map[*sql.DB]builtVersionQuery
	now   func() time.Time
}

type builtVersionQuery struct {
	text string
	at   time.Time
}

func NewVersionQuery(name string, parts ...Digest) *VersionQuery {
	return &VersionQuery{name: name, parts: parts, built: map[*sql.DB]builtVersionQuery{}}
}

func (q *VersionQuery) Scan(ctx context.Context, db *sql.DB, args ...any) (string, error) {
	if q == nil || db == nil {
		return "", errors.New("etagjson: no version query")
	}
	return sharedPollVersion(q, db, args, func() (string, error) {
		text, err := q.text(ctx, db)
		if err != nil {
			return "", err
		}
		var sum string
		if err := db.QueryRowContext(ctx, text, args...).Scan(&sum); err != nil {
			return "", err
		}
		if !q.hasOrg() {
			return sum, nil
		}
		org, err := orgDigest(ctx, db)
		if err != nil {
			return "", err
		}
		return Join(sum, "org="+org), nil
	})
}

func (q *VersionQuery) hasOrg() bool {
	for _, part := range q.parts {
		if part.org {
			return true
		}
	}
	return false
}

func (q *VersionQuery) clock() time.Time {
	if q.now != nil {
		return q.now()
	}
	return time.Now()
}

func (q *VersionQuery) text(ctx context.Context, db *sql.DB) (string, error) {
	q.mu.Lock()
	cached, ok := q.built[db]
	q.mu.Unlock()
	now := q.clock()
	if ok && now.Sub(cached.at) < versionColumnsTTL && !now.Before(cached.at) {
		return cached.text, nil
	}
	fragments := make([]string, 0, len(q.parts))
	for _, part := range q.parts {
		if part.org {
			continue
		}
		columns := ""
		if part.raw == "" && !part.tuples && len(part.exclude) > 0 {
			var err error
			if columns, err = versionColumns(ctx, db, part.table, part.exclude); err != nil {
				return "", err
			}
		}
		fragments = append(fragments, part.sql(columns))
	}
	if len(fragments) == 0 {
		fragments = append(fragments, "''")
	}
	text := "/* poll_version:" + q.name + " */ SELECT md5(concat_ws('#', " + strings.Join(fragments, ",\n  ") + "))"
	q.mu.Lock()
	if q.built == nil {
		q.built = map[*sql.DB]builtVersionQuery{}
	}
	q.built[db] = builtVersionQuery{text: text, at: now}
	q.mu.Unlock()
	return text, nil
}

func versionColumns(ctx context.Context, db *sql.DB, table string, exclude []string) (string, error) {
	var columns string
	err := db.QueryRowContext(ctx, `
SELECT COALESCE(string_agg('t.' || quote_ident(attname), ', ' ORDER BY attnum), '')
FROM pg_attribute
WHERE attrelid = to_regclass($1) AND attnum > 0 AND NOT attisdropped
  AND NOT (attname = ANY (string_to_array($2, ',')))`, table, strings.Join(exclude, ",")).Scan(&columns)
	if err != nil {
		return "", err
	}
	if columns == "" {
		return "", errors.New("etagjson: no columns for " + table)
	}
	return columns, nil
}

func Join(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		if part == "" {
			return ""
		}
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

type degradedKey struct{}

func WithDegradeTracking(ctx context.Context) context.Context {
	return context.WithValue(ctx, degradedKey{}, new(atomic.Bool))
}

func MarkDegraded(ctx context.Context) {
	if ctx == nil {
		return
	}
	if flag, ok := ctx.Value(degradedKey{}).(*atomic.Bool); ok {
		flag.Store(true)
	}
}

func Degraded(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	flag, ok := ctx.Value(degradedKey{}).(*atomic.Bool)
	return ok && flag.Load()
}

func OrgDigests() []Digest {
	return []Digest{{org: true}}
}

func orgDigestParts() []Digest {
	return []Digest{
		RowsDigest("users", "", "updated_at", "last_login_at"),
		RowsDigest("employee_profiles", "", "updated_at"),
		RowsDigest("departments", ""),
		RowsDigest("positions", ""),
		RowsDigest("companies", ""),
		RowsDigest("company_settings", ""),
		RowsDigest("user_roles", ""),
		RowsDigest("roles", ""),
		RowsDigest("role_permissions", ""),
		RowsDigest("permissions", ""),
		RowsDigest("user_permission_overrides", ""),
		RowsDigest("company_scope_grants", ""),
		RawDigest("(SELECT count(*)::text || ':' || COALESCE(sum(hashtextextended(p.oid::text || ':' || p.prosrc, 0)), 0)::text FROM pg_proc p WHERE p.proname IN ('company_of_user', 'company_setting_of', 'company_setting_of_user'))"),
	}
}
