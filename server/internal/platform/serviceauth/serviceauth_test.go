package serviceauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenFromRequestPrefersCanonicalServiceToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/internal", nil)
	req.Header.Set(HeaderServiceToken, "canonical")
	req.Header.Set("X-Legacy-Token", "legacy")
	req.Header.Set("Authorization", "Bearer bearer")

	if got := TokenFromRequest(req, "X-Legacy-Token"); got != "canonical" {
		t.Fatalf("TokenFromRequest() = %q, want canonical", got)
	}
}

func TestTokenFromRequestSupportsAliasAndBearer(t *testing.T) {
	aliasReq := httptest.NewRequest(http.MethodPost, "/internal", nil)
	aliasReq.Header.Set("X-Legacy-Token", "legacy")
	if got := TokenFromRequest(aliasReq, "X-Legacy-Token"); got != "legacy" {
		t.Fatalf("alias token = %q, want legacy", got)
	}

	bearerReq := httptest.NewRequest(http.MethodPost, "/internal", nil)
	bearerReq.Header.Set("Authorization", "Bearer bearer")
	if got := TokenFromRequest(bearerReq, "X-Legacy-Token"); got != "bearer" {
		t.Fatalf("bearer token = %q, want bearer", got)
	}
}

func TestValidateSharedTokenRejectsEmptyConfiguredSecret(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/internal", nil)
	req.Header.Set(HeaderServiceToken, "anything")

	if ValidateSharedToken(req, "") {
		t.Fatal("ValidateSharedToken accepted empty configured secret")
	}
	if !ValidateSharedToken(req, "anything") {
		t.Fatal("ValidateSharedToken rejected matching shared token")
	}
}

func TestValidateSharedTokenMatchesOnlyTheExactToken(t *testing.T) {
	for _, tc := range []struct {
		sent string
		want bool
	}{
		{"s3cret-token", true},
		{"s3cret-toke", false},
		{"s3cret-token2", false},
		{"S3cret-token", false},
		{"", false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/internal", nil)
		if tc.sent != "" {
			req.Header.Set(HeaderServiceToken, tc.sent)
		}
		if got := ValidateSharedToken(req, "  s3cret-token "); got != tc.want {
			t.Errorf("sent %q: got %v want %v", tc.sent, got, tc.want)
		}
	}
}
