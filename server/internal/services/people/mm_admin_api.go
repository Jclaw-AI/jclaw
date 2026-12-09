package people

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	mmsync "github.com/Jclaw-AI/jclaw/server/internal/services/mattermost"
)

func (s *Service) mattermostAdminToken() string {
	return firstNonEmpty(strings.TrimSpace(s.config.MattermostAdminToken), strings.TrimSpace(s.config.MattermostBotToken))
}

func (s *Service) mattermostAdminClient() *mmsync.Client {
	return mmsync.NewClient(mmsync.Config{APIURL: s.config.MattermostAPIURL, BotToken: s.mattermostAdminToken(), TeamID: s.config.MattermostTeamID})
}

func (s *Service) mattermostAdminRequest(ctx context.Context, method string, path string, payload any) (int, []byte, error) {
	apiURL := normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL)
	token := s.mattermostAdminToken()
	if apiURL == "" || token == "" {
		return 0, nil, errCompanyTeamUnavailable
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := peopleMattermostHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, raw, nil
}

func (s *Service) createCompanyMattermostTeam(ctx context.Context, name, displayName string) (string, error) {
	status, raw, err := s.mattermostAdminRequest(ctx, http.MethodPost, "/teams", map[string]any{
		"name":         name,
		"display_name": displayName,
		"type":         "I",
	})
	if err != nil {
		return "", err
	}
	if status >= 200 && status < 300 {
		var team struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &team) == nil && strings.TrimSpace(team.ID) != "" {
			return strings.TrimSpace(team.ID), nil
		}
		return s.findMattermostTeamID(ctx, name)
	}
	text := strings.ToLower(string(raw))
	if strings.Contains(text, "already exists") || strings.Contains(text, "domain_exists") {
		return s.findMattermostTeamID(ctx, name)
	}
	return "", errors.New("HTTP " + strconv.Itoa(status) + " " + truncatePeopleText(strings.TrimSpace(string(raw)), 200))
}

func (s *Service) findMattermostTeamID(ctx context.Context, name string) (string, error) {
	status, raw, err := s.mattermostAdminRequest(ctx, http.MethodGet, "/teams/name/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	if status >= 200 && status < 300 {
		var team struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &team) == nil && strings.TrimSpace(team.ID) != "" {
			return strings.TrimSpace(team.ID), nil
		}
	}
	return "", errors.New("MM team「" + name + "」建好了但没查到它的 id")
}
