package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/legacyproxy"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sessionstate"
)

type Server struct {
	store       registry.AppStore
	registry    *registry.Registry
	core        manifest.Manifest
	legacy      *legacyproxy.Proxy
	frontend    *Frontend
	spaFrontend *SPAFrontend
	authzDB     *sql.DB
	authz       platformauthz.Checker
	sessionTTL  time.Duration
	readiness   func() []string

	sessionCacheOnce sync.Once
	sessionStates    *sessionStateCache

	appRegisterPorts PortAllowlist
}

type Option func(*Server)

func WithLegacyProxy(proxy *legacyproxy.Proxy) Option {
	return func(s *Server) {
		s.legacy = proxy
	}
}

func WithAuthz(db *sql.DB, sessionSecret string, sessionTTL ...time.Duration) Option {
	return func(s *Server) {
		s.authzDB = db
		s.authz = platformauthz.Checker{DB: db, SessionSecret: sessionSecret}
		if len(sessionTTL) > 0 && sessionTTL[0] > 0 {
			s.sessionTTL = sessionTTL[0]
		}
	}
}

func WithReadiness(check func() []string) Option {
	return func(s *Server) {
		s.readiness = check
	}
}

func New(store registry.AppStore, reg *registry.Registry, opts ...Option) *Server {
	s := &Server{
		store:            store,
		registry:         reg,
		sessionTTL:       12 * time.Hour,
		appRegisterPorts: MustParsePortAllowlist(DefaultAppRegisterPorts),
		core: manifest.Manifest{
			ID:          "jclaw-core",
			Name:        "JClaw Core",
			Type:        manifest.TypeCoreApp,
			Version:     "0.1.0",
			Description: "JClaw platform kernel: app registry, menu registry and gateway.",
			Health:      "/healthz",
			Entry:       "/",
			API: manifest.APIContract{
				OpenAPI: "/openapi.json",
			},
			Events: manifest.EventContract{
				Publishes: []string{"app.registered", "app.health_changed"},
			},
		},
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleHome)
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc(registry.ManifestPath, s.handleCoreManifest)
	mux.HandleFunc("/api/apps", s.handleApps)
	mux.HandleFunc("/api/apps/", s.handleAppByID)
	mux.HandleFunc("/api/manifests", s.handleManifests)
	mux.HandleFunc("/api/manifests/", s.handleManifestByID)
	mux.HandleFunc("/api/cutover/routes", s.handleCutoverRoutes)
	mux.HandleFunc("/api/cutover/health", s.handleCutoverHealth)
	mux.HandleFunc("/api/menu", s.handleMenu)
	mux.HandleFunc("/apps/", s.handleAppProxy)
	if s.frontend != nil {
		s.frontend.Register(mux)
	}
	if s.spaFrontend != nil {
		s.spaFrontend.Register(mux)
	}
	s.registerLegacyProxyRoutes(mux)
	return s.withSessionRenewal(withRequestLog(mux))
}

func (s *Server) withSessionRenewal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(s.authz.SessionSecret) != "" && s.sessionTTL > 0 {
			if session, ok := requestauth.SignedSessionFromRequest(requestauth.SanitizedRequest(r, s.authz.SessionSecret), s.authz.SessionSecret); ok {
				started := time.Now()
				if blocked := s.rejectInactiveSession(w, r, session); blocked {
					return
				}
				renewed, _ := requestauth.RenewSessionIfNeeded(w, r, s.authz.SessionSecret, s.sessionTTL)
				if renewed.Identity.SessionID != "" && renewed.ExpiresAtUnixMillis > 0 {
					s.touchSessionAsync(renewed.Identity.Username, renewed.Identity.ClientPlatform, renewed.Identity.DeviceID, renewed.Identity.SessionID, time.UnixMilli(renewed.ExpiresAtUnixMillis))
				}
				addServerTiming(w, "core_session", time.Since(started))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) rejectInactiveSession(w http.ResponseWriter, r *http.Request, session requestauth.Session) bool {
	if !shouldValidateActiveSession(r) {
		return false
	}
	identity := session.Identity
	if !sessionstate.ShouldEnforce(identity.Username, identity.ClientPlatform, identity.SessionID) {
		return false
	}
	cache := s.sessionCache()
	key := sessionCacheKey(identity.Username, identity.ClientPlatform, identity.DeviceID, identity.SessionID)
	now := time.Now()
	if cache.validRecently(key, now) {
		return false
	}
	result, err := sessionstate.Validate(r.Context(), s.authzDB, identity.Username, identity.ClientPlatform, identity.DeviceID, identity.SessionID, now)
	if err != nil {
		return false
	}
	if result.Active {
		cache.rememberValid(key, now)
		return false
	}
	cache.forget(key)
	clearSessionCookie(w)
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"authenticated": false,
		"need_relogin":  true,
		"error":         activeSessionMessage(result.Reason),
		"reason":        result.Reason,
	})
	return true
}

