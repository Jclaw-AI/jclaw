package llmconfig

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func writeSettings(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings-test.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveControlPlaneHit(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cols := []string{
		"capability_key", "display_name", "enabled", "status", "timeout_ms", "retry_count", "route_meta",
		"p_key", "p_name", "protocol", "base_url", "p_status", "p_enabled", "api_key", "p_meta",
		"m_key", "m_name", "m_enabled", "ctx", "m_meta",
		"fp_key", "fp_name", "fp_protocol", "fp_base", "fp_status", "fp_enabled", "fp_key2", "fp_meta",
		"fm_key", "fm_name", "fm_enabled", "fm_ctx", "fm_meta",
	}
	mock.ExpectQuery("FROM llm_routes").WillReturnRows(sqlmock.NewRows(cols).AddRow(
		"chat", "聊天", true, "active", 120000, 0, "{}",
		"prov", "Provider", "openai_compatible", "https://llm.example/v1", "active", true, "sk-fake-cp", "{}",
		"gpt-test", "GPT Test", true, 0, "{}",
		"", "", "openai_compatible", "", "draft", false, "", "{}",
		"", "", false, 0, "{}",
	))

	res := Resolve(context.Background(), Request{DB: db, Capability: "chat", Aliases: []string{"main"}})
	if !res.OK || res.Source != SourceControlPlane || res.Route == nil {
		t.Fatalf("res=%+v", res)
	}
	if res.Section.Base != "https://llm.example/v1" || res.Section.Model != "gpt-test" {
		t.Fatalf("section=%+v", res.Section)
	}
}

func TestResolveFallsBackToSettingsFile(t *testing.T) {
	path := writeSettings(t, `{"llm":{"vision":{"base":"https://v.example","key":"sk-fake-file","model":"vl-test","enabled":true}}}`)
	res := Resolve(context.Background(), Request{SettingsFile: path, Capability: "vision"})
	if !res.OK || res.Source != SourceSettingsFile || res.Section.Model != "vl-test" {
		t.Fatalf("res=%+v", res)
	}
}

func TestResolveFallsBackToEnvEndpoint(t *testing.T) {
	res := Resolve(context.Background(), Request{
		Capability: "embedding",
		Env:        &Section{Base: "https://env.example", Key: "sk-fake-env", Model: "embed-test"},
	})
	if !res.OK || res.Source != SourceEnv || res.Section.Base != "https://env.example" {
		t.Fatalf("res=%+v", res)
	}

	none := Resolve(context.Background(), Request{Capability: "rerank"})
	if none.OK || none.Source != SourceNone {
		t.Fatalf("none=%+v", none)
	}
}

func TestSettingsSectionInheritance(t *testing.T) {
	path := writeSettings(t, `{"llm":{
		"main":{"base":"https://m.example","key":"k","model":"m1","enabled":true},
		"chat":{"base":"https://c.example","key":"k","model":"c1"}
	}}`)
	section, ok := SettingsSection(path, "chat", "main")
	if !ok || section.Model != "m1" {
		t.Fatalf("未勾独立配置应继承 main, got %+v ok=%v", section, ok)
	}
	path2 := writeSettings(t, `{"llm":{
		"main":{"base":"https://m.example","model":"m1"},
		"chat":{"base":"https://c.example","model":"c1","enabled":true}
	}}`)
	section2, ok2 := SettingsSection(path2, "chat", "main")
	if !ok2 || section2.Model != "c1" {
		t.Fatalf("勾了独立配置应用 chat 自身, got %+v", section2)
	}

	path3 := writeSettings(t, `{"llm":{"asr":{"provider":"local"}}}`)
	raw, ok3 := SettingsSectionRaw(path3, "asr")
	if !ok3 || raw.Provider != "local" {
		t.Fatalf("raw=%+v ok=%v", raw, ok3)
	}
}
