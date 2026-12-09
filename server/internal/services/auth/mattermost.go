package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type MattermostClient interface {
	Login(ctx context.Context, loginID string, password string) (MattermostLogin, error)
	Logout(ctx context.Context, token string) error
}

type MattermostLogin struct {
	User  MattermostUser
	Token string
}

type MattermostUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Roles       string `json:"roles"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Nickname    string `json:"nickname"`
	Position    string `json:"position"`
	DeleteAt    int64  `json:"delete_at"`
	LastPicture int64  `json:"last_picture_update"`
}

type HTTPMattermostClient struct {
	apiURL string
	client *http.Client
}

func NewHTTPMattermostClient(apiURL string, client *http.Client) *HTTPMattermostClient {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &HTTPMattermostClient{
		apiURL: normalizeMattermostAPIURL(apiURL),
		client: client,
	}
}

func (c *HTTPMattermostClient) Login(ctx context.Context, loginID string, password string) (MattermostLogin, error) {
	body, err := json.Marshal(map[string]string{
		"login_id": loginID,
		"password": password,
	})
	if err != nil {
		return MattermostLogin{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL+"/users/login", bytes.NewReader(body))
	if err != nil {
		return MattermostLogin{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return MattermostLogin{}, err
	}
	defer res.Body.Close()

	resBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return MattermostLogin{}, fmt.Errorf("%s", mattermostErrorMessage(resBody, res.StatusCode))
	}
	var user MattermostUser
	if err := json.Unmarshal(resBody, &user); err != nil {
		return MattermostLogin{}, err
	}
	token := res.Header.Get("Token")
	if token == "" {
		token = res.Header.Get("token")
	}
	return MattermostLogin{User: user, Token: token}, nil
}

func (c *HTTPMattermostClient) Logout(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL+"/users/logout", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("mattermost logout failed: HTTP %d", res.StatusCode)
}

func mattermostErrorMessage(body []byte, status int) string {
	var parsed struct {
		Message string `json:"message"`
		ID      string `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && strings.TrimSpace(parsed.Message) != "" {
		return parsed.Message
	}
	return fmt.Sprintf("Mattermost 登录失败: HTTP %d", status)
}

func normalizeMattermostAPIURL(value string) string {
	base := strings.TrimRight(strings.TrimSpace(value), "/")
	if base == "" {
		base = "http://127.0.0.1:8065"
	}
	if strings.HasSuffix(strings.ToLower(base), "/api/v4") {
		return base
	}
	return base + "/api/v4"
}