func shouldValidateActiveSession(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	path := r.URL.Path
	switch path {
	case "/api/login", "/api/desktop/login", "/api/auth/google", "/api/auth/google/callback", "/api/auth/google/native", "/api/auth/google/desktop/start", "/api/auth/google/desktop/exchange", "/api/auth/config", "/api/logout", "/logout", "/healthz", "/readyz":
		return false
	}
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/apps/")
}

func activeSessionMessage(reason string) string {
	switch strings.TrimSpace(reason) {
	case "session_replaced":
		return "账号已在另一台同平台设备登录，请重新登录"
	case "session_revoked":
		return "当前登录已退出，请重新登录"
	case "session_expired":
		return "登录已过期，请重新登录"
	default:
		return "登录状态已失效，请重新登录"
	}
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     requestauth.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if s.legacy != nil {
		if _, ok := s.legacy.Match(r.Method, r.URL.Path); ok {
			s.legacy.ServeHTTP(w, s.sanitizedProxyRequest(r))
			return
		}
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	tpl := template.Must(template.New("home").Parse(homeHTML))
	_ = tpl.Execute(w, map[string]any{
		"GeneratedAt": time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":         true,
		"service":    "jclaw-core",
		"checked_at": time.Now().UTC().Format(time.RFC3339),
	}))
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	failures := []string{}
	if s.readiness != nil {
		failures = s.readiness()
	}
	status := http.StatusOK
	if len(failures) > 0 {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":         len(failures) == 0,
		"service":    "jclaw-core",
		"checked_at": time.Now().UTC().Format(time.RFC3339),
		"failures":   failures,
	})
}

func (s *Server) handleCoreManifest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.core)
}

var (
	appsReadPermissions  = []string{"auth.role.read", "auth.permission.read", "authz.read", "admin.system.read"}
	appsWritePermissions = []string{"auth.role.write", "auth.permission.assign", "authz.write", "admin.system.write"}
)

