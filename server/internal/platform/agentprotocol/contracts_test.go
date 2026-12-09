package agentprotocol

import (
	"testing"
	"time"
)

func TestAgentEventValidation(t *testing.T) {
	event := AgentEvent{
		Version: VersionV1, EventID: "event-1", EventType: "message.created",
		Channel: "mattermost", TenantID: "tenant-1", PrincipalID: "user-1",
		ConversationID: "conversation-1", MessageID: "message-1", Content: "hello",
		CreatedAt: time.Now(), CorrelationID: "trace-1",
	}
	if err := event.Validate(); err != nil {
		t.Fatal(err)
	}
	event.Content = ""
	if err := event.Validate(); err == nil {
		t.Fatal("empty event content and attachments should fail")
	}
}

func TestDelegatedIdentityIsChannelBound(t *testing.T) {
	identity := testDelegatedIdentity(time.Unix(1_800_000_000, 0))
	if err := identity.ValidateAt(time.Unix(1_800_000_010, 0), "jclaw", "jclaw-mcp", 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if identity.Surface() != "chat" || !identity.AllowsActionClass(ActionClassQuery) || identity.AllowsActionClass(ActionClassExecute) {
		t.Fatalf("unexpected delegated authority: %#v", identity)
	}
}

func testDelegatedIdentity(now time.Time) DelegatedIdentity {
	return DelegatedIdentity{
		Version: VersionV1, Issuer: "jclaw", Audience: "jclaw-mcp", Subject: "user-1",
		AuthorizedParty: "jclaw-hermes-agent", Username: "alice", TenantID: "tenant-1",
		AllowedActionClasses: []string{ActionClassQuery, ActionClassPropose},
		Channel:              "mattermost", ChannelID: "channel-1", ConversationID: "conversation-1",
		AgentKey: "hermes", RunID: "run-1", EventID: "event-1", TokenID: "token-1",
		IssuedAt: now.Unix(), NotBefore: now.Unix(), ExpiresAt: now.Add(10 * time.Minute).Unix(),
	}
}
