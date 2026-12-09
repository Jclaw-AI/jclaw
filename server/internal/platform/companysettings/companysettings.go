package companysettings

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
)

const (
	KeyTimezone       = "attendance.timezone"
	KeyHolidayCountry = "attendance.holiday_country"
	KeyDefaultRuleID  = "attendance.default_rule_id"
)

var Keys = []string{KeyTimezone, KeyHolidayCountry, KeyDefaultRuleID}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var availableDBs sync.Map

func Available(ctx context.Context, q queryer) bool {
	var ok bool
	if q == nil {
		return false
	}
	db, isDB := q.(*sql.DB)
	if isDB {
		if db == nil {
			return false
		}
		if _, hit := availableDBs.Load(db); hit {
			return true
		}
	}
	if err := q.QueryRowContext(ctx, `SELECT to_regprocedure('company_setting_of_user(uuid,text)') IS NOT NULL`).Scan(&ok); err != nil {
		return false
	}
	if ok && isDB {
		availableDBs.Store(db, struct{}{})
	}
	return ok
}

func BatchJoin(ctx context.Context, q queryer, userIDExpr, alias string, keys ...string) (string, []string) {
	if !Available(ctx, q) {
		exprs := make([]string, len(keys))
		for i := range exprs {
			exprs[i] = "NULL"
		}
		return "", exprs
	}
	return BatchJoinSQL(userIDExpr, alias, keys...)
}

func BatchJoinSQL(userIDExpr, alias string, keys ...string) (string, []string) {
	exprs := make([]string, len(keys))
	settingCols := make([]string, len(keys))
	pickCols := make([]string, len(keys))
	for i, key := range keys {
		col := "v" + strconv.Itoa(i)
		settingCols[i] = "company_setting_of(c.company_id, '" + strings.ReplaceAll(key, "'", "") + "') AS " + col
		pickCols[i] = "cc." + col
		exprs[i] = alias + "." + col
	}
	join := `LEFT JOIN (
  WITH cs_rep AS MATERIALIZED (
    SELECT DISTINCT ON (ep.department_id) ep.department_id, u.id AS user_id
    FROM users u LEFT JOIN employee_profiles ep ON ep.user_id = u.id
    ORDER BY ep.department_id, u.id
  ), cs_dept AS MATERIALIZED (
    SELECT department_id, company_of_user(user_id) AS company_id FROM cs_rep
  ), cs_company AS MATERIALIZED (
    SELECT c.company_id, ` + strings.Join(settingCols, ", ") + `
    FROM (SELECT DISTINCT company_id FROM cs_dept) c
  )
  SELECT u.id AS user_id, ` + strings.Join(pickCols, ", ") + `
  FROM users u
  LEFT JOIN employee_profiles ep ON ep.user_id = u.id
  JOIN cs_dept cd ON cd.department_id IS NOT DISTINCT FROM ep.department_id
  LEFT JOIN cs_company cc ON cc.company_id IS NOT DISTINCT FROM cd.company_id
) ` + alias + ` ON ` + alias + `.user_id = ` + userIDExpr
	return join, exprs
}

func UserExpr(ctx context.Context, q queryer, userIDExpr, key string) string {
	return Exprs(ctx, q, userIDExpr, key)[0]
}

func Exprs(ctx context.Context, q queryer, userIDExpr string, keys ...string) []string {
	available := Available(ctx, q)
	out := make([]string, len(keys))
	for i, key := range keys {
		if available {
			out[i] = "company_setting_of_user(" + userIDExpr + ", '" + strings.ReplaceAll(key, "'", "") + "')"
		} else {
			out[i] = "NULL"
		}
	}
	return out
}