func (s *Server) handleApps(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !s.requireManifestPermission(w, r, appsReadPermissions) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"apps": s.store.List()})
	case http.MethodPost:
		if !s.requireManifestPermission(w, r, appsWritePermissions) {
			return
		}
		var req struct {
			BaseURL string `json:"base_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		if err := validateAPIRegisterBaseURL(req.BaseURL, s.appRegisterPorts); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		record, err := s.registry.RegisterNew(ctx, req.BaseURL)
		if errors.Is(err, registry.ErrAppExists) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, record)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) registerLegacyProxyRoutes(mux *http.ServeMux) {
	if s.legacy == nil {
		return
	}
	reserved := map[string]struct{}{
		"/":                   {},
		"/healthz":            {},
		registry.ManifestPath: {},
		"/api/apps":           {},
		"/api/apps/":          {},
		"/api/manifests":      {},
		"/api/manifests/":     {},
		"/api/cutover/routes": {},
		"/api/cutover/health": {},
		"/api/menu":           {},
		"/apps/":              {},
	}
	if s.frontend != nil {
		for _, pattern := range s.frontend.Patterns() {
			reserved[pattern] = struct{}{}
		}
	}
	if s.spaFrontend != nil {
		for _, pattern := range s.spaFrontend.Patterns() {
			reserved[pattern] = struct{}{}
		}
	}
	for _, pattern := range s.legacy.Patterns() {
		if _, ok := reserved[pattern]; ok {
			continue
		}
		mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.legacy.ServeHTTP(w, s.sanitizedProxyRequest(r))
		}))
	}
}

func (s *Server) handleCutoverRoutes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if !s.requireManifestPermission(w, r, appsReadPermissions) {
		return
	}
	if s.legacy == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "routes": []any{}, "route_statuses": []any{}, "legacy_hits_total": 0})
		return
	}
	routeStatuses := s.legacy.RouteStatuses()
	totalHits := int64(0)
	for _, status := range routeStatuses {
		totalHits += status.HitCount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":           true,
		"routes":            s.legacy.Routes(),
		"route_statuses":    routeStatuses,
		"legacy_hits_total": totalHits,
	})
}

func (s *Server) handleCutoverHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireManifestPermission(w, r, appsReadPermissions) {
		return
	}
	if s.legacy == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "targets": []any{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	targets := s.legacy.CheckTargets(ctx, &http.Client{Timeout: 4 * time.Second})
	allOK := true
	for _, target := range targets {
		if !target.OK {
			allOK = false
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"ok":      allOK,
		"targets": targets,
	})
}

func (s *Server) handleAppByID(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/apps/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]

	required := appsReadPermissions
	if (len(parts) == 1 && r.Method == http.MethodDelete) || (len(parts) > 1 && parts[1] == "refresh") {
		required = appsWritePermissions
	}
	if !s.requireManifestPermission(w, r, required) {
		return
	}
	if len(parts) == 1 {
		if r.Method == http.MethodDelete {
			if err := s.store.Delete(id); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		record, ok := s.store.Get(id)
		if !ok {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		writeJSON(w, http.StatusOK, record)
		return
	}

	switch parts[1] {
	case "refresh":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		record, err := s.registry.Refresh(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, record)
	case "health":
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		record, err := s.registry.CheckHealth(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, record)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleMenu(w http.ResponseWriter, r *http.Request) {
	type AppMenu struct {
		AppID   string              `json:"app_id"`
		AppName string              `json:"app_name"`
		Icon    string              `json:"icon,omitempty"`
		Status  string              `json:"status"`
		Entry   string              `json:"entry"`
		Menus   []manifest.MenuItem `json:"menus"`
	}

	surface := requestedUISurface(r)
	permissions, filtered := s.menuPermissions(r)

	if surface == menuSurfaceWebAdmin && !permissionAllowed(permissions, permissionAdminConsoleEnter) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": permissionAdminConsoleEnter + " required"})
		return
	}
	menus := []AppMenu{}
	uiSections := map[string][]UIMenuItem{}
	uiRoutes := map[string]*UIRoute{}
	for _, app := range s.store.List() {
		if app.Status != "online" {
			continue
		}
		appMenus := filterMenusByPermission(app.Manifest.Menus, permissions, filtered)
		if len(appMenus) == 0 {
			continue
		}
		menus = append(menus, AppMenu{
			AppID:   app.ID,
			AppName: app.Manifest.Name,
			Icon:    app.Manifest.Icon,
			Status:  app.Status,
			Entry:   "/apps/" + app.ID + app.Manifest.EntryPath(),
			Menus:   rewriteMenusForGateway(app.ID, appMenus),
		})
		collectUIProjection(app.ID, app.Manifest.Name, appMenus, surface, uiSections, uiRoutes)
	}
	sectionPayload := make([]UISectionProjection, 0, len(uiSections))
	for key, items := range uiSections {
		sortUIMenuItems(items)
		sectionPayload = append(sectionPayload, UISectionProjection{
			Key:   key,
			Label: uiSectionLabel(key),
			Order: uiSectionOrder(key),
			Items: items,
		})
	}
	sort.Slice(sectionPayload, func(i, j int) bool {
		if sectionPayload[i].Order == sectionPayload[j].Order {
			return sectionPayload[i].Key < sectionPayload[j].Key
		}
		return sectionPayload[i].Order < sectionPayload[j].Order
	})
	groupPayload := buildUIGroups(sectionPayload)
	writeJSON(w, http.StatusOK, map[string]any{
		"menus":          menus,
		"ui_sections":    sectionPayload,
		"ui_groups":      groupPayload,
		"ui_routes":      sortedUIRoutes(uiRoutes),
		"ui_surface":     surface,
		"authz_filtered": filtered,
		"source":         "manifest",
	})
}

const (
	menuSurfaceWebAdmin         = "web-admin"
	permissionAdminConsoleEnter = "admin.console.enter"
)

func (s *Server) menuPermissions(r *http.Request) (map[string]struct{}, bool) {
	if s.authzDB == nil || strings.TrimSpace(s.authz.SessionSecret) == "" {

		log.Printf("[menu] authz unavailable (db=%v secret=%v): only menu items without a permission are returned", s.authzDB != nil, strings.TrimSpace(s.authz.SessionSecret) != "")
		return map[string]struct{}{}, true
	}
	sessionRequest := requestauth.SanitizedRequest(r, s.authz.SessionSecret)
	identity, ok := requestauth.FromRequest(sessionRequest, s.authz.SessionSecret)
	if !ok {
		return map[string]struct{}{}, true
	}
	summary, found, err := platformauthz.SummaryForPrincipal(r.Context(), s.authzDB, identity.Username, identity.UID)
	if err != nil || !found {
		return map[string]struct{}{}, true
	}
	permissions := map[string]struct{}{}
	for _, permission := range summary.Permissions {
		permissions[permission] = struct{}{}
	}
	return permissions, true
}

func filterMenusByPermission(items []manifest.MenuItem, permissions map[string]struct{}, filtered bool) []manifest.MenuItem {
	if !filtered {
		return append([]manifest.MenuItem(nil), items...)
	}
	out := make([]manifest.MenuItem, 0, len(items))
	for _, item := range items {
		children := filterMenusByPermission(item.Children, permissions, filtered)
		allowed := item.Permission == "" || permissionAllowed(permissions, item.Permission)
		if !allowed && len(children) == 0 {
			continue
		}
		cp := item
		cp.Children = children
		out = append(out, cp)
	}
	return out
}

func permissionAllowed(permissions map[string]struct{}, permission string) bool {
	permission = strings.TrimSpace(permission)
	if permission == "" {
		return true
	}
	_, ok := permissions[permission]
	return ok
}

func (s *Server) handleAppProxy(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/apps/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	rest := "/"
	if len(parts) == 2 {
		rest = "/" + parts[1]
	}

	record, ok := s.store.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	if record.Status != "online" {
		writeError(w, http.StatusBadGateway, "app is not online")
		return
	}
	target, err := url.Parse(record.BaseURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "bad app base url")
		return
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.URL.Path = singleJoiningSlash(target.Path, rest)
		req.Host = target.Host
		req.Header.Set("X-JClaw-App-ID", id)
		req.Header.Set("X-JClaw-Gateway", "jclaw-core")
	}
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		writeError(rw, http.StatusBadGateway, err.Error())
	}
	proxy.ServeHTTP(w, s.sanitizedProxyRequest(r))
}

func (s *Server) sanitizedProxyRequest(r *http.Request) *http.Request {
	return requestauth.SanitizedRequest(r, s.authz.SessionSecret)
}

func rewriteMenusForGateway(appID string, items []manifest.MenuItem) []manifest.MenuItem {
	out := make([]manifest.MenuItem, 0, len(items))
	for _, item := range items {
		cp := item
		cp.Path = "/apps/" + appID + ensureLeadingSlash(item.Path)
		cp.Children = rewriteMenusForGateway(appID, item.Children)
		out = append(out, cp)
	}
	return out
}

type UIMenuItem struct {
	Key          string       `json:"key"`
	Label        string       `json:"label"`
	Icon         string       `json:"icon,omitempty"`
	Permission   string       `json:"permission,omitempty"`
	Order        int          `json:"order,omitempty"`
	AppID        string       `json:"app_id"`
	AppName      string       `json:"app_name"`
	UISection    string       `json:"ui_section"`
	UIGroup      string       `json:"ui_group,omitempty"`
	UIGroupLabel string       `json:"ui_group_label,omitempty"`
	UIGroupIcon  string       `json:"ui_group_icon,omitempty"`
	UIGroupMode  string       `json:"ui_group_mode,omitempty"`
	UIGroupOrder int          `json:"ui_group_order,omitempty"`
	UIPath       string       `json:"ui_path,omitempty"`
	UIPaths      []string     `json:"ui_paths,omitempty"`
	APIPath      string       `json:"api_path"`
	GatewayPath  string       `json:"gateway_path"`
	Children     []UIMenuItem `json:"children,omitempty"`
}

type UIRoute struct {
	Path        string   `json:"path"`
	Section     string   `json:"section"`
	Group       string   `json:"group,omitempty"`
	GroupLabel  string   `json:"group_label,omitempty"`
	GroupIcon   string   `json:"group_icon,omitempty"`
	GroupMode   string   `json:"group_mode,omitempty"`
	Label       string   `json:"label"`
	Icon        string   `json:"icon,omitempty"`
	Order       int      `json:"order,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	MenuKeys    []string `json:"menu_keys,omitempty"`
	AppIDs      []string `json:"app_ids,omitempty"`
}

