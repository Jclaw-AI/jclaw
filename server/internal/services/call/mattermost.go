package call

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type mattermostChannelMember struct {
	UserID string `json:"user_id"`
}

type mattermostCallUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	DeleteAt int64  `json:"delete_at"`
	IsBot    bool   `json:"is_bot"`
}

type callPrincipal struct {
	Username         string
	PrincipalType    string
	TestCohort       string
	UserActive       bool
	ProfileActive    bool
	DirectoryVisible bool
}

func (s *Service) resolveInitiatorParticipants(ctx context.Context, r *http.Request, identity requestauth.Identity, channelID string, caller string, requested []string) ([]string, error) {
	caller = normalizeUsername(caller)
	channelMembers, err := s.validateCallChannelScope(ctx, r, identity, channelID, caller)
	if err != nil {
		return nil, err
	}
	participants := uniqueUsernames(requested)
	if hasNonCallerParticipant(participants, caller) {
		if s.db != nil && normalizeMattermostAPIURL(s.config.MattermostAPIURL) != "" {
			memberSet := make(map[string]struct{}, len(channelMembers))
			for _, username := range channelMembers {
				memberSet[normalizeUsername(username)] = struct{}{}
			}
			for _, username := range participants {
				username = normalizeUsername(username)
				if username == "" || username == caller {
					continue
				}
				if _, ok := memberSet[username]; !ok {
					return nil, fmt.Errorf("@%s 不是该频道成员，不能发起通话", username)
				}
			}
		}
		if err := s.validateActiveCallParticipants(ctx, caller, participants); err != nil {
			return nil, err
		}
		return participants, nil
	}
	inferred := withoutUsername(channelMembers, caller)
	inferred, err = s.filterActiveCallParticipants(ctx, caller, inferred)
	if err != nil {
		return nil, err
	}
	participants = uniqueUsernames(append(participants, inferred...))
	if !hasNonCallerParticipant(participants, caller) {
		return nil, errors.New("no call recipients in this channel")
	}
	return participants, nil
}

func (s *Service) validateActiveCallParticipants(ctx context.Context, caller string, participants []string) error {
	if s.db == nil {
		return nil
	}
	caller = normalizeUsername(caller)
	callerPrincipal, found, err := s.callPrincipal(ctx, caller)
	if err != nil {
		return callScopeLookupError{err}
	}
	if !found || !callerPrincipal.callEligible() {
		return errors.New("当前账号不在可通话范围")
	}
	for _, participant := range uniqueUsernames(participants) {
		participant = normalizeUsername(participant)
		if participant == "" || participant == caller {
			continue
		}
		candidate, found, err := s.callPrincipal(ctx, participant)
		if err != nil {
			return callScopeLookupError{err}
		}
		if !found || !candidate.callEligible() {
			return fmt.Errorf("@%s 已离职或不在可通话范围，不能发起通话", participant)
		}
		if !callerPrincipal.canCall(candidate) {
			return fmt.Errorf("@%s 与当前账号不在同一可通话范围", participant)
		}

		allowed, err := s.callCompanyAllows(ctx, caller, participant)
		if err != nil {
			return callScopeLookupError{err}
		}
		if !allowed {
			return callCrossCompanyError{participant: participant}
		}
	}
	return nil
}

func (s *Service) validateCallScope(ctx context.Context, caller string, participant string) error {
	caller = normalizeUsername(caller)
	participant = normalizeUsername(participant)
	if caller == "" || participant == "" {
		return errors.New("通话身份无效")
	}
	return s.validateActiveCallParticipants(ctx, caller, []string{participant})
}

func (s *Service) validateCallChannelScope(ctx context.Context, r *http.Request, identity requestauth.Identity, channelID string, viewer string) ([]string, error) {
	if normalizeUsername(viewer) == "" {
		return nil, errors.New("通话身份无效")
	}
	members, err := s.callChannelScopeMembers(ctx, r, identity, channelID)
	if err != nil {
		return nil, err
	}
	return s.validateCallChannelScopeMembers(ctx, identity, channelID, viewer, members)
}

func (s *Service) callChannelScopeMembers(ctx context.Context, r *http.Request, identity requestauth.Identity, channelID string) ([]string, error) {
	if normalizeMattermostAPIURL(s.config.MattermostAPIURL) == "" && s.db == nil {
		return nil, nil
	}
	return s.mattermostChannelParticipants(ctx, r, identity, channelID, "")
}

