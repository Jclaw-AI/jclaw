package migrations

import (
	"fmt"
	"regexp"
	"strings"
)

func TableDDL(tables ...string) (string, error) {
	items, err := List()
	if err != nil {
		return "", err
	}
	patterns := make([]*regexp.Regexp, 0, len(tables))
	for _, table := range tables {
		name := regexp.QuoteMeta(table)

		patterns = append(patterns, regexp.MustCompile(`public\.`+name+`(?:[^a-z0-9_]|$|_[a-z0-9_]*_seq\b)`))
	}
	found := map[string]bool{}
	out := []string{}
	for _, item := range items {
		for _, stmt := range splitStatements(item.SQL) {
			head := strings.ToUpper(stmt)
			if !(strings.HasPrefix(head, "CREATE TABLE ") || strings.HasPrefix(head, "ALTER TABLE ") ||
				strings.HasPrefix(head, "CREATE SEQUENCE ") || strings.HasPrefix(head, "ALTER SEQUENCE ") ||
				strings.HasPrefix(head, "CREATE INDEX ") || strings.HasPrefix(head, "CREATE UNIQUE INDEX ") ||
				strings.HasPrefix(head, "CREATE STATISTICS ")) {
				continue
			}
			if strings.Contains(head, "FOREIGN KEY") || strings.Contains(head, "TRIGGER") {
				continue
			}
			for i, re := range patterns {
				if re.MatchString(stmt) {
					if strings.HasPrefix(head, "CREATE TABLE ") {
						found[tables[i]] = true
					}
					out = append(out, strings.ReplaceAll(stmt, "public.", ""))
					break
				}
			}
		}
	}
	for _, table := range tables {
		if !found[table] {
			return "", fmt.Errorf("migrations do not create table %q", table)
		}
	}
	return strings.Join(out, "\n"), nil
}

func splitStatements(sqlText string) []string {
	out := []string{}
	var cur strings.Builder
	inDollar := false
	for _, line := range strings.Split(sqlText, "\n") {
		if strings.TrimSpace(line) == "" && cur.Len() == 0 {
			continue
		}
		cur.WriteString(line)
		cur.WriteString("\n")
		if strings.Count(line, "$$")%2 == 1 {
			inDollar = !inDollar
		}
		if !inDollar && strings.HasSuffix(strings.TrimSpace(line), ";") {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}
