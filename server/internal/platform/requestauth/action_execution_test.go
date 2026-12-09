package requestauth

import (
	"testing"
	"time"
)

func TestActionExecutionProofBindsConfirmedProviderRequest(t *testing.T) {
	body := map[string]any{"to_username": "lisi", "message": "喝水", "idempotency_key": "agent-action:run-1"}
	token := SignActionExecutionProof("shared-secret", ActionExecutionProof{
		Issuer: "jclaw-tool-gateway", Audience: "jclaw-chat",
		ActionRunID: "run-1", ToolName: "delegate_voice_call", Username: "Alice", TenantID: "tenant-1",
		Method: "post", Path: "/api/agent-actions/calls/delegated", BodyHash: HashActionExecutionBody(body),
	}, time.Minute)
	proof, ok := VerifyActionExecutionProof(token, "shared-secret", time.Now())
	if !ok || proof.Username != "alice" || proof.ActionRunID != "run-1" || proof.BodyHash != HashActionExecutionBody(body) {
		t.Fatalf("proof=%+v ok=%t", proof, ok)
	}
	if _, ok := VerifyActionExecutionProof(token+"x", "shared-secret", time.Now()); ok {
		t.Fatal("tampered proof verified")
	}
	if proof.BodyHash == HashActionExecutionBody(map[string]any{"to_username": "other", "message": "喝水"}) {
		t.Fatal("proof body hash did not bind arguments")
	}
}

func TestActionExecutionProofExpires(t *testing.T) {
	token := SignActionExecutionProof("shared-secret", ActionExecutionProof{
		Issuer: "jclaw-tool-gateway", Audience: "jclaw-chat",
		ActionRunID: "run-1", ToolName: "delegate_voice_call", Username: "alice",
		Method: "POST", Path: "/calls", BodyHash: HashActionExecutionBody(map[string]any{"message": "x"}),
	}, time.Second)
	if _, ok := VerifyActionExecutionProof(token, "shared-secret", time.Now().Add(2*time.Second)); ok {
		t.Fatal("expired proof verified")
	}
}
