package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sessionstate"
)

type loginClientFields struct {
	Platform   string `json:"client_platform"`
	Platform2  string `json:"platform"`
	DeviceID   string `json:"device_id"`
	ClientName string `json:"client_name"`
}

func (f loginClientFields) platform() string {
	return firstNonEmpty(f.Platform, f.Platform2)
}

func (s *Service) signAndRegisterSession(ctx context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
	token, payload, err := s.signSessionOnly(ctx, r, payload, fields)
	if err != nil {
		return "", SessionPayload{}, err
	}
	if err := s.registerSignedSession(ctx, r, payload); err != nil {
		return "", SessionPayload{}, err
	}
	return token, payload, nil
}

func (s *Service) signSessionOnly(_ context.Context, r *http.Request, payload SessionPayload, fields loginClientFields) (string, SessionPayload, error) {
	now := time.Now()
	payload.Username = normalizeUsername(payload.Username)
	if strings.TrimSpace(payload.SessionID) == "" {
		payload.SessionID = sessionstate.NewSessionID()
	}
	info := sessionstate.ClientInfoFromRequestWithTrustedProxies(r, fields.platform(), fields.DeviceID, fields.ClientName, payload.AuthMethod, s.config.TrustedProxyCIDRs, s.config.TrustedProxyHeader)
	payload.ClientPlatform = info.Platform
	payload.DeviceID = info.DeviceID
	payload.ClientName = info.ClientName
	if payload.IssuedAtUnixMillis == 0 {
		payload.IssuedAtUnixMillis = now.UnixMilli()
	}
	if payload.ExpiresAtUnixMillis == 0 {
		payload.ExpiresAtUnixMillis = now.Add(s.session.TTL()).UnixMilli()
	}
	token, err := s.session.Sign(payload)
	if err != nil {
		return "", SessionPayload{}, err
	}
	return token, payload, nil
}

func (s *Service) registerSignedSession(ctx context.Context, r *http.Request, payload SessionPayload) error {
	info := sessionstate.ClientInfoFromRequestWithTrustedProxies(r, payload.ClientPlatform, payload.DeviceID, payload.ClientName, payload.AuthMethod, s.config.TrustedProxyCIDRs, s.config.TrustedProxyHeader)
	return sessionstate.Register(ctx, s.db, sessionstate.ActiveSession{
		Username:   payload.Username,
		Platform:   payload.ClientPlatform,
		DeviceID:   payload.DeviceID,
		SessionID:  payload.SessionID,
		AuthMethod: payload.AuthMethod,
		ClientName: payload.ClientName,
		UserAgent:  info.UserAgent,
		IP:         info.IP,
		ExpiresAt:  time.UnixMilli(payload.ExpiresAtUnixMillis),
	})
}

func (s *Service) activeSessionValid(ctx context.Context, payload SessionPayload) (sessionstate.ValidationResult, error) {
	if !sessionstate.ShouldEnforce(payload.Username, payload.ClientPlatform, payload.SessionID) {
		return sessionstate.ValidationResult{Active: true, Reason: "legacy_session"}, nil
	}
	return sessionstate.Validate(ctx, s.db, payload.Username, payload.ClientPlatform, payload.DeviceID, payload.SessionID, time.Now())
}

func (s *Service) clearActiveSession(ctx context.Context, payload SessionPayload) {
	if !sessionstate.ShouldEnforce(payload.Username, payload.ClientPlatform, payload.SessionID) {
		return
	}
	_ = sessionstate.Clear(ctx, s.db, payload.Username, payload.ClientPlatform, payload.DeviceID, payload.SessionID)
}

func (s *Service) touchActiveSession(ctx context.Context, payload SessionPayload) {
	if !sessionstate.ShouldEnforce(payload.Username, payload.ClientPlatform, payload.SessionID) || payload.ExpiresAtUnixMillis <= 0 {
		return
	}
	_ = sessionstate.Touch(ctx, s.db, payload.Username, payload.ClientPlatform, payload.DeviceID, payload.SessionID, time.UnixMilli(payload.ExpiresAtUnixMillis))
}
