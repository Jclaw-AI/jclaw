package agentprotocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDelegatedTokenRoundTripAndTamperResistance(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	identity := testDelegatedIdentity(now)
	identity.MattermostTokenEnc = "encrypted-mm-token"
	token, err := SignDelegatedIdentity("01234567890123456789012345678901", "key-1", identity)
	if err != nil {
		t.Fatal(err)
	}
	verifier := TokenVerifier{
		Secret: "01234567890123456789012345678901", Issuer: "jclaw", Audience: "jclaw-mcp",
		MaxTTL: 15 * time.Minute, Now: func() time.Time { return now.Add(time.Minute) },
	}
	verified, err := verifier.Verify(token)
	if err != nil || verified.RunID != identity.RunID || verified.Username != identity.Username || verified.MattermostTokenEnc != identity.MattermostTokenEnc {
		t.Fatalf("verified=%#v err=%v", verified, err)
	}
	tampered := token[:len(token)-1] + "x"
	if _, err := verifier.Verify(tampered); err == nil {
		t.Fatal("tampered token was accepted")
	}
}

func TestDelegatedTokenRejectsExpiryAudienceAndExcessiveTTL(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	identity := testDelegatedIdentity(now)
	token, err := SignDelegatedIdentity("secret", "", identity)
	if err != nil {
		t.Fatal(err)
	}
	for name, verifier := range map[string]TokenVerifier{
		"expired":  {Secret: "secret", Issuer: "jclaw", Audience: "jclaw-mcp", Now: func() time.Time { return now.Add(11 * time.Minute) }},
		"audience": {Secret: "secret", Issuer: "jclaw", Audience: "other", Now: func() time.Time { return now.Add(time.Minute) }},
		"lifetime": {Secret: "secret", Issuer: "jclaw", Audience: "jclaw-mcp", MaxTTL: 5 * time.Minute, Now: func() time.Time { return now.Add(time.Minute) }},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := verifier.Verify(token); err == nil {
				t.Fatal("invalid delegated token was accepted")
			}
		})
	}
}

func TestTokenFromRequestDoesNotTreatSessionTokenAsDelegation(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer session.signature")
	if _, err := TokenFromRequest(req); err != ErrDelegationTokenMissing {
		t.Fatalf("session token error=%v", err)
	}
	req.Header.Set(DelegationHeader, strings.Repeat("a", 3))
	if token, err := TokenFromRequest(req); err != nil || token == "" {
		t.Fatalf("explicit delegation token=%q err=%v", token, err)
	}
}
