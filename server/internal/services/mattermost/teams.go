package mattermost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func (c *Client) UserTeamIDs(ctx context.Context, userID string) ([]string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	status, body, err := c.do(ctx, http.MethodGet, "/users/"+url.PathEscape(userID)+"/teams", nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm list teams %s: %d %s", userID, status, truncateBody(body))
	}
	var teams []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &teams); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(teams))
	for _, team := range teams {
		if id := strings.TrimSpace(team.ID); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

func (c *Client) JoinTeamID(ctx context.Context, teamID string, userID string) error {
	teamID, userID = strings.TrimSpace(teamID), strings.TrimSpace(userID)
	if teamID == "" || userID == "" {
		return nil
	}
	status, body, err := c.do(ctx, http.MethodPost, "/teams/"+url.PathEscape(teamID)+"/members", map[string]any{"team_id": teamID, "user_id": userID})
	if err != nil {
		return err
	}
	if (status >= 200 && status < 300) || status == http.StatusConflict || bytes.Contains(body, []byte("already")) {
		return nil
	}
	return fmt.Errorf("mm join team %s → %s: %d %s", userID, teamID, status, truncateBody(body))
}

type GroupChannel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

func (c *Client) UserGroupChannels(ctx context.Context, userID string) ([]GroupChannel, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	status, body, err := c.do(ctx, http.MethodGet, "/users/"+url.PathEscape(userID)+"/channels", nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm list channels %s: %d %s", userID, status, truncateBody(body))
	}
	var channels []GroupChannel
	if err := json.Unmarshal(body, &channels); err != nil {
		return nil, err
	}
	out := make([]GroupChannel, 0, len(channels))
	for _, channel := range channels {
		if channel.Type == "P" || channel.Type == "G" {
			out = append(out, channel)
		}
	}
	return out, nil
}

func (c *Client) ChannelMemberIDs(ctx context.Context, channelID string) ([]string, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/channels/"+url.PathEscape(strings.TrimSpace(channelID))+"/members?per_page=200", nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("mm channel members %s: %d %s", channelID, status, truncateBody(body))
	}
	var members []struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal(body, &members); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(members))
	for _, member := range members {
		if id := strings.TrimSpace(member.UserID); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

func (c *Client) RemoveChannelMember(ctx context.Context, channelID string, userID string) error {
	channelID, userID = strings.TrimSpace(channelID), strings.TrimSpace(userID)
	if channelID == "" || userID == "" {
		return nil
	}
	status, body, err := c.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID)+"/members/"+url.PathEscape(userID), nil)
	if err != nil {
		return err
	}
	if (status >= 200 && status < 300) || status == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("mm remove %s from channel %s: %d %s", userID, channelID, status, truncateBody(body))
}

func (c *Client) LeaveTeam(ctx context.Context, teamID string, userID string) error {
	teamID, userID = strings.TrimSpace(teamID), strings.TrimSpace(userID)
	if teamID == "" || userID == "" {
		return nil
	}
	status, body, err := c.do(ctx, http.MethodDelete, "/teams/"+url.PathEscape(teamID)+"/members/"+url.PathEscape(userID), nil)
	if err != nil {
		return err
	}
	if (status >= 200 && status < 300) || status == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("mm leave team %s ← %s: %d %s", userID, teamID, status, truncateBody(body))
}
