package requestauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

const ActionExecutionProofHeader = "X-JClaw-Agent-Action-Execution"

type ActionExecutionProof struct {
	Version     int    `json:"v"`
	Issuer      string `json:"iss"`
	Audience    string `json:"aud"`
	ActionRunID string `json:"action_run_id"`
	ToolName    string `json:"tool_name"`
	Username    string `json:"username"`
	TenantID    string `json:"tenant_id,omitempty"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	BodyHash    string `json:"body_hash"`
	IssuedAtMS  int64  `json:"iat"`
	ExpiresAtMS int64  `json:"exp"`
}

func SignActionExecutionProof(secret string, proof ActionExecutionProof, ttl time.Duration) string {
	secret = strings.TrimSpace(secret)
	proof.ActionRunID = strings.TrimSpace(proof.ActionRunID)
	proof.Issuer = strings.TrimSpace(proof.Issuer)
	proof.Audience = strings.TrimSpace(proof.Audience)
	proof.ToolName = strings.TrimSpace(proof.ToolName)
	proof.Username = normalizeUsername(proof.Username)
	proof.TenantID = strings.TrimSpace(proof.TenantID)
	proof.Method = strings.ToUpper(strings.TrimSpace(proof.Method))
	proof.Path = strings.TrimSpace(proof.Path)
	proof.BodyHash = strings.TrimSpace(proof.BodyHash)
	if secret == "" || proof.Issuer == "" || proof.Audience == "" || proof.ActionRunID == "" || proof.ToolName == "" || proof.Username == "" ||
		proof.Method == "" || proof.Path == "" || proof.BodyHash == "" {
		return ""
	}
	if ttl <= 0 || ttl > 2*time.Minute {
		ttl = 2 * time.Minute
	}
	now := time.Now().UTC()
	proof.Version = 1
	proof.IssuedAtMS = now.UnixMilli()
	proof.ExpiresAtMS = now.Add(ttl).UnixMilli()
	body, err := json.Marshal(proof)
	if err != nil {
		return ""
	}
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func VerifyActionExecutionProof(token, secret string, now time.Time) (ActionExecutionProof, bool) {
	token, secret = strings.TrimSpace(token), strings.TrimSpace(secret)
	parts := strings.Split(token, ".")
	if token == "" || secret == "" || len(parts) != 2 {
		return ActionExecutionProof{}, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ActionExecutionProof{}, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return ActionExecutionProof{}, false
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ActionExecutionProof{}, false
	}
	var proof ActionExecutionProof
	if json.Unmarshal(body, &proof) != nil {
		return ActionExecutionProof{}, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	proof.ActionRunID = strings.TrimSpace(proof.ActionRunID)
	proof.Issuer = strings.TrimSpace(proof.Issuer)
	proof.Audience = strings.TrimSpace(proof.Audience)
	proof.ToolName = strings.TrimSpace(proof.ToolName)
	proof.Username = normalizeUsername(proof.Username)
	proof.TenantID = strings.TrimSpace(proof.TenantID)
	proof.Method = strings.ToUpper(strings.TrimSpace(proof.Method))
	proof.Path = strings.TrimSpace(proof.Path)
	proof.BodyHash = strings.TrimSpace(proof.BodyHash)
	if proof.Version != 1 || proof.Issuer == "" || proof.Audience == "" || proof.ActionRunID == "" || proof.ToolName == "" || proof.Username == "" ||
		proof.Method == "" || proof.Path == "" || proof.BodyHash == "" || proof.ExpiresAtMS <= proof.IssuedAtMS ||
		now.UnixMilli() > proof.ExpiresAtMS || proof.IssuedAtMS > now.Add(30*time.Second).UnixMilli() {
		return ActionExecutionProof{}, false
	}
	return proof, true
}

func HashActionExecutionBody(value any) string {
	canonical, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(digest[:])
}