type UISectionProjection struct {
	Key   string       `json:"key"`
	Label string       `json:"label"`
	Order int          `json:"order"`
	Items []UIMenuItem `json:"items"`
}

type UIGroup struct {
	Key     string       `json:"key"`
	Label   string       `json:"label"`
	Icon    string       `json:"icon,omitempty"`
	Mode    string       `json:"mode,omitempty"`
	Section string       `json:"section"`
	Order   int          `json:"order,omitempty"`
	Entry   string       `json:"entry,omitempty"`
	Items   []UIMenuItem `json:"items"`
}

func collectUIProjection(appID string, appName string, items []manifest.MenuItem, surface string, sections map[string][]UIMenuItem, routes map[string]*UIRoute) {
	for _, item := range buildUIMenuItems(appID, appName, items, "", "", "", "", "", 0, surface) {
		section := firstNonEmpty(item.UISection, "misc")
		sections[section] = append(sections[section], item)
		collectUIRoutes(routes, item)
	}
}

func buildUIMenuItems(
	appID string,
	appName string,
	items []manifest.MenuItem,
	inheritedSection string,
	inheritedGroup string,
	inheritedGroupLabel string,
	inheritedGroupIcon string,
	inheritedGroupMode string,
	inheritedGroupOrder int,
	surface string,
) []UIMenuItem {
	out := make([]UIMenuItem, 0, len(items))
	for _, item := range items {
		section := firstNonEmpty(item.UISection, inheritedSection, "misc")
		paths := menuUIPaths(item, surface)
		group := firstNonEmpty(item.UIGroup, deriveUIGroup(item, section, paths), inheritedGroup)
		groupLabel := firstNonEmpty(item.UIGroupLabel, deriveUIGroupLabel(group), inheritedGroupLabel)
		groupIcon := firstNonEmpty(item.UIGroupIcon, deriveUIGroupIcon(group), inheritedGroupIcon)
		groupMode := firstNonEmpty(item.UIGroupMode, deriveUIGroupMode(group), inheritedGroupMode)
		groupOrder := item.UIGroupOrder
		if groupOrder == 0 {
			groupOrder = inheritedGroupOrder
		}
		children := buildUIMenuItems(appID, appName, item.Children, section, group, groupLabel, groupIcon, groupMode, groupOrder, surface)
		primaryPath := ""
		if len(paths) > 0 {
			primaryPath = paths[0]
		}
		if primaryPath == "" && len(children) == 0 {
			continue
		}
		out = append(out, UIMenuItem{
			Key:          item.Key,
			Label:        item.Label,
			Icon:         item.Icon,
			Permission:   item.Permission,
			Order:        item.Order,
			AppID:        appID,
			AppName:      appName,
			UISection:    section,
			UIGroup:      group,
			UIGroupLabel: groupLabel,
			UIGroupIcon:  groupIcon,
			UIGroupMode:  groupMode,
			UIGroupOrder: groupOrder,
			UIPath:       primaryPath,
			UIPaths:      paths,
			APIPath:      item.Path,
			GatewayPath:  "/apps/" + appID + ensureLeadingSlash(item.Path),
			Children:     children,
		})
	}
	return out
}