func (s *Service) validateCallChannelScopeMembers(ctx context.Context, identity requestauth.Identity, channelID string, viewer string, members []string) ([]string, error) {
	viewer = normalizeUsername(viewer)
	if viewer == "" {
		return nil, errors.New("通话身份无效")
	}
	if normalizeMattermostAPIURL(s.config.MattermostAPIURL) == "" && s.db == nil {
		return []string{viewer}, nil
	}
	member := false
	for _, username := range members {
		if normalizeUsername(username) == viewer {
			member = true
			break
		}
	}
	if !member {
		return nil, errors.New("当前账号不是该频道成员")
	}
	if s.db != nil {
		viewerPrincipal, found, err := s.callPrincipal(ctx, viewer)
		if err != nil {
			return nil, err
		}
		if !found || !viewerPrincipal.callEligible() {
			return nil, errors.New("当前账号不在可通话范围")
		}
		for _, username := range members {
			username = normalizeUsername(username)
			if username == "" || username == viewer {
				continue
			}
			candidate, found, err := s.callPrincipal(ctx, username)
			if err != nil {
				return nil, err
			}

			if !found || !viewerPrincipal.canCall(candidate) {
				return nil, errors.New("该频道包含不同身份范围的成员")
			}
		}
	}
	return members, nil
}

func (s *Service) validateCallDomainScope(ctx context.Context, r *http.Request, identity requestauth.Identity, history CallHistorySession, viewer string) error {
	if syntheticCallChannel(history.ChannelID) {
		return nil
	}
	if err := s.validateCallScope(ctx, history.InitiatorUsername, viewer); err != nil {
		return err
	}
	_, err := s.validateCallChannelScope(ctx, r, identity, history.ChannelID, viewer)
	return err
}

