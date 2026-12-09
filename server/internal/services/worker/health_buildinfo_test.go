package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthzExposesBuildRevisionWithoutSession(t *testing.T) {
	svc := &Service{config: Config{SessionSecret: "test-secret"}}
	res := httptest.NewRecorder()

	svc.Routes().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if res.Code != http.StatusOK {
		t.Fatalf("/healthz 需要鉴权了？status=%d body=%s", res.Code, res.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["service"] != "jclaw-worker" {
		t.Fatalf("service = %v", payload["service"])
	}
	revision, _ := payload["revision"].(string)
	if revision == "" {
		t.Fatalf("/healthz 没带 revision：%v", payload)
	}
}