func menuUIPaths(item manifest.MenuItem, surface string) []string {
	if !menuVisibleOnSurface(item, surface) {
		return nil
	}
	seen := map[string]struct{}{}
	out := []string{}
	for _, raw := range append([]string{item.UIPath}, item.UIPaths...) {
		value := normalizeUIPath(raw)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func collectUIRoutes(routes map[string]*UIRoute, item UIMenuItem) {
	for _, path := range item.UIPaths {
		key := item.UISection + "|" + path
		route := routes[key]
		if route == nil {
			route = &UIRoute{
				Path:       path,
				Section:    item.UISection,
				Group:      item.UIGroup,
				GroupLabel: item.UIGroupLabel,
				GroupIcon:  item.UIGroupIcon,
				GroupMode:  item.UIGroupMode,
				Label:      item.Label,
				Icon:       item.Icon,
				Order:      item.Order,
			}
			routes[key] = route
		}
		if route.Label == "" {
			route.Label = item.Label
		}
		route.Permissions = appendUniqueStrings(route.Permissions, item.Permission)
		route.MenuKeys = appendUniqueStrings(route.MenuKeys, item.Key)
		route.AppIDs = appendUniqueStrings(route.AppIDs, item.AppID)
	}
	for _, child := range item.Children {
		collectUIRoutes(routes, child)
	}
}

func sortedUIRoutes(routes map[string]*UIRoute) []UIRoute {
	out := make([]UIRoute, 0, len(routes))
	for _, route := range routes {
		if route == nil {
			continue
		}
		sort.Strings(route.Permissions)
		sort.Strings(route.MenuKeys)
		sort.Strings(route.AppIDs)
		out = append(out, *route)
	}
	sort.Slice(out, func(i, j int) bool {
		leftOrder := uiSectionOrder(out[i].Section)
		rightOrder := uiSectionOrder(out[j].Section)
		if leftOrder == rightOrder {
			if out[i].Group == out[j].Group {
				if out[i].Order == out[j].Order {
					if out[i].Path == out[j].Path {
						return out[i].Label < out[j].Label
					}
					return out[i].Path < out[j].Path
				}
				return out[i].Order < out[j].Order
			}
			leftGroupOrder := uiGroupOrder(out[i].Group, out[i].Order)
			rightGroupOrder := uiGroupOrder(out[j].Group, out[j].Order)
			if leftGroupOrder == rightGroupOrder {
				return out[i].Group < out[j].Group
			}
			return leftGroupOrder < rightGroupOrder
		}
		return leftOrder < rightOrder
	})
	return out
}

func buildUIGroups(sections []UISectionProjection) []UIGroup {
	byKey := map[string]*UIGroup{}
	for _, section := range sections {
		for _, item := range flattenUIMenuItems(section.Items) {
			if strings.TrimSpace(item.UIPath) == "" || strings.TrimSpace(item.UIGroup) == "" {
				continue
			}
			key := section.Key + "|" + item.UIGroup
			group := byKey[key]
			if group == nil {
				group = &UIGroup{
					Key:     item.UIGroup,
					Label:   firstNonEmpty(item.UIGroupLabel, item.UIGroup, section.Label),
					Icon:    firstNonEmpty(item.UIGroupIcon, item.Icon),
					Mode:    firstNonEmpty(item.UIGroupMode, defaultUIGroupMode(item.UIGroup)),
					Section: section.Key,
					Order:   uiGroupOrder(item.UIGroup, item.UIGroupOrder),
					Entry:   item.UIPath,
				}
				byKey[key] = group
			}
			if group.Entry == "" {
				group.Entry = item.UIPath
			}
			if group.Icon == "" {
				group.Icon = item.Icon
			}
			if !uiGroupHasItem(group.Items, item) {
				group.Items = append(group.Items, item)
			}
		}
	}
	out := make([]UIGroup, 0, len(byKey))
	for _, group := range byKey {
		sortUIMenuItems(group.Items)
		out = append(out, *group)
	}
	sort.Slice(out, func(i, j int) bool {
		leftSectionOrder := uiSectionOrder(out[i].Section)
		rightSectionOrder := uiSectionOrder(out[j].Section)
		if leftSectionOrder == rightSectionOrder {
			if out[i].Order == out[j].Order {
				return out[i].Label < out[j].Label
			}
			return out[i].Order < out[j].Order
		}
		return leftSectionOrder < rightSectionOrder
	})
	return out
}

func flattenUIMenuItems(items []UIMenuItem) []UIMenuItem {
	out := make([]UIMenuItem, 0, len(items))
	var walk func([]UIMenuItem)
	walk = func(current []UIMenuItem) {
		for _, item := range current {
			out = append(out, item)
			if len(item.Children) > 0 {
				walk(item.Children)
			}
		}
	}
	walk(items)
	return out
}

func uiGroupHasItem(items []UIMenuItem, target UIMenuItem) bool {
	for _, item := range items {
		if item.Key == target.Key && item.UIPath == target.UIPath {
			return true
		}
	}
	return false
}

func requestedUISurface(r *http.Request) string {
	value := strings.TrimSpace(r.URL.Query().Get("surface"))
	if value == "" {
		return "web-admin"
	}
	return value
}

func menuVisibleOnSurface(item manifest.MenuItem, surface string) bool {
	if len(item.UISurfaces) == 0 {
		return true
	}
	for _, current := range item.UISurfaces {
		if strings.EqualFold(strings.TrimSpace(current), surface) {
			return true
		}
	}
	return false
}

func normalizeUIPath(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, "/vue") {
		return value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return value
	}
	switch {

	case strings.HasPrefix(parsed.Path, "/vue/admin"):
		parsed.Path = "/management/admin"
	case strings.HasPrefix(parsed.Path, "/vue/chat"):
		parsed.Path = "/management/chat"
	case strings.HasPrefix(parsed.Path, "/vue/library"):
		parsed.Path = "/management/library"
	case strings.HasPrefix(parsed.Path, "/vue/workbench"):
		parsed.Path = "/management/workbench"
	default:
		parsed.Path = strings.TrimPrefix(parsed.Path, "/vue")
		if !strings.HasPrefix(parsed.Path, "/") {
			parsed.Path = "/" + parsed.Path
		}
	}
	if parsed.RawQuery != "" {
		return parsed.Path + "?" + parsed.RawQuery
	}
	return parsed.Path
}

func defaultUIGroupMode(key string) string {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "overview", "tasks", "resource":
		return "link"
	case "people":
		return "tabs"
	case "system":
		return "tree"
	default:
		return "tree"
	}
}

