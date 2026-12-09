package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopTaskListBuild(t *testing.T) {
	tests := []struct {
		name       string
		userAgent  string
		wantBuild  int
		wantClient bool
	}{
		{name: "legacy exact", userAgent: "JClawDesktop/355", wantBuild: 355, wantClient: true},
		{name: "native product casing", userAgent: "JclawDesktop/355", wantBuild: 355, wantClient: true},
		{name: "mixed product casing", userAgent: "jCLAWdESKTOP/355", wantBuild: 355, wantClient: true},
		{name: "native CFNetwork", userAgent: "JclawDesktop/355 CFNetwork/1568 Darwin/24.6.0", wantBuild: 355, wantClient: true},
		{name: "legacy product token", userAgent: "Mozilla/5.0 JClawDesktop/371 Electron/30.0", wantBuild: 371, wantClient: true},
		{name: "minimum build", userAgent: "JClawDesktop/372", wantBuild: 372, wantClient: true},
		{name: "newer build", userAgent: "JClawDesktop/400", wantBuild: 400, wantClient: true},
		{name: "unknown client", userAgent: "Mozilla/5.0", wantBuild: 0, wantClient: false},
		{name: "missing build", userAgent: "JClawDesktop/", wantBuild: 0, wantClient: false},
		{name: "invalid build", userAgent: "JClawDesktop/latest", wantBuild: 0, wantClient: false},
		{name: "lookalike product", userAgent: "NotJClawDesktop/355", wantBuild: 0, wantClient: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			build, desktopClient := desktopTaskListBuild(tt.userAgent)
			if build != tt.wantBuild || desktopClient != tt.wantClient {
				t.Fatalf("desktopTaskListBuild(%q) = (%d, %t), want (%d, %t)", tt.userAgent, build, desktopClient, tt.wantBuild, tt.wantClient)
			}
		})
	}
}

func TestLegacyDesktopTaskListGate(t *testing.T) {
	dir := t.TempDir()
	releaseFile := filepath.Join(dir, "desktop-release.json")
	if err := os.WriteFile(releaseFile, []byte(`{"assets":[{"platform":"macos","minimum_build":372}]}`), 0o600); err != nil {
		t.Fatalf("write desktop release manifest: %v", err)
	}
	svc, err := New(Config{
		PushDevicesFile:    filepath.Join(dir, "push-devices.json"),
		TasksFile:          filepath.Join(dir, "tasks.json"),
		SessionSecret:      "test-secret",
		DesktopReleaseFile: releaseFile,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"id":"task-1","title":"Follow up","assignee":"alice"}`))
	createReq.Header.Set("User-Agent", "JClawDesktop/355")
	addWorkerWebSession(t, createReq, "manager", "manager")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated {
		t.Fatalf("legacy desktop POST status=%d, want %d; body=%s", createRes.Code, http.StatusCreated, createRes.Body.String())
	}

	detailReq := httptest.NewRequest(http.MethodGet, "/api/tasks/task-1", nil)
	detailReq.Header.Set("User-Agent", "JClawDesktop/355")
	addWorkerWebSession(t, detailReq, "alice", "")
	detailRes := httptest.NewRecorder()
	handler.ServeHTTP(detailRes, detailReq)
	if detailRes.Code != http.StatusOK || !strings.Contains(detailRes.Body.String(), `"task-1"`) {
		t.Fatalf("legacy desktop detail status=%d, want %d; body=%s", detailRes.Code, http.StatusOK, detailRes.Body.String())
	}

	tests := []struct {
		name       string
		userAgent  string
		wantStatus int
		wantTask   bool
	}{
		{name: "legacy desktop", userAgent: "JClawDesktop/355", wantStatus: http.StatusUpgradeRequired},
		{name: "legacy native casing", userAgent: "JclawDesktop/355", wantStatus: http.StatusUpgradeRequired},
		{name: "legacy mixed casing", userAgent: "jCLAWdESKTOP/355", wantStatus: http.StatusUpgradeRequired},
		{name: "legacy native CFNetwork", userAgent: "JclawDesktop/355 CFNetwork/1568 Darwin/24.6.0", wantStatus: http.StatusUpgradeRequired},
		{name: "minimum desktop", userAgent: "JClawDesktop/372", wantStatus: http.StatusOK, wantTask: true},
		{name: "unknown user agent", userAgent: "CustomClient/1.0", wantStatus: http.StatusOK, wantTask: true},
		{name: "no user agent", wantStatus: http.StatusOK, wantTask: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
			if tt.userAgent != "" {
				req.Header.Set("User-Agent", tt.userAgent)
			}
			addWorkerWebSession(t, req, "alice", "")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)

			if res.Code != tt.wantStatus {
				t.Fatalf("status=%d, want %d; body=%s", res.Code, tt.wantStatus, res.Body.String())
			}
			if tt.wantTask && !strings.Contains(res.Body.String(), `"task-1"`) {
				t.Fatalf("normal task list did not contain task: %s", res.Body.String())
			}
			if res.Code == http.StatusUpgradeRequired {
				var body struct {
					Code         string `json:"code"`
					MinimumBuild int    `json:"minimum_build"`
				}
				if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode response: %v; body=%s", err, res.Body.String())
				}
				if body.Code != "desktop_update_required" || body.MinimumBuild != 372 {
					t.Fatalf("unexpected response: %+v", body)
				}
				if res.Body.Len() > 100 {
					t.Fatalf("upgrade response is not small: %d bytes; body=%s", res.Body.Len(), res.Body.String())
				}
			}
		})
	}
}

func TestDesktopMinimumBuildManifestAndUnavailableGate(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "desktop-release.json")
	if err := os.WriteFile(manifest, []byte(`{"assets":[{"platform":"macos","minimum_build":"373"},{"platform":"windows","minimum_build":22}]}`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if got, err := desktopMinimumBuildFromManifest(manifest, "macos"); err != nil || got != 373 {
		t.Fatalf("desktopMinimumBuildFromManifest() = (%d, %v), want (373, nil)", got, err)
	}
	legacyManifest := filepath.Join(dir, "legacy-desktop-release.json")
	if err := os.WriteFile(legacyManifest, []byte(`{"assets":[{"platform":"macos","build":"375"}]}`), 0o600); err != nil {
		t.Fatalf("write legacy manifest: %v", err)
	}
	if got, err := desktopMinimumBuildFromManifest(legacyManifest, "macos"); err != nil || got != 375 {
		t.Fatalf("legacy manifest fallback = (%d, %v), want (375, nil)", got, err)
	}

	svc, err := New(Config{
		TasksFile:          filepath.Join(dir, "tasks.json"),
		SessionSecret:      "test-secret",
		DesktopReleaseFile: filepath.Join(dir, "missing.json"),
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("User-Agent", "JClawDesktop/355")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), `"code":"desktop_update_policy_unavailable"`) {
		t.Fatalf("unavailable policy status=%d body=%s", res.Code, res.Body.String())
	}
}
