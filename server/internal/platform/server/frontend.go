package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type FrontendConfig struct {
	RootDir  string
	BasePath string
}

type Frontend struct {
	root    string
	base    string
	pattern []string
}

func WithFrontend(config FrontendConfig) Option {
	return func(s *Server) {
		frontend := NewFrontend(config)
		if frontend != nil {
			s.frontend = frontend
		}
	}
}

func NewFrontend(config FrontendConfig) *Frontend {
	root := strings.TrimSpace(config.RootDir)
	if root == "" {
		return nil
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(config.BasePath), "/")
	patterns := []string{
		"/login", "/login.html",
		"/join",
		"/welcome", "/welcome.html",
		"/dock", "/dock.html", "/dock/",
		"/dock-floating.js",
		"/dock-bookmarklet", "/dock-bookmarklet.html",
		"/jclaw-call-extension.zip",
		"/vendor/",
		"/m", "/m/",
		"/workbench-next", "/workbench-next/",
		"/static/",
		"/favicon.ico", "/favicon.png",
	}
	return &Frontend{root: root, base: base, pattern: patterns}
}

func (f *Frontend) Patterns() []string {
	if f == nil {
		return nil
	}
	out := append([]string(nil), f.pattern...)
	sort.Strings(out)
	return out
}

func (f *Frontend) Register(mux *http.ServeMux) {
	if f == nil {
		return
	}
	mux.HandleFunc("/login", f.handleLogin)
	mux.HandleFunc("/login.html", f.handleLogin)
	mux.HandleFunc("/join", f.handleJoin)
	mux.HandleFunc("/welcome", f.handleWelcome)
	mux.HandleFunc("/welcome.html", f.handleWelcome)
	mux.HandleFunc("/dock", f.handleDock)
	mux.HandleFunc("/dock.html", f.handleDock)
	mux.HandleFunc("/dock/", f.handleDock)
	mux.HandleFunc("/dock-floating.js", f.handleDockFloating)
	mux.HandleFunc("/dock-bookmarklet", f.handleDockBookmarklet)
	mux.HandleFunc("/dock-bookmarklet.html", f.handleDockBookmarklet)
	mux.HandleFunc("/jclaw-call-extension.zip", f.handleExtensionZip)
	mux.HandleFunc("/vendor/", f.handleVendor)
	mux.HandleFunc("/m", f.handleMobile)
	mux.HandleFunc("/m/", f.handleMobile)
	mux.HandleFunc("/workbench-next", f.handleWorkbench)
	mux.HandleFunc("/workbench-next/", f.handleWorkbench)
	mux.HandleFunc("/static/", f.handleStatic)
	mux.HandleFunc("/favicon.ico", f.handleFavicon)
	mux.HandleFunc("/favicon.png", f.handleFavicon)
}

func (f *Frontend) handleLogin(w http.ResponseWriter, _ *http.Request) {
	body, err := f.readText("login.html")
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	body = injectHead(body, `<script>window.BASE=`+jsonString(f.base)+`;</script>`)
	serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
}

func (f *Frontend) handleJoin(w http.ResponseWriter, r *http.Request) {
	call := r.URL.Query().Get("call")
	channel := r.URL.Query().Get("channel")
	target := "/m/?call=" + url.QueryEscape(call) + "&channel=" + url.QueryEscape(channel)
	http.Redirect(w, r, target, http.StatusFound)
}

func (f *Frontend) handleWelcome(w http.ResponseWriter, _ *http.Request) {
	body, err := f.readText("welcome.html")
	if err != nil {
		body = fallbackWelcomeHTML
	} else {
		body = injectHead(body, `<script>window.BASE=`+jsonString(f.base)+`;</script>`)
	}
	serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
}

func (f *Frontend) handleDock(w http.ResponseWriter, _ *http.Request) {
	body, err := f.readText("dock.html")
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
}

func (f *Frontend) handleDockFloating(w http.ResponseWriter, _ *http.Request) {
	body, err := f.readBytes("dock-floating.js")
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_, _ = w.Write(body)
}

