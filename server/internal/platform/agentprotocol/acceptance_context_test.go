package agentprotocol

import (
	"testing"
	"time"
)

func TestAcceptanceContextRequiresBoundNumericRunUUIDAndTTL(t *testing.T) {
	now := time.Now().UTC()
	nonce := "7b29ff1b-bb11-4fdf-9bd2-cdbaef421234"
	valid := AcceptanceContext{Version: "v1", RunMarker: "gha:33145661885:" + nonce, GitHubRunID: 33145661885, Nonce: nonce, Username: "zhangsan", NonPersistent: true, ExpiresAt: now.Add(time.Minute).Unix()}
	if err := valid.ValidateAt(now, "zhangsan", now.Add(2*time.Minute).Unix()); err != nil {
		t.Fatalf("valid context: %v", err)
	}
	for name, mutate := range map[string]func(*AcceptanceContext){
		"wrong user":           func(v *AcceptanceContext) { v.Username = "lisi" },
		"non persistent false": func(v *AcceptanceContext) { v.NonPersistent = false },
		"run mismatch":         func(v *AcceptanceContext) { v.GitHubRunID++ },
		"nonce mismatch":       func(v *AcceptanceContext) { v.Nonce = "8b29ff1b-bb11-4fdf-9bd2-cdbaef421234" },
		"expired":              func(v *AcceptanceContext) { v.ExpiresAt = now.Add(-time.Second).Unix() },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			if candidate.ValidateAt(now, "zhangsan", now.Add(2*time.Minute).Unix()) == nil {
				t.Fatal("invalid context accepted")
			}
		})
	}
}
