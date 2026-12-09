package server

import (
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type SPAFrontendConfig struct {
	RootDir  string
	BasePath string
}

type SPAFrontend struct {
	root string
	base string
}

func WithSPAFrontend(config SPAFrontendConfig) Option {
	return func(s *Server) {
		frontend := NewSPAFrontend(config)
		if frontend != nil {
			s.spaFrontend = frontend
		}
	}
}

func NewSPAFrontend(config SPAFrontendConfig) *SPAFrontend {
	root := strings.TrimSpace(config.RootDir)
	if root == "" {
		return nil
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil
	}
	base := "/" + strings.Trim(strings.TrimSpace(config.BasePath), "/")
	if base == "/" {
		base = "/vue-next"
	}
	return &SPAFrontend{root: root, base: base}
}

func (f *SPAFrontend) Patterns() []string {
	if f == nil {
		return nil
	}
	out := []string{f.base, f.base + "/"}
	sort.Strings(out)
	return out
}

func (f *SPAFrontend) Register(mux *http.ServeMux) {
	if f == nil {
		return
	}
	mux.HandleFunc(f.base, f.handle)
	mux.HandleFunc(f.base+"/", f.handle)
}

func (f *SPAFrontend) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == f.base {
		http.Redirect(w, r, f.base+"/", http.StatusFound)
		return
	}
	if !strings.HasPrefix(r.URL.Path, f.base+"/") {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, f.base+"/")
	if rel == "" {
		f.serveIndex(w)
		return
	}
	if path, ok := f.safePath(rel); ok {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			f.serveFile(w, r, path, rel)
			return
		}
	}
	f.serveIndex(w)
}

func (f *SPAFrontend) serveIndex(w http.ResponseWriter) {
	body, err := os.ReadFile(filepath.Join(f.root, "index.html"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	serveText(w, http.StatusOK, string(body), "text/html; charset=utf-8", "no-store, must-revalidate")
}

func (f *SPAFrontend) serveFile(w http.ResponseWriter, r *http.Request, path string, rel string) {
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	cache := "public, max-age=31536000, immutable"
	if strings.HasSuffix(rel, ".html") || strings.HasSuffix(rel, ".json") {
		cache = "no-store, must-revalidate"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cache)
	http.ServeFile(w, r, path)
}

func (f *SPAFrontend) safePath(rel string) (string, bool) {
	root, err := filepath.Abs(f.root)
	if err != nil {
		return "", false
	}
	clean := strings.TrimPrefix(filepath.Clean("/"+rel), string(filepath.Separator))
	path := filepath.Join(root, clean)
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	if abs != root && !strings.HasPrefix(abs, root+string(filepath.Separator)) {
		return "", false
	}
	return abs, true
}

func (f *SPAFrontend) String() string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("%s -> %s", f.base, f.root)
}
