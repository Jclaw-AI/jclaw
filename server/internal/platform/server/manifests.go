package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
)

func (s *Server) handleManifests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !s.requireManifestPermission(w, r, []string{"auth.role.read", "auth.permission.read", "authz.read", "admin.system.read"}) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"manifests": s.store.List(),
		})
	case http.MethodPost:
		if !s.requireManifestPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}) {
			return
		}
		m, baseURL, status, err := decodeManifestMutation(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(baseURL) == "" {
			writeError(w, http.StatusBadRequest, "base_url required")
			return
		}
		if err := m.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		record := registry.AppRecord{
			ID:       m.ID,
			BaseURL:  baseURL,
			Manifest: m,
			Status:   firstNonEmpty(status, "registered"),
		}
		if err := s.store.Upsert(record); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.syncManifestPermissions(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "app": record})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleManifestByID(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/manifests/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "invalid manifest id")
		return
	}
	if len(parts) == 1 {
		s.handleManifestRecord(w, r, id)
		return
	}
	switch parts[1] {
	case "refresh":
		s.handleManifestRefresh(w, r, id)
	case "menus":
		s.handleManifestMenu(w, r, id, strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/manifests/"+parts[0]+"/menus"), "/"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleManifestRecord(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		if !s.requireManifestPermission(w, r, []string{"auth.role.read", "auth.permission.read", "authz.read", "admin.system.read"}) {
			return
		}
		record, ok := s.store.Get(id)
		if !ok {
			writeError(w, http.StatusNotFound, "manifest not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": record})
	case http.MethodPut:
		if !s.requireManifestPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}) {
			return
		}
		m, baseURL, status, err := decodeManifestMutation(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if m.ID == "" {
			m.ID = id
		}
		if m.ID != id {
			writeError(w, http.StatusBadRequest, "manifest id cannot change")
			return
		}
		record, ok := s.store.Get(id)
		if !ok {
			if strings.TrimSpace(baseURL) == "" {
				writeError(w, http.StatusNotFound, "manifest not found")
				return
			}
			record = registry.AppRecord{ID: id, BaseURL: baseURL, Status: "registered"}
		}
		if strings.TrimSpace(baseURL) != "" {
			record.BaseURL = baseURL
		}
		if strings.TrimSpace(status) != "" {
			record.Status = status
		}
		record.Manifest = m
		if err := s.store.Upsert(record); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.syncManifestPermissions(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": record})
	case http.MethodDelete:
		if !s.requireManifestPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}) {
			return
		}
		if err := s.store.Delete(id); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleManifestRefresh(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireManifestPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}) {
		return
	}
	record, err := s.registry.Refresh(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.syncManifestPermissions(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": record})
}

func (s *Server) handleManifestMenu(w http.ResponseWriter, r *http.Request, id string, menuKeyPath string) {
	menuKey, err := url.PathUnescape(strings.Trim(menuKeyPath, "/"))
	if err != nil || strings.TrimSpace(menuKey) == "" {
		writeError(w, http.StatusBadRequest, "menu key required")
		return
	}
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", "DELETE")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireManifestPermission(w, r, []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}) {
		return
	}
	record, ok := s.store.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "manifest not found")
		return
	}
	nextMenus, removed := removeManifestMenu(record.Manifest.Menus, menuKey)
	if !removed {
		writeError(w, http.StatusNotFound, "menu not found")
		return
	}
	record.Manifest.Menus = nextMenus
	if err := s.store.Upsert(record); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.syncManifestPermissions(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": record, "deleted_menu": menuKey})
}

func decodeManifestMutation(r *http.Request) (manifest.Manifest, string, string, error) {
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return manifest.Manifest{}, "", "", errors.New("invalid JSON body")
	}
	var wrapped struct {
		Manifest manifest.Manifest `json:"manifest"`
		BaseURL  string            `json:"base_url"`
		Status   string            `json:"status"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Manifest.ID != "" {
		return wrapped.Manifest, strings.TrimSpace(wrapped.BaseURL), strings.TrimSpace(wrapped.Status), nil
	}
	var m manifest.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return manifest.Manifest{}, "", "", errors.New("invalid manifest JSON")
	}
	return m, "", "", nil
}

func removeManifestMenu(items []manifest.MenuItem, key string) ([]manifest.MenuItem, bool) {
	out := make([]manifest.MenuItem, 0, len(items))
	removed := false
	for _, item := range items {
		if item.Key == key {
			removed = true
			continue
		}
		children, childRemoved := removeManifestMenu(item.Children, key)
		if childRemoved {
			item.Children = children
			removed = true
		}
		out = append(out, item)
	}
	return out, removed
}

func (s *Server) requireManifestPermission(w http.ResponseWriter, r *http.Request, permissions []string) bool {
	if s.authzDB == nil || strings.TrimSpace(s.authz.SessionSecret) == "" {
		return true
	}
	identity, ok := s.authz.SignedIdentity(w, r, writeJSON)
	if !ok {
		return false
	}
	for _, permission := range permissions {
		allowed, _, err := platformauthz.HasPermission(r.Context(), s.authzDB, identity.Username, identity.UID, identity.Roles, permission)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return false
		}
		if allowed {
			return true
		}
	}
	writeError(w, http.StatusForbidden, "manifest management permission required")
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *Server) syncManifestPermissions(ctx context.Context) error {
	if s.authzDB == nil {
		return nil
	}
	records := s.store.List()
	items := make([]manifest.Manifest, 0, len(records))
	for _, record := range records {
		if strings.TrimSpace(record.Manifest.ID) == "" {
			continue
		}
		items = append(items, record.Manifest)
	}
	return platformauthz.SyncManifestPermissions(ctx, s.authzDB, items)
}
