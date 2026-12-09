package secret

import "testing"

func TestSealOpen(t *testing.T) {
	b, err := New("a-very-long-test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Seal("token-123")
	if err != nil {
		t.Fatal(err)
	}
	if s == "token-123" {
		t.Fatal("not encrypted")
	}
	got, err := b.Open(s)
	if err != nil || got != "token-123" {
		t.Fatalf("open: %q %v", got, err)
	}
	s2, _ := b.Seal("token-123")
	if s2 == s {
		t.Fatal("nonce reused")
	}
}

func TestWrongKey(t *testing.T) {
	a, _ := New("first-passphrase-xxxx")
	b, _ := New("second-passphrase-xxx")
	s, _ := a.Seal("hello")
	if _, err := b.Open(s); err == nil {
		t.Fatal("decrypted with wrong key")
	}
	if _, err := New("short"); err == nil {
		t.Fatal("short key accepted")
	}
}
