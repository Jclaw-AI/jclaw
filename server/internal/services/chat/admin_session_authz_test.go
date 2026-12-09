package chat

import (
	"context"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestChatAdminSessionAllowedAuthz(t *testing.T) {
	s := &Service{}
	ctx := context.Background()

	if !s.chatAdminSessionAllowed(ctx, requestauth.Identity{Username: "ops", Roles: "system_admin"}) {
		t.Fatal("system_admin should be allowed")
	}

	for _, roles := range []string{"member", "boss", "manager", ""} {
		if s.chatAdminSessionAllowed(ctx, requestauth.Identity{Username: "u", Roles: roles}) {
			t.Fatalf("roles=%q should NOT be allowed", roles)
		}
	}
}