func uiGroupOrder(key string, fallback int) int {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "overview":
		return 10
	case "tasks":
		return 20
	case "people":
		return 30
	case "resource":
		return 40
	case "system":
		return 50
	default:
		if fallback > 0 {
			return fallback
		}
		return 100
	}
}

func deriveUIGroup(item manifest.MenuItem, section string, paths []string) string {
	if section != "admin" {
		return ""
	}
	for _, current := range paths {
		if value := groupFromUIPath(current); value != "" {
			return value
		}
	}
	key := strings.TrimSpace(strings.ToLower(item.Key))
	switch {
	case strings.HasPrefix(key, "worker."):
		return "tasks"
	case strings.HasPrefix(key, "people."), strings.HasPrefix(key, "activity."):
		return "people"
	case strings.HasPrefix(key, "resource.records"):
		return "resource"
	case strings.HasPrefix(key, "auth."), strings.HasPrefix(key, "admin."), strings.HasPrefix(key, "chat."), strings.HasPrefix(key, "ai."), strings.HasPrefix(key, "lab."):
		return "system"
	default:
		return "system"
	}
}

func groupFromUIPath(path string) string {
	value := strings.TrimSpace(path)
	switch {
	case value == "/management/admin?tab=overview":
		return "overview"
	case value == "/management/admin?tab=tasks":
		return "tasks"
	case strings.Contains(value, "tab=members"),
		strings.Contains(value, "tab=daily-report"),
		strings.Contains(value, "tab=employees"),
		strings.Contains(value, "tab=performance"),
		strings.Contains(value, "tab=team-hours"),
		strings.Contains(value, "tab=activity"),
		strings.Contains(value, "/management/admin/org"):
		return "people"
	case strings.Contains(value, "tab=vault"):
		return "resource"
	case strings.HasPrefix(value, "/management/admin"):
		return "system"
	default:
		return ""
	}
}

