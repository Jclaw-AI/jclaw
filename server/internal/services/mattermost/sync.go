package mattermost

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Config struct {
	APIURL   string
	BotToken string
	TeamID   string
}

func ConfigFromEnv() Config {
	return Config{
		APIURL:   firstNonEmptyEnv("JCLAW_PEOPLE_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "MATTERMOST_API_URL"),
		BotToken: firstNonEmptyEnv("JCLAW_PEOPLE_MATTERMOST_BOT_TOKEN", "MATTERMOST_BOT_TOKEN"),
		TeamID:   firstNonEmptyEnv("JCLAW_PEOPLE_MATTERMOST_TEAM_ID", "MATTERMOST_TEAM_ID"),
	}
}

type Client struct {
	apiURL string
	token  string
	teamID string
	http   *http.Client
}

func NewClient(cfg Config) *Client {
	apiURL := strings.TrimSpace(cfg.APIURL)
	token := strings.TrimSpace(cfg.BotToken)
	if apiURL == "" || token == "" {
		return nil
	}
	return &Client{
		apiURL: normalizeAPIURL(apiURL),
		token:  token,
		teamID: strings.TrimSpace(cfg.TeamID),
		http:   &http.Client{Timeout: 15 * time.Second},
	}
}

type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	DeleteAt int64  `json:"delete_at"`
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		return res.StatusCode, nil, err
	}
	return res.StatusCode, out, nil
}

func (c *Client) GetUserByID(ctx context.Context, id string) (*User, error) {
	if id == "" {
		return nil, nil
	}
	status, body, err := c.do(ctx, http.MethodGet, "/users/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm get user by id %s: %d %s", id, status, truncateBody(body))
	}
	var u User
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *Client) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, nil
	}
	status, body, err := c.do(ctx, http.MethodGet, "/users/email/"+url.PathEscape(email), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm get user by email %s: %d %s", email, status, truncateBody(body))
	}
	var u User
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *Client) CreateUser(ctx context.Context, username, email, displayName, password string) (*User, error) {
	firstName, lastName := splitDisplayName(displayName)
	payload := map[string]any{
		"username":   username,
		"email":      email,
		"password":   password,
		"first_name": firstName,
		"last_name":  lastName,
	}
	status, body, err := c.do(ctx, http.MethodPost, "/users", payload)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm create user %s: %d %s", username, status, truncateBody(body))
	}
	var u User
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *Client) JoinTeam(ctx context.Context, userID string) error {
	if c.teamID == "" || userID == "" {
		return nil
	}
	payload := map[string]any{"team_id": c.teamID, "user_id": userID}
	status, body, err := c.do(ctx, http.MethodPost, "/teams/"+url.PathEscape(c.teamID)+"/members", payload)
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusConflict || bytes.Contains(body, []byte("already")) {
		return nil
	}
	return fmt.Errorf("mm join team %s: %d %s", userID, status, truncateBody(body))
}

var ErrUserNotFound = errors.New("mm user not found")

func (c *Client) Deactivate(ctx context.Context, userID string) error {
	if userID == "" {
		return nil
	}
	status, body, err := c.do(ctx, http.MethodPut, "/users/"+url.PathEscape(userID)+"/active", map[string]any{"active": false})
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("mm deactivate %s: %d %s: %w", userID, status, truncateBody(body), ErrUserNotFound)
	}
	return fmt.Errorf("mm deactivate %s: %d %s", userID, status, truncateBody(body))
}

func (c *Client) Activate(ctx context.Context, userID string) error {
	if userID == "" {
		return nil
	}
	status, body, err := c.do(ctx, http.MethodPut, "/users/"+url.PathEscape(userID)+"/active", map[string]any{"active": true})
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return fmt.Errorf("mm activate %s: %d %s", userID, status, truncateBody(body))
}

type EnsureResult struct {
	UserID  string
	Action  string
	TempPW  string
	Warning string
}

func EnsureUser(ctx context.Context, c *Client, username, email, displayName, status, currentID string) (EnsureResult, error) {
	if c == nil {
		return EnsureResult{Action: "skipped-not-configured"}, nil
	}
	if strings.TrimSpace(username) == "" {
		return EnsureResult{Action: "skipped"}, nil
	}

	if currentID != "" {
		existing, err := c.GetUserByID(ctx, currentID)
		if err != nil {
			return EnsureResult{}, fmt.Errorf("lookup existing id: %w", err)
		}
		if existing != nil {
			res := EnsureResult{UserID: existing.ID, Action: "ok"}
			if inactiveLifecycleStatus(status) && existing.DeleteAt == 0 {
				if err := c.Deactivate(ctx, existing.ID); err != nil {
					res.Warning = "deactivate existing user failed: " + err.Error()
				} else {
					res.Action = "deactivated"
				}
			} else if !inactiveLifecycleStatus(status) && existing.DeleteAt != 0 {
				res.Action = "ok-inactive"
				res.Warning = "Mattermost user is inactive; explicit employee reactivation is required"
			}
			return res, nil
		}

	}

	if email != "" {
		found, err := c.GetUserByEmail(ctx, email)
		if err != nil {
			return EnsureResult{}, fmt.Errorf("lookup by email: %w", err)
		}
		if found != nil {
			res := EnsureResult{UserID: found.ID, Action: "linked-by-email"}
			if inactiveLifecycleStatus(status) && found.DeleteAt == 0 {
				if err := c.Deactivate(ctx, found.ID); err != nil {
					res.Warning = "deactivate after relink failed: " + err.Error()
				} else {
					res.Action = "linked-by-email-and-deactivated"
				}
			}
			return res, nil
		}
	}

	if email == "" {
		return EnsureResult{Action: "skipped"}, errors.New("missing email, cannot create mm user")
	}
	pw, err := RandomPassword()
	if err != nil {
		return EnsureResult{}, err
	}
	created, err := c.CreateUser(ctx, username, email, displayName, pw)
	if err != nil {
		return EnsureResult{}, err
	}
	res := EnsureResult{UserID: created.ID, Action: "created", TempPW: pw}
	if err := c.JoinTeam(ctx, created.ID); err != nil {
		res.Warning = "join team failed: " + err.Error()
	}
	if inactiveLifecycleStatus(status) {
		if err := c.Deactivate(ctx, created.ID); err != nil {
			if res.Warning != "" {
				res.Warning += "; "
			}
			res.Warning += "deactivate failed: " + err.Error()
		} else {
			res.Action = "created-and-deactivated"
		}
	}
	return res, nil
}

func inactiveLifecycleStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "disabled", "deleted", "inactive", "offboarded":
		return true
	default:
		return false
	}
}

func RandomPassword() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func normalizeAPIURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return ""
	}
	if strings.HasSuffix(raw, "/api/v4") {
		return raw
	}
	return raw + "/api/v4"
}

func splitDisplayName(name string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(name))
	switch len(parts) {
	case 0:
		return "", ""
	case 1:
		return parts[0], ""
	default:
		return parts[0], strings.Join(parts[1:], " ")
	}
}

func truncateBody(body []byte) string {
	if len(body) <= 200 {
		return string(body)
	}
	return string(body[:200]) + "…"
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}