func (s *Service) filterActiveCallParticipants(ctx context.Context, caller string, participants []string) ([]string, error) {
	if s.db == nil {
		return uniqueUsernames(participants), nil
	}
	caller = normalizeUsername(caller)
	callerPrincipal, found, err := s.callPrincipal(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !found || !callerPrincipal.callEligible() {
		return nil, errors.New("当前账号不在可通话范围")
	}
	out := make([]string, 0, len(participants))
	for _, username := range uniqueUsernames(participants) {
		username = normalizeUsername(username)
		if username == "" || username == caller {
			continue
		}
		candidate, found, err := s.callPrincipal(ctx, username)
		if err != nil {
			return nil, err
		}
		if found && candidate.callEligible() && callerPrincipal.canCall(candidate) {

			allowed, err := s.callCompanyAllows(ctx, caller, username)
			if err != nil {
				return nil, err
			}
			if allowed {
				out = append(out, username)
			}
		}
	}
	return out, nil
}

func (s *Service) callPrincipal(ctx context.Context, username string) (callPrincipal, bool, error) {
	var principal callPrincipal
	err := s.db.QueryRowContext(ctx, `
SELECT
  u.username,
  COALESCE(u.principal_type, 'placeholder'),
  COALESCE(NULLIF(BTRIM(u.metadata->>'test_cohort'), ''), ''),
  u.status = 'active',
  COALESCE(ep.active, false),
  COALESCE(ep.directory_visible, false)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)`, normalizeUsername(username)).Scan(
		&principal.Username,
		&principal.PrincipalType,
		&principal.TestCohort,
		&principal.UserActive,
		&principal.ProfileActive,
		&principal.DirectoryVisible,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return callPrincipal{}, false, nil
	}
	if err != nil {
		return callPrincipal{}, false, err
	}
	principal.Username = normalizeUsername(principal.Username)
	principal.PrincipalType = strings.ToLower(strings.TrimSpace(principal.PrincipalType))
	principal.TestCohort = strings.ToLower(strings.TrimSpace(principal.TestCohort))
	return principal, true, nil
}

func (p callPrincipal) callEligible() bool {
	if !p.UserActive || !p.ProfileActive {
		return false
	}
	switch p.PrincipalType {
	case "employee":
		return p.DirectoryVisible
	case "test":
		return p.TestCohort != ""
	default:
		return false
	}
}

func (p callPrincipal) canCall(candidate callPrincipal) bool {
	if p.PrincipalType != candidate.PrincipalType {
		return false
	}
	if p.PrincipalType == "test" {
		return p.TestCohort != "" && p.TestCohort == candidate.TestCohort
	}
	return p.PrincipalType == "employee"
}

func hasNonCallerParticipant(participants []string, caller string) bool {
	caller = normalizeUsername(caller)
	for _, participant := range participants {
		participant = normalizeUsername(participant)
		if participant != "" && participant != caller {
			return true
		}
	}
	return false
}

func (s *Service) mattermostChannelParticipants(ctx context.Context, r *http.Request, identity requestauth.Identity, channelID string, caller string) ([]string, error) {
	apiBase := normalizeMattermostAPIURL(s.config.MattermostAPIURL)
	if apiBase == "" {
		return nil, errors.New("JCLAW_MM_API_URL not configured")
	}
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, errors.New("channel_id required")
	}

	tokens := s.mattermostMemberLookupTokens(r, identity)
	if len(tokens) == 0 {
		return nil, errors.New("Mattermost token not configured")
	}
	var lastErr error
	for _, token := range tokens {
		out, err := s.mattermostChannelParticipantsWithToken(ctx, apiBase, token, channelID, caller)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return []string{}, nil
}

func (s *Service) isMattermostChannelMember(ctx context.Context, r *http.Request, identity requestauth.Identity, channelID string, username string) (bool, error) {
	members, err := s.mattermostChannelParticipants(ctx, r, identity, channelID, "")
	if err != nil {
		return false, err
	}
	wanted := normalizeUsername(username)
	for _, member := range members {
		if normalizeUsername(member) == wanted {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) mattermostChannelParticipantsWithToken(ctx context.Context, apiBase string, token string, channelID string, caller string) ([]string, error) {
	const pageSize = 200
	members := make([]mattermostChannelMember, 0, pageSize)
	for page := 0; page < 100; page++ {
		var batch []mattermostChannelMember
		apiPath := "/channels/" + url.PathEscape(channelID) + "/members?page=" + strconv.Itoa(page) + "&per_page=" + strconv.Itoa(pageSize)
		if err := mattermostCallJSON(ctx, apiBase, token, http.MethodGet, apiPath, nil, &batch); err != nil {
			return nil, fmt.Errorf("resolve call members: %w", err)
		}
		members = append(members, batch...)
		if len(batch) < pageSize {
			break
		}
		if page == 99 {
			return nil, errors.New("resolve call members: channel member pagination limit exceeded")
		}
	}
	userIDs := make([]string, 0, len(members))
	for _, member := range members {
		userID := strings.TrimSpace(member.UserID)
		if userID != "" {
			userIDs = append(userIDs, userID)
		}
	}
	if len(userIDs) == 0 {
		return []string{}, nil
	}

	userLookupToken := firstNonEmpty(strings.TrimSpace(s.config.MattermostBotToken), token)
	users := make([]mattermostCallUser, 0, len(userIDs))
	for start := 0; start < len(userIDs); start += pageSize {
		end := start + pageSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		var batch []mattermostCallUser
		if err := mattermostCallJSON(ctx, apiBase, userLookupToken, http.MethodPost, "/users/ids", userIDs[start:end], &batch); err != nil {
			return nil, fmt.Errorf("resolve call users: %w", err)
		}
		users = append(users, batch...)
	}
	caller = normalizeUsername(caller)
	botUserID := strings.TrimSpace(s.config.MattermostBotUserID)
	out := []string{}
	for _, user := range users {
		username := normalizeUsername(user.Username)
		if username == "" || username == caller || user.DeleteAt > 0 || user.IsBot || strings.TrimSpace(user.ID) == botUserID {
			continue
		}
		out = append(out, username)
	}
	return uniqueUsernames(out), nil
}

func mattermostCallJSON(ctx context.Context, apiBase string, token string, method string, apiPath string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, apiBase+apiPath, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("MM %d: %s", res.StatusCode, mattermostCallErrorMessage(resBody))
	}
	if out == nil || len(bytes.TrimSpace(resBody)) == 0 {
		return nil
	}
	return json.Unmarshal(resBody, out)
}

func mattermostCallErrorMessage(body []byte) string {
	raw := strings.TrimSpace(string(body))
	if raw == "" {
		return "empty response"
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
		for _, key := range []string{"message", "error", "id"} {
			if value := strings.TrimSpace(fmt.Sprint(parsed[key])); value != "" && value != "<nil>" {
				return value
			}
		}
	}
	if len(raw) > 200 {
		return raw[:200]
	}
	return raw
}

func mattermostCallForbidden(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "MM 403:")
}

func (s *Service) ensureMattermostBotChannelMember(ctx context.Context, apiBase string, token string, channelID string) error {
	botUserID := strings.TrimSpace(s.config.MattermostBotUserID)
	if botUserID == "" {
		return errors.New("Mattermost bot user id not configured")
	}
	return mattermostCallJSON(ctx, apiBase, token, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/members", map[string]any{"user_id": botUserID}, nil)
}

func normalizeMattermostAPIURL(value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(value), "/api/v4") {
		return value
	}
	return value + "/api/v4"
}