func deriveUIGroupLabel(key string) string {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "overview":
		return "总览"
	case "tasks":
		return "任务"
	case "people":
		return "人员"
	case "resource":
		return "资源"
	case "system":
		return "系统"
	default:
		return key
	}
}

func deriveUIGroupIcon(key string) string {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "overview":
		return "layout-dashboard"
	case "tasks":
		return "clipboard-list"
	case "people":
		return "users"
	case "resource":
		return "folder-open"
	case "system":
		return "settings"
	default:
		return "settings"
	}
}

func deriveUIGroupMode(key string) string {
	return defaultUIGroupMode(key)
}

func sortUIMenuItems(items []UIMenuItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Order == items[j].Order {
			if items[i].Label == items[j].Label {
				return items[i].Key < items[j].Key
			}
			return items[i].Label < items[j].Label
		}
		return items[i].Order < items[j].Order
	})
	for i := range items {
		if len(items[i].Children) > 0 {
			sortUIMenuItems(items[i].Children)
		}
	}
}

func appendUniqueStrings(values []string, extra string) []string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return values
	}
	for _, current := range values {
		if current == extra {
			return values
		}
	}
	return append(values, extra)
}

func uiSectionOrder(key string) int {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "workbench":
		return 10
	case "chat":
		return 20
	case "library":
		return 30
	case "admin":
		return 40
	default:
		return 100
	}
}

