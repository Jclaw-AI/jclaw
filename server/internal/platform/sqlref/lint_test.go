package sqlref

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var legacyTextComparisonRE = regexp.MustCompile(`(?i)\b[a-z_]*id::text\s*(=|<>|!=|in\s*\()`)

func legacyTextComparison(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") {
		return false
	}
	return legacyTextComparisonRE.MatchString(line)
}

func walkGo(root string, visit func(rel, line string, n int)) error {
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/platform/sqlref/") {
				return nil
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
			n := 0
			for sc.Scan() {
				n++
				visit(rel, sc.Text(), n)
			}
			return sc.Err()
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func TestLegacyTextComparisonPattern(t *testing.T) {
	for _, bad := range []string{
		"WHERE id::text = $1", "a.id::text=$1", "id::text <> $2", "cs.id::text IN ($1)",
		"notification_id::text = ANY(string_to_array($1, ','))", "company_id::text = $6::text",
	} {
		if !legacyTextComparison(bad) {
			t.Fatalf("%q should be flagged", bad)
		}
	}
	for _, ok := range []string{
		"SELECT id::text, name FROM x", "RETURNING id::text", "COALESCE(t.legacy_id, t.id::text)",
		"// 旧写法 id::text = $1", "holiday_date::text = $1", "$3::text IN ('a')",
	} {
		if legacyTextComparison(ok) {
			t.Fatalf("%q should not be flagged", ok)
		}
	}
}