func (f *Frontend) handleDockBookmarklet(w http.ResponseWriter, r *http.Request) {
	proto := firstHeader(r.Header.Get("X-Forwarded-Proto"), "https")
	host := firstHeader(r.Header.Get("X-Forwarded-Host"), r.Host, "localhost")
	scriptURL := proto + "://" + host + "/dock-floating.js"
	bookmarklet := "javascript:(function(){if(window.__JCLAW_DOCK_LOADED__){alert('JClaw 浮标已加载');return;}var s=document.createElement('script');s.src='" + scriptURL + "?'+Date.now();document.head.appendChild(s);})();"
	body := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>JClaw 来电浮标安装</title><style>
body{font-family:-apple-system,BlinkMacSystemFont,'PingFang SC',sans-serif;max-width:760px;margin:40px auto;padding:0 20px;color:#0f172a;line-height:1.7}
.box{background:#f8fafc;border:1px solid #e2e8f0;border-radius:14px;padding:24px;margin:20px 0}.btn{display:inline-block;background:#dc2626;color:#fff;padding:12px 22px;border-radius:12px;font-weight:700;text-decoration:none}
code{background:#1e293b;color:#e2e8f0;padding:3px 8px;border-radius:6px}</style></head><body>
<h1>JClaw 来电浮标</h1><p>可以安装扩展，也可以拖书签到书签栏临时注入。</p>
<div class="box"><h2>浏览器扩展</h2><p><a class="btn" href="/jclaw-call-extension.zip" download>下载扩展 zip</a></p><p>解压后在 <code>chrome://extensions/</code> 打开开发者模式，加载 extension 文件夹。</p></div>
<div class="box"><h2>Bookmarklet</h2><p><a class="btn" href="` + html.EscapeString(bookmarklet) + `">JClaw 来电浮标</a></p><p>把按钮拖到书签栏，到 MM 页面点一下。</p></div>
</body></html>`
	serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
}

func (f *Frontend) handleExtensionZip(w http.ResponseWriter, _ *http.Request) {
	body, err := f.buildExtensionZip()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="jclaw-call-extension.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (f *Frontend) handleVendor(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/vendor/")
	f.serveFile(w, r, filepath.Join("vendor", rel), "public, max-age=86400, immutable")
}

func (f *Frontend) handleMobile(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/m" {
		http.Redirect(w, r, "/m/", http.StatusFound)
		return
	}
	if r.URL.Path == "/m/" || r.URL.Path == "/m/index.html" {
		body, err := f.readText(filepath.Join("m", "index.html"))
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		body = injectHead(body, `<script>window.__BASE=`+jsonString(f.base)+`;</script>`)
		serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/m/")
	cache := ""
	if rel == "sw.js" || rel == "app.js" {
		cache = "no-store, must-revalidate"
	}
	f.serveFile(w, r, filepath.Join("m", rel), cache)
}

func (f *Frontend) handleWorkbench(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/workbench-next" {
		http.Redirect(w, r, "/workbench-next/", http.StatusFound)
		return
	}
	if r.URL.Path == "/workbench-next/" || r.URL.Path == "/workbench-next/index.html" {
		body, err := f.readText(filepath.Join("workbench-next", "index.html"))
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		serveText(w, http.StatusOK, body, "text/html; charset=utf-8", "no-store, must-revalidate")
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/workbench-next/")
	cache := ""
	if rel == "bundle.web.js" {
		cache = "no-store, must-revalidate"
	}
	f.serveFile(w, r, filepath.Join("workbench-next", rel), cache)
}

func (f *Frontend) handleStatic(w http.ResponseWriter, r *http.Request) {
	f.serveFile(w, r, strings.TrimPrefix(r.URL.Path, "/static/"), "")
}

func (f *Frontend) handleFavicon(w http.ResponseWriter, r *http.Request) {
	f.serveFile(w, r, filepath.Join("m", "icons", "favicon.png"), "public, max-age=86400")
}

func (f *Frontend) serveFile(w http.ResponseWriter, r *http.Request, rel string, cacheControl string) {
	path, ok := f.safePath(rel)
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	http.ServeFile(w, r, path)
}

func (f *Frontend) readText(rel string) (string, error) {
	body, err := f.readBytes(rel)
	return string(body), err
}

func (f *Frontend) readBytes(rel string) ([]byte, error) {
	path, ok := f.safePath(rel)
	if !ok {
		return nil, fmt.Errorf("forbidden")
	}
	return os.ReadFile(path)
}

func (f *Frontend) safePath(rel string) (string, bool) {
	rel = strings.TrimPrefix(filepath.Clean("/"+rel), string(filepath.Separator))
	root, err := filepath.Abs(f.root)
	if err != nil {
		return "", false
	}
	path := filepath.Join(root, rel)
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	if abs != root && !strings.HasPrefix(abs, root+string(filepath.Separator)) {
		return "", false
	}
	return abs, true
}

func (f *Frontend) buildExtensionZip() ([]byte, error) {
	extensionRoot, ok := f.safePath("extension")
	if !ok {
		return nil, fmt.Errorf("extension path forbidden")
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := filepath.WalkDir(extensionRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".DS_Store") {
			return nil
		}
		rel, err := filepath.Rel(filepath.Dir(extensionRoot), path)
		if err != nil {
			return err
		}
		writer, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		if filepath.Base(path) == "dock-floating.js" {
			src, err := f.readBytes("dock-floating.js")
			if err != nil {
				return err
			}
			_, err = writer.Write(src)
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(writer, file)
		return err
	})
	if err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func injectHead(body string, injected string) string {
	if strings.Contains(body, "<head>") {
		return strings.Replace(body, "<head>", "<head>\n"+injected, 1)
	}
	return injected + "\n" + body
}

func serveText(w http.ResponseWriter, status int, body string, contentType string, cacheControl string) {
	w.Header().Set("Content-Type", contentType)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func jsonString(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`
}

func firstHeader(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

const fallbackWelcomeHTML = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>欢迎</title><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="font:16px -apple-system,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0"><div>欢迎加入 JClaw，正在跳转...</div><script>setTimeout(()=>location.replace('/m/'),1200);</script></body></html>`
