package users

import "testing"

func TestValidateUsername(t *testing.T) {
	good := []string{"taro", "hanako.sato", "dev_ops-1", "abc"}
	for _, s := range good {
		if err := ValidateUsername(s); err != nil {
			t.Errorf("%q rejected: %v", s, err)
		}
	}
	bad := []string{"", "ab", "1abc", "Taro", "taro yamada", "太郎", "averyveryverylongusername", "all", "admin"}
	for _, s := range bad {
		if ValidateUsername(s) == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	empty := "  "
	if e, err := NormalizeEmail(&empty); err != nil || e != nil {
		t.Fatalf("empty email: %v %v", e, err)
	}
	ok := " taro@example.com "
	if e, err := NormalizeEmail(&ok); err != nil || *e != "taro@example.com" {
		t.Fatalf("good email: %v %v", e, err)
	}
	bad := "Taro <taro@example.com>"
	if _, err := NormalizeEmail(&bad); err == nil {
		t.Fatal("display-name form accepted")
	}
}

func TestValidateLocale(t *testing.T) {
	if ValidateLocale("ja") != nil || ValidateLocale("en") != nil || ValidateLocale("zh") == nil {
		t.Fatal("locale validation wrong")
	}
}
