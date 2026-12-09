package people

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

func newAgentSelfServiceTestHandler(t *testing.T) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	avatarDir := filepath.Join(dir, "avatars")
	svc, err := New(Config{EmployeesFile: filepath.Join(dir, "employees.json"), AvatarDir: avatarDir, SessionSecret: "test-secret"})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","active":true}`))
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seed.Code, seed.Body.String())
	}
	return handler, avatarDir
}

func agentSelfServiceCall(t *testing.T, handler http.Handler, path, body, user string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if user != "" {
		addPeopleSession(t, req, user, "member")
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	out := map[string]any{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res.Code, out
}

func TestAgentSetDisplayNameChangesOnlySelfAndReportsPrevious(t *testing.T) {
	handler, _ := newAgentSelfServiceTestHandler(t)
	code, body := agentSelfServiceCall(t, handler, agentDisplayNamePath, `{"display_name":"  Alice   Zhang ","username":"bob"}`, "alice")
	if code != http.StatusOK || body["display_name"] != "Alice Zhang" || body["previous_display_name"] != "Alice" || body["username"] != "alice" {
		t.Fatalf("status=%d body=%v", code, body)
	}
	if _, leaked := body["employee"]; leaked {
		t.Fatalf("agent response must not echo the whole employee record: %v", body)
	}
	get := httptest.NewRecorder()
	handler.ServeHTTP(get, newPeopleAdminRequest(t, http.MethodGet, "/api/employees/alice", ""))
	if !strings.Contains(get.Body.String(), `"display_name":"Alice Zhang"`) {
		t.Fatalf("roster not updated: %s", get.Body.String())
	}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"display_name":"A"}`, http.StatusBadRequest},
		{`{"display_name":"   "}`, http.StatusBadRequest},
		{`{"display_name":"` + strings.Repeat("长", 81) + `"}`, http.StatusBadRequest},
		{`not-json`, http.StatusBadRequest},
	} {
		if code, body := agentSelfServiceCall(t, handler, agentDisplayNamePath, tc.body, "alice"); code != tc.want || body["ok"] != false {
			t.Fatalf("body %s: status=%d want %d body=%v", tc.body, code, tc.want, body)
		}
	}
	if code, _ := agentSelfServiceCall(t, handler, agentDisplayNamePath, `{"display_name":"Ghost Name"}`, "ghost"); code != http.StatusNotFound {
		t.Fatalf("unknown employee status=%d, want 404", code)
	}
	if code, _ := agentSelfServiceCall(t, handler, agentDisplayNamePath, `{"display_name":"No Session"}`, ""); code != http.StatusUnauthorized {
		t.Fatalf("no session status=%d, want 401", code)
	}
}

func TestLegacyDisplayNameKeepsOldErrorContract(t *testing.T) {
	handler, _ := newAgentSelfServiceTestHandler(t)
	req := httptest.NewRequest(http.MethodPut, "/api/me/display-name", strings.NewReader(`{"display_name":"A"}`))
	addPeopleSession(t, req, "alice", "member")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"error":"display_name must be 2-80 chars"`) {
		t.Fatalf("legacy status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestAgentSetDefaultAvatarWritesPresetPNG(t *testing.T) {
	handler, avatarDir := newAgentSelfServiceTestHandler(t)

	if err := os.MkdirAll(avatarDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avatarDir, "alice.jpg"), []byte("old-photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := agentSelfServiceCall(t, handler, agentDefaultAvatar, `{"avatar":"森绿","username":"bob"}`, "alice")
	if code != http.StatusOK || body["avatar"] != "forest" || body["label"] != "森绿" || !strings.HasPrefix(stringFromAny(body["url"]), "/api/me/avatar?user=alice&v=") {
		t.Fatalf("status=%d body=%v", code, body)
	}
	raw, err := os.ReadFile(filepath.Join(avatarDir, "alice.png"))
	if err != nil {
		t.Fatalf("avatar not written: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != defaultAvatarSize || img.Bounds().Dy() != defaultAvatarSize {
		t.Fatalf("avatar is not a %dpx PNG: err=%v", defaultAvatarSize, err)
	}
	if _, err := os.Stat(filepath.Join(avatarDir, "alice.jpg")); !os.IsNotExist(err) {
		t.Fatalf("old jpg should be replaced, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(avatarDir, "bob.png")); !os.IsNotExist(err) {
		t.Fatalf("username in body must be ignored")
	}
	if code, body := agentSelfServiceCall(t, handler, agentDefaultAvatar, `{"avatar":"selfie"}`, "alice"); code != http.StatusBadRequest || !strings.Contains(stringFromAny(body["error"]), "海蓝、森绿") {
		t.Fatalf("unknown preset status=%d body=%v", code, body)
	}
	if code, _ := agentSelfServiceCall(t, handler, agentDefaultAvatar, `{"avatar":"ocean"}`, "ghost"); code != http.StatusNotFound {
		t.Fatalf("unknown employee status=%d, want 404", code)
	}
}

func TestDefaultAvatarPresetsRenderDistinctly(t *testing.T) {
	seen := map[string]string{}
	for _, preset := range defaultAvatarPresets {
		first, err := renderDefaultAvatar(preset)
		if err != nil {
			t.Fatal(err)
		}
		second, _ := renderDefaultAvatar(preset)
		if !bytes.Equal(first, second) {
			t.Fatalf("%s render is not deterministic", preset.ID)
		}
		if other, dup := seen[string(first)]; dup {
			t.Fatalf("%s renders the same image as %s", preset.ID, other)
		}
		seen[string(first)] = preset.ID
	}
}

func TestDefaultAvatarEnumMatchesPresets(t *testing.T) {
	field, _ := reflect.TypeOf(setMyDefaultAvatarInput{}).FieldByName("Avatar")
	labels := make([]string, 0, len(defaultAvatarPresets))
	for _, preset := range defaultAvatarPresets {
		labels = append(labels, preset.Label)
		for _, key := range []string{preset.ID, preset.Label, strings.ToUpper(preset.ID)} {
			if got, ok := defaultAvatarPresetByID(key); !ok || got.ID != preset.ID {
				t.Fatalf("preset lookup %q = %+v ok=%v", key, got, ok)
			}
		}
	}
	if got, want := field.Tag.Get("jclaw"), "enum="+strings.Join(labels, "|"); got != want {
		t.Fatalf("enum tag=%q want %q", got, want)
	}
	if got, want := field.Tag.Get("jsonschema"), "默认头像。填中文款式名："+strings.Join(labels, "、"); got != want {
		t.Fatalf("description=%q want %q", got, want)
	}

	for _, input := range []any{setMyDefaultAvatarInput{}, setMyDisplayNameInput{}} {
		typ := reflect.TypeOf(input)
		for i := 0; i < typ.NumField(); i++ {
			label, _, found := strings.Cut(typ.Field(i).Tag.Get("jsonschema"), "。")
			if !found || label == "" || len([]rune(label)) > 16 {
				t.Fatalf("%s.%s has no short form label before 「。」: %q", typ.Name(), typ.Field(i).Name, label)
			}
		}
	}
}

func TestPeopleAgentContractNewOperations(t *testing.T) {
	operations := map[string]appcontract.Operation{}
	for _, operation := range AgentContractOperations() {
		operations[operation.ID] = operation
	}
	for _, id := range []string{"set_my_display_name", "set_my_default_avatar"} {
		op, ok := operations[id]
		if !ok {
			t.Fatalf("%s not registered", id)
		}
		if op.ReadOnly || op.VoiceEnabled || !op.ChatEnabled || op.Method != http.MethodPost || !strings.HasPrefix(op.Path, "/api/agent-actions/people/") {
			t.Fatalf("%s shape: %+v", id, op)
		}
		if op.Action == nil || op.Action.ConfirmationPolicy != "always" || strings.TrimSpace(op.Impact) == "" || op.Capability.SkillID != "my-profile" {
			t.Fatalf("%s must confirm and declare impact: %+v", id, op)
		}
		if len(op.Capability.Aliases) == 0 || len(op.Capability.Examples) == 0 || len(op.Capability.AntiExamples) == 0 {
			t.Fatalf("%s needs aliases/examples/anti-examples", id)
		}
	}
	for _, id := range []string{"get_employee_daily_report", "list_employee_profile_periods", "get_employee_profile_report"} {
		if _, ok := operations[id]; ok {
			t.Fatalf("%s must not be registered", id)
		}
	}
	spec, err := peopleAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"fresh"`, `"force"`, `"live_only"`} {
		if bytes.Contains(spec, []byte(forbidden)) {
			t.Fatalf("contract must not expose %s", forbidden)
		}
	}
}
