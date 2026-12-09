package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const storedUserTokenTTL = 20 * time.Minute

type storedUserToken struct {
	token    string
	mmUserID string
	expires  time.Time
}

var (
	storedUserTokenMu    sync.Mutex
	storedUserTokenCache = map[string]storedUserToken{}
)

func (s *Service) storedUserClient(ctx context.Context, username string) (mattermostUserClient, string, error) {
	username = normalizeUsername(username)
	if username == "" {
		return mattermostUserClient{}, "", errors.New("username 必填")
	}
	apiBase := normalizeChatMattermostAPIURL(s.config.MattermostAPIURL)
	if apiBase == "" {
		return mattermostUserClient{}, "", errors.New("Mattermost API 未配置")
	}

	storedUserTokenMu.Lock()
	cached, hit := storedUserTokenCache[username]
	storedUserTokenMu.Unlock()
	if hit && time.Now().Before(cached.expires) && cached.token != "" {
		return mattermostUserClient{
			apiBase: apiBase,
			token:   cached.token,
			client:  &http.Client{Timeout: 20 * time.Second},
		}, cached.mmUserID, nil
	}

	cred, err := s.storedUserMattermostCredential(ctx, username)
	if err != nil {
		return mattermostUserClient{}, "", err
	}
	mmUserID := cred.mmUserID

	var token string
	if strings.TrimSpace(cred.accessTokenEnc) != "" {
		if pat, derr := s.decryptVaultValue(cred.accessTokenEnc); derr == nil && strings.TrimSpace(pat) != "" {
			token = strings.TrimSpace(pat)
		}
	}

	if token == "" {
		if strings.TrimSpace(cred.passwordEnc) == "" {
			return mattermostUserClient{}, "", fmt.Errorf("%s 尚未配置 Mattermost 访问令牌,请先配置 Mattermost 个人访问令牌", username)
		}
		password, derr := s.decryptVaultValue(cred.passwordEnc)
		if derr != nil || strings.TrimSpace(password) == "" {
			return mattermostUserClient{}, "", fmt.Errorf("%s 的 Mattermost 凭证无法解出(旧数据),请配置 Mattermost 个人访问令牌", username)
		}
		sessionToken, loginUserID, lerr := mattermostLoginForToken(ctx, apiBase, cred.loginID, password)
		if lerr != nil {
			return mattermostUserClient{}, "", lerr
		}
		token = sessionToken
		if strings.TrimSpace(mmUserID) == "" {
			mmUserID = loginUserID
		}
	}

	client := mattermostUserClient{
		apiBase: apiBase,
		token:   token,
		client:  &http.Client{Timeout: 20 * time.Second},
	}

	if strings.TrimSpace(mmUserID) == "" {
		if selfID, merr := mattermostSelfUserID(ctx, apiBase, token); merr == nil {
			mmUserID = selfID
		}
	}

	storedUserTokenMu.Lock()
	storedUserTokenCache[username] = storedUserToken{token: token, mmUserID: mmUserID, expires: time.Now().Add(storedUserTokenTTL)}
	storedUserTokenMu.Unlock()

	return client, mmUserID, nil
}

func mattermostSelfUserID(ctx context.Context, apiBase, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/users/me", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("Mattermost /users/me HTTP %d", res.StatusCode)
	}
	var user struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&user); err != nil {
		return "", err
	}
	return strings.TrimSpace(user.ID), nil
}

type storedUserCredential struct {
	loginID        string
	accessTokenEnc string
	passwordEnc    string
	mmUserID       string
}

func (s *Service) storedUserMattermostCredential(ctx context.Context, username string) (storedUserCredential, error) {
	if s.db == nil {
		return storedUserCredential{}, errors.New("数据库不可用")
	}
	var email, mmUser, patEnc, pwdEnc, mmID string
	queryErr := s.db.QueryRowContext(ctx, `
SELECT COALESCE(u.email,''),
       COALESCE(p.mattermost_username,''),
       COALESCE(p.profile->>'mm_access_token_enc',''),
       COALESCE(p.profile->>'mm_password_enc',''),
       COALESCE(u.mattermost_user_id,'')
FROM users u
JOIN employee_profiles p ON p.user_id = u.id
WHERE u.username = $1`, username).Scan(&email, &mmUser, &patEnc, &pwdEnc, &mmID)
	if queryErr != nil {
		return storedUserCredential{}, fmt.Errorf("查不到 %s 的账号资料: %w", username, queryErr)
	}
	loginID := strings.TrimSpace(email)
	if loginID == "" {
		loginID = strings.TrimSpace(mmUser)
	}
	return storedUserCredential{
		loginID:        loginID,
		accessTokenEnc: strings.TrimSpace(patEnc),
		passwordEnc:    strings.TrimSpace(pwdEnc),
		mmUserID:       strings.TrimSpace(mmID),
	}, nil
}

func mattermostLoginForToken(ctx context.Context, apiBase, loginID, password string) (string, string, error) {
	payload, _ := json.Marshal(map[string]string{"login_id": loginID, "password": password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(apiBase, "/")+"/users/login", strings.NewReader(string(payload)))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", "", fmt.Errorf("Mattermost 登录失败: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", "", fmt.Errorf("Mattermost 登录被拒(HTTP %d),该账号凭证可能已变更,请让本人在平台重新登录一次", res.StatusCode)
	}
	token := strings.TrimSpace(res.Header.Get("Token"))
	var user struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&user)
	if token == "" {
		return "", "", errors.New("Mattermost 未返回登录 token")
	}
	return token, strings.TrimSpace(user.ID), nil
}