func uiSectionLabel(key string) string {
	switch strings.TrimSpace(strings.ToLower(key)) {
	case "workbench":
		return "工作台"
	case "chat":
		return "消息"
	case "library":
		return "资料库"
	case "admin":
		return "管理中心"
	default:
		return key
	}
}

func ensureLeadingSlash(value string) string {
	if strings.HasPrefix(value, "/") {
		return value
	}
	return "/" + value
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	default:
		return a + b
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": message,
	})
}

func withRequestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		next.ServeHTTP(w, r)
		fmt.Printf("%s %s %s %s\n", time.Now().Format(time.RFC3339), r.Method, r.URL.Path, time.Since(startedAt).String())
	})
}

const homeHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>JClaw Core</title>
  <style>
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; background: #f7f8fa; color: #171717; }
    header { height: 56px; display: flex; align-items: center; padding: 0 20px; border-bottom: 1px solid #e5e7eb; background: #fff; }
    main { max-width: 980px; margin: 0 auto; padding: 24px; }
    .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; }
    a.card { display: block; padding: 16px; border: 1px solid #e5e7eb; border-radius: 8px; background: #fff; color: inherit; text-decoration: none; }
    a.card:hover { border-color: #111827; }
    .muted { color: #737373; font-size: 13px; }
    code { background: #eceff3; padding: 2px 6px; border-radius: 5px; }
  </style>
</head>
<body>
  <header><strong>JClaw Core</strong></header>
  <main>
    <div class="muted">Generated at {{ .GeneratedAt }}</div>
    <h2>应用菜单</h2>
    <div id="menu" class="grid"></div>
  </main>
  <script>
    async function loadMenu() {
      const res = await fetch('/api/menu');
      const data = await res.json();
      const root = document.getElementById('menu');
      const cards = [];
      for (const group of data.menus || []) {
        for (const item of group.menus || []) {
          cards.push('<a class="card" href="' + item.path + '"><strong>' + item.label + '</strong><div class="muted">' + group.app_name + ' · <code>' + item.key + '</code></div></a>');
        }
      }
      root.innerHTML = cards.join('') || '<div class="muted">暂无在线应用菜单</div>';
    }
    loadMenu();
  </script>
</body>
</html>`
