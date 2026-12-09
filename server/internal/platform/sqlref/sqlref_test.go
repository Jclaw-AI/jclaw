package sqlref

import (
	"regexp"
	"strings"
	"testing"
)

func TestIDOrLegacyShape(t *testing.T) {
	got := IDOrLegacy("t.id", "t.legacy_id", "$1")
	want := "(t.id = (CASE WHEN $1::text ~ '" + canonicalUUIDPattern + "' THEN $1::text::uuid END) OR t.legacy_id = $1::text)"
	if got != want {
		t.Fatalf("IDOrLegacy = %s\nwant %s", got, want)
	}
	if strings.Contains(got, "id::text") {
		t.Fatalf("predicate must not cast the uuid column to text: %s", got)
	}
}

func TestCanonicalUUIDPatternMatchesPostgresOutputOnly(t *testing.T) {
	re := regexp.MustCompile(canonicalUUIDPattern)
	for _, ok := range []string{"0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5b", "00000000-0000-0000-0000-000000000000"} {
		if !re.MatchString(ok) {
			t.Fatalf("%q should match", ok)
		}
	}
	for _, bad := range []string{
		"0B7E3F2A-1C2D-4E5F-8A9B-0C1D2E3F4A5B",
		"0b7e3f2a1c2d4e5f8a9b0c1d2e3f4a5b",
		"{0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5b}",
		" 0b7e3f2a-1c2d-4e5f-8a9b-0c1d2e3f4a5b",
		"task-20261021-010203-000000001",
		"",
	} {
		if re.MatchString(bad) {
			t.Fatalf("%q must not match", bad)
		}
	}
}
