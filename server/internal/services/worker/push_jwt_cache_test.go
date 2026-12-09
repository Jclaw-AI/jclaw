package worker

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"
)

func TestCachedAPNSJWTReusesWithinWindow(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	s := &Service{config: Config{APNSKeyID: "KID", APNSTeamID: "TEAM"}}

	first, err := s.cachedAPNSJWT(key)
	if err != nil {
		t.Fatalf("first sign: %v", err)
	}
	second, err := s.cachedAPNSJWT(key)
	if err != nil {
		t.Fatalf("second sign: %v", err)
	}
	if first != second {
		t.Fatalf("expected cached JWT to be reused, got different tokens")
	}

	s.apnsJWTAt = time.Now().Add(-41 * time.Minute)
	third, err := s.cachedAPNSJWT(key)
	if err != nil {
		t.Fatalf("third sign: %v", err)
	}
	if third == first {
		t.Fatalf("expected JWT to be regenerated after cache expiry")
	}
}
