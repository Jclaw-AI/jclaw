package agentprotocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var acceptanceRunMarkerPattern = regexp.MustCompile(`^gha:([1-9][0-9]*):([0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$`)

const (
	VersionV1 = "jclaw.agent.v1"

	ActionClassQuery   = "query"
	ActionClassPropose = "propose"
	ActionClassExecute = "execute"
)

type AgentEvent struct {
	Version        string                `json:"version"`
	EventID        string                `json:"event_id"`
	EventType      string                `json:"event_type"`
	Channel        string                `json:"channel"`
	ChannelID      string                `json:"channel_id,omitempty"`
	TenantID       string                `json:"tenant_id"`
	PrincipalID    string                `json:"principal_id"`
	ConversationID string                `json:"conversation_id"`
	ThreadID       string                `json:"thread_id,omitempty"`
	MessageID      string                `json:"message_id"`
	ReplyTo        string                `json:"reply_to,omitempty"`
	Content        string                `json:"content,omitempty"`
	Attachments    []AgentAttachment     `json:"attachments,omitempty"`
	Locale         string                `json:"locale,omitempty"`
	CreatedAt      time.Time             `json:"created_at"`
	CorrelationID  string                `json:"correlation_id"`
	RunID          string                `json:"run_id,omitempty"`
	Context        []AgentContextMessage `json:"context,omitempty"`
	Acceptance     *AcceptanceContext    `json:"acceptance,omitempty"`
}

type AgentContextMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AcceptanceContext struct {
	Version       string `json:"version"`
	RunMarker     string `json:"run_marker"`
	GitHubRunID   int64  `json:"github_run_id"`
	Nonce         string `json:"nonce"`
	Username      string `json:"username"`
	NonPersistent bool   `json:"non_persistent"`
	ExpiresAt     int64  `json:"expires_at"`
}

func (acceptance AcceptanceContext) ValidateAt(now time.Time, username string, delegationExpiresAt int64) error {
	if acceptance.Version != "v1" || !acceptance.NonPersistent {
		return errors.New("acceptance context must be non-persistent v1")
	}
	if acceptance.GitHubRunID <= 0 || strings.TrimSpace(acceptance.Username) == "" ||
		!strings.EqualFold(strings.TrimSpace(acceptance.Username), strings.TrimSpace(username)) {
		return errors.New("acceptance identity binding is invalid")
	}
	matches := acceptanceRunMarkerPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(acceptance.RunMarker)))
	if len(matches) != 3 || matches[1] != fmt.Sprintf("%d", acceptance.GitHubRunID) || matches[2] != strings.ToLower(strings.TrimSpace(acceptance.Nonce)) {
		return errors.New("acceptance run marker is invalid")
	}
	if acceptance.ExpiresAt <= 0 || (!now.IsZero() && now.Unix() >= acceptance.ExpiresAt) ||
		(delegationExpiresAt > 0 && acceptance.ExpiresAt > delegationExpiresAt) {
		return errors.New("acceptance context has expired or exceeds delegation lifetime")
	}
	return nil
}

type AgentAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

func (event AgentEvent) Validate() error {
	if strings.TrimSpace(event.Version) != VersionV1 {
		return fmt.Errorf("unsupported agent event version %q", event.Version)
	}
	required := map[string]string{
		"event_id": event.EventID, "event_type": event.EventType, "channel": event.Channel,
		"principal_id":    event.PrincipalID,
		"conversation_id": event.ConversationID, "message_id": event.MessageID,
		"correlation_id": event.CorrelationID,
	}
	for field, value := range required {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("agent event %s is required", field)
		}
	}
	if event.CreatedAt.IsZero() {
		return errors.New("agent event created_at is required")
	}
	if strings.TrimSpace(event.Content) == "" && len(event.Attachments) == 0 {
		return errors.New("agent event must contain content or an attachment")
	}
	if len(event.Context) > 200 {
		return errors.New("agent event context is too large")
	}
	for _, message := range event.Context {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if (role != "user" && role != "assistant") || strings.TrimSpace(message.Content) == "" || len([]rune(message.Content)) > 100_000 {
			return errors.New("agent event context is invalid")
		}
	}
	return nil
}

type OrganizationScope struct {
	Departments []string `json:"departments,omitempty"`
	Groups      []string `json:"groups,omitempty"`
	Projects    []string `json:"projects,omitempty"`
}

type DelegatedIdentity struct {
	Version              string             `json:"ver"`
	Issuer               string             `json:"iss"`
	Audience             string             `json:"aud"`
	Subject              string             `json:"sub"`
	AuthorizedParty      string             `json:"azp"`
	Username             string             `json:"username"`
	TenantID             string             `json:"tenant_id"`
	MattermostTokenEnc   string             `json:"mm_token_enc,omitempty"`
	RoleIDs              []string           `json:"role_ids,omitempty"`
	OrganizationScope    OrganizationScope  `json:"org_scope,omitempty"`
	PermissionScopes     []string           `json:"permission_scopes,omitempty"`
	AllowedActionClasses []string           `json:"allowed_action_classes"`
	Channel              string             `json:"channel"`
	ChannelID            string             `json:"channel_id,omitempty"`
	ConversationID       string             `json:"conversation_id"`
	AgentKey             string             `json:"agent_key"`
	RunID                string             `json:"run_id"`
	EventID              string             `json:"event_id"`
	TokenID              string             `json:"jti"`
	AuthorityVersion     int64              `json:"authz_ver,omitempty"`
	IssuedAt             int64              `json:"iat"`
	NotBefore            int64              `json:"nbf"`
	ExpiresAt            int64              `json:"exp"`
	Acceptance           *AcceptanceContext `json:"acceptance,omitempty"`
}

