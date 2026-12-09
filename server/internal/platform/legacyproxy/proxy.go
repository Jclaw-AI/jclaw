package legacyproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Routes []Route `json:"routes"`
}

type Route struct {
	ID            string   `json:"id"`
	PathPrefix    string   `json:"path_prefix"`
	TargetBaseURL string   `json:"target_base_url"`
	TargetPrefix  string   `json:"target_prefix,omitempty"`
	StripPrefix   bool     `json:"strip_prefix,omitempty"`
	Methods       []string `json:"methods,omitempty"`
	PreserveHost  bool     `json:"preserve_host,omitempty"`
}

type Proxy struct {
	mu          sync.RWMutex
	routes      []compiledRoute
	transport   http.RoundTripper
	retryWindow time.Duration
	retryStats  *retryStats
}

type TargetHealth struct {
	BaseURL   string `json:"base_url"`
	HealthURL string `json:"health_url"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
}

type compiledRoute struct {
	route     Route
	target    *url.URL
	proxy     *httputil.ReverseProxy
	hits      int64
	lastHitAt time.Time
}

type RouteStatus struct {
	Route
	HitCount  int64  `json:"hit_count"`
	LastHitAt string `json:"last_hit_at,omitempty"`
}

func Load(path string) (*Proxy, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(body, &cfg); err != nil {
		var routes []Route
		if arrayErr := json.Unmarshal(body, &routes); arrayErr != nil {
			return nil, err
		}
		cfg.Routes = routes
	}
	return New(cfg.Routes)
}

func New(routes []Route) (*Proxy, error) {
	compiled := make([]compiledRoute, 0, len(routes))
	for i, route := range routes {
		normalized, err := normalizeRoute(route)
		if err != nil {
			return nil, fmt.Errorf("legacy route %d: %w", i, err)
		}
		target, err := url.Parse(normalized.TargetBaseURL)
		if err != nil {
			return nil, fmt.Errorf("legacy route %q target_base_url: %w", normalized.ID, err)
		}
		if target.Scheme != "http" && target.Scheme != "https" {
			return nil, fmt.Errorf("legacy route %q unsupported scheme %q", normalized.ID, target.Scheme)
		}
		if target.Host == "" {
			return nil, fmt.Errorf("legacy route %q target host is required", normalized.ID)
		}
		compiled = append(compiled, compiledRoute{
			route:  normalized,
			target: target,
		})
	}
	sort.SliceStable(compiled, func(i, j int) bool {
		return len(compiled[i].route.PathPrefix) > len(compiled[j].route.PathPrefix)
	})
	p := &Proxy{
		routes:      compiled,
		transport:   newUpstreamTransport(),
		retryWindow: RetryWindowFromEnv(),
		retryStats:  &retryStats{},
	}
	for i := range p.routes {
		p.routes[i].proxy = p.buildProxy(&p.routes[i])
	}
	return p, nil
}

func (p *Proxy) Patterns() []string {
	if p == nil {
		return nil
	}
	seen := map[string]struct{}{}
	patterns := make([]string, 0, len(p.routes))
	for _, route := range p.routes {
		pattern := route.route.PathPrefix
		if pattern == "/" {
			continue
		}
		if _, ok := seen[pattern]; ok {
			continue
		}
		seen[pattern] = struct{}{}
		patterns = append(patterns, pattern)
	}
	return patterns
}

func (p *Proxy) Routes() []Route {
	if p == nil {
		return nil
	}
	out := make([]Route, 0, len(p.routes))
	for _, route := range p.routes {
		out = append(out, route.route)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func (p *Proxy) CheckTargets(ctx context.Context, client *http.Client) []TargetHealth {
	if p == nil {
		return nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	seen := map[string]*url.URL{}
	for _, route := range p.routes {
		seen[route.route.TargetBaseURL] = route.target
	}
	targets := make([]string, 0, len(seen))
	for baseURL := range seen {
		targets = append(targets, baseURL)
	}
	sort.Strings(targets)

	out := make([]TargetHealth, 0, len(targets))
	for _, baseURL := range targets {
		healthURL := *seen[baseURL]
		healthURL.Path = singleJoiningSlash(healthURL.Path, "/healthz")
		healthURL.RawQuery = ""
		healthURL.Fragment = ""
		result := TargetHealth{
			BaseURL:   baseURL,
			HealthURL: healthURL.String(),
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, result.HealthURL, nil)
		if err != nil {
			result.Error = err.Error()
			out = append(out, result)
			continue
		}
		res, err := client.Do(req)
		if err != nil {
			result.Error = err.Error()
			out = append(out, result)
			continue
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		result.Status = res.StatusCode
		result.OK = res.StatusCode >= 200 && res.StatusCode < 300
		out = append(out, result)
	}
	return out
}

func (p *Proxy) RouteStatuses() []RouteStatus {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]RouteStatus, 0, len(p.routes))
	for _, route := range p.routes {
		status := RouteStatus{
			Route:    route.route,
			HitCount: route.hits,
		}
		if !route.lastHitAt.IsZero() {
			status.LastHitAt = route.lastHitAt.UTC().Format(time.RFC3339)
		}
		out = append(out, status)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func (p *Proxy) Match(method string, path string) (Route, bool) {
	if p == nil {
		return Route{}, false
	}
	if route := p.findRoute(method, path); route != nil {
		return route.route, true
	}
	return Route{}, false
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p == nil {
		http.NotFound(w, r)
		return
	}
	if route := p.findRoute(r.Method, r.URL.Path); route != nil {
		p.recordHit(route)
		route.proxy.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (p *Proxy) findRoute(method string, path string) *compiledRoute {
	if p == nil {
		return nil
	}
	for i := range p.routes {
		route := &p.routes[i]
		if route.matches(method, path) {
			return route
		}
	}
	return nil
}

func (p *Proxy) recordHit(route *compiledRoute) {
	if p == nil || route == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	route.hits++
	route.lastHitAt = time.Now().UTC()
}

func (r compiledRoute) matches(method string, path string) bool {
	if len(r.route.Methods) > 0 {
		ok := false
		for _, allowed := range r.route.Methods {
			if strings.EqualFold(allowed, method) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	prefix := r.route.PathPrefix
	if prefix == "/" {
		return path == "/"
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix
}

func (p *Proxy) buildProxy(route *compiledRoute) *httputil.ReverseProxy {
	proxy := httputil.NewSingleHostReverseProxy(route.target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalHost := req.Host
		originalPath := req.URL.Path
		originalDirector(req)
		req.URL.Scheme = route.target.Scheme
		req.URL.Host = route.target.Host
		req.URL.Path = rewritePath(route.target.Path, route.route, originalPath)
		if route.route.PreserveHost {
			req.Host = originalHost
		} else {
			req.Host = route.target.Host
		}
		req.Header.Set("X-JClaw-Cutover-Route", route.route.ID)
		req.Header.Set("X-JClaw-Legacy-Proxy", "jclaw-core")
		if originalHost != "" {
			req.Header.Set("X-Forwarded-Host", originalHost)
		}
	}
	proxy.Transport = &retryTransport{
		base:    p.transport,
		window:  p.retryWindow,
		routeID: route.route.ID,
		sleep:   sleepContext,
		now:     time.Now,
		logf:    log.Printf,
		stats:   p.retryStats,
	}
	routeID := route.route.ID
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {

		if r.Context().Err() == nil {
			log.Printf("legacy proxy: route=%s %s %s -> 502: %v", routeID, r.Method, r.URL.Path, err)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
	}
	return proxy
}

func normalizeRoute(route Route) (Route, error) {
	route.ID = strings.TrimSpace(route.ID)
	route.PathPrefix = ensureLeadingSlash(strings.TrimSpace(route.PathPrefix))
	route.TargetBaseURL = strings.TrimRight(strings.TrimSpace(route.TargetBaseURL), "/")
	route.TargetPrefix = ensureLeadingSlash(strings.TrimSpace(route.TargetPrefix))
	if route.PathPrefix == "" {
		return route, errors.New("path_prefix is required")
	}
	if route.PathPrefix == "/" && route.ID == "" {
		return route, errors.New("id is required for root route")
	}
	if route.ID == "" {
		route.ID = strings.Trim(route.PathPrefix, "/")
		if route.ID == "" {
			route.ID = "root"
		}
	}
	if route.TargetBaseURL == "" {
		return route, errors.New("target_base_url is required")
	}
	methods := make([]string, 0, len(route.Methods))
	for _, method := range route.Methods {
		method = strings.ToUpper(strings.TrimSpace(method))
		if method != "" {
			methods = append(methods, method)
		}
	}
	route.Methods = methods
	return route, nil
}

func rewritePath(targetBasePath string, route Route, originalPath string) string {
	rest := originalPath
	if route.StripPrefix {
		rest = strings.TrimPrefix(originalPath, strings.TrimRight(route.PathPrefix, "/"))
		if rest == "" {
			rest = "/"
		}
	}
	out := singleJoiningSlash(targetBasePath, route.TargetPrefix)
	out = singleJoiningSlash(out, rest)
	return out
}

func ensureLeadingSlash(value string) string {
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "/") {
		return value
	}
	return "/" + value
}

func singleJoiningSlash(a, b string) string {
	if a == "" {
		if b == "" {
			return "/"
		}
		return ensureLeadingSlash(b)
	}
	if b == "" {
		return ensureLeadingSlash(a)
	}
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