func (identity DelegatedIdentity) AllowsActionClass(class string) bool {
	class = strings.ToLower(strings.TrimSpace(class))
	for _, allowed := range identity.AllowedActionClasses {
		if strings.EqualFold(strings.TrimSpace(allowed), class) {
			return true
		}
	}
	return false
}

func (identity DelegatedIdentity) Surface() string {
	switch strings.ToLower(strings.TrimSpace(identity.Channel)) {
	case "voice", "livekit", "phone":
		return "voice"
	default:
		return "chat"
	}
}

func (identity DelegatedIdentity) ValidateAt(now time.Time, issuer, audience string, maxTTL time.Duration) error {
	if strings.TrimSpace(identity.Version) != VersionV1 {
		return fmt.Errorf("unsupported delegated identity version %q", identity.Version)
	}
	required := map[string]string{
		"iss": identity.Issuer, "aud": identity.Audience, "sub": identity.Subject,
		"azp": identity.AuthorizedParty, "username": identity.Username,
		"tenant_id": identity.TenantID, "channel": identity.Channel,
		"conversation_id": identity.ConversationID, "agent_key": identity.AgentKey,
		"run_id": identity.RunID, "event_id": identity.EventID, "jti": identity.TokenID,
	}
	for field, value := range required {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("delegated identity %s is required", field)
		}
	}
	if issuer != "" && identity.Issuer != issuer {
		return errors.New("delegated identity issuer mismatch")
	}
	if audience != "" && identity.Audience != audience {
		return errors.New("delegated identity audience mismatch")
	}
	if len(identity.AllowedActionClasses) == 0 {
		return errors.New("delegated identity has no allowed action classes")
	}
	for _, class := range identity.AllowedActionClasses {
		switch strings.ToLower(strings.TrimSpace(class)) {
		case ActionClassQuery, ActionClassPropose, ActionClassExecute:
		default:
			return fmt.Errorf("unsupported delegated action class %q", class)
		}
	}
	if identity.IssuedAt <= 0 || identity.NotBefore <= 0 || identity.ExpiresAt <= 0 || identity.ExpiresAt <= identity.IssuedAt {
		return errors.New("delegated identity time claims are invalid")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUnix := now.Unix()
	if nowUnix < identity.NotBefore {
		return errors.New("delegated identity is not active yet")
	}
	if nowUnix >= identity.ExpiresAt {
		return errors.New("delegated identity has expired")
	}
	if maxTTL > 0 && time.Duration(identity.ExpiresAt-identity.IssuedAt)*time.Second > maxTTL {
		return errors.New("delegated identity lifetime exceeds policy")
	}
	if identity.Acceptance != nil {
		if err := identity.Acceptance.ValidateAt(now, identity.Username, identity.ExpiresAt); err != nil {
			return err
		}
	}
	return nil
}

type ActionContractRef struct {
	ProviderID    string `json:"provider_id"`
	ToolName      string `json:"tool_name"`
	ModelName     string `json:"model_name"`
	SchemaVersion string `json:"schema_version"`
}

type PendingAction struct {
	Version               string            `json:"version"`
	ActionRunID           string            `json:"action_run_id"`
	Contract              ActionContractRef `json:"contract"`
	State                 string            `json:"state"`
	RiskLevel             string            `json:"risk_level"`
	ConfirmationPolicy    string            `json:"confirmation_policy"`
	TenantID              string            `json:"tenant_id"`
	PrincipalID           string            `json:"principal_id"`
	Username              string            `json:"username"`
	Channel               string            `json:"channel"`
	ChannelID             string            `json:"channel_id,omitempty"`
	ConversationID        string            `json:"conversation_id,omitempty"`
	AgentRunID            string            `json:"agent_run_id,omitempty"`
	ArgumentsHash         string            `json:"arguments_hash"`
	ExpectedObjectVersion string            `json:"expected_object_version,omitempty"`
	IdempotencyKey        string            `json:"idempotency_key"`
	Nonce                 string            `json:"nonce"`
	Preview               json.RawMessage   `json:"preview"`
	ActionVersion         int               `json:"action_version"`
	ExpiresAt             time.Time         `json:"expires_at"`
	CreatedAt             time.Time         `json:"created_at"`
}

type ExecutionReceipt struct {
	Version          string            `json:"version"`
	ReceiptID        string            `json:"receipt_id"`
	ActionRunID      string            `json:"action_run_id"`
	Contract         ActionContractRef `json:"contract"`
	Status           string            `json:"status"`
	State            string            `json:"state"`
	TenantID         string            `json:"tenant_id"`
	PrincipalID      string            `json:"principal_id"`
	Username         string            `json:"username"`
	Channel          string            `json:"channel"`
	ChannelID        string            `json:"channel_id,omitempty"`
	ConversationID   string            `json:"conversation_id,omitempty"`
	AgentRunID       string            `json:"agent_run_id,omitempty"`
	ArgumentsHash    string            `json:"arguments_hash"`
	IdempotencyKey   string            `json:"idempotency_key"`
	Attempt          int               `json:"attempt"`
	ActionVersion    int               `json:"action_version"`
	ResultText       string            `json:"result_text,omitempty"`
	StructuredResult json.RawMessage   `json:"structured_result,omitempty"`
	Error            string            `json:"error,omitempty"`
	StartedAt        *time.Time        `json:"started_at,omitempty"`
	CompletedAt      *time.Time        `json:"completed_at,omitempty"`
	IssuedAt         time.Time         `json:"issued_at"`
}
