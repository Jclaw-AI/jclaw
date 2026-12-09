package admin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSQLAdminStoreLLMConfigReadsFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	body := `{"llm":{
		"main":{"base":"https://llm.example.com/v1","model":"gpt-5-mini","key":"sk-main","enabled":true},
		"asr":{"base":"https://dashscope.aliyuncs.com","model":"paraformer-v2","key":"sk-asr","enabled":true},
		"realtime":{"base":"wss://dashscope.aliyuncs.com/api-ws/v1/realtime","model":"qwen3-omni-flash-realtime","voice":"Cherry","key":"sk-rt","enabled":true}
	}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}

	store := NewSQLAdminStore(nil, path)
	got, err := store.GetLLMConfig(context.Background())
	if err != nil {
		t.Fatalf("GetLLMConfig: %v", err)
	}
	llm := mapFrom(got["llm"])
	for _, sec := range []string{"main", "asr", "realtime"} {
		if _, ok := llm[sec]; !ok {
			t.Fatalf("expected section %q from file, got sections=%v", sec, sortedKeys(llm))
		}
	}

	if v, _ := mapFrom(llm["realtime"])["voice"].(string); v != "Cherry" {
		t.Fatalf("realtime.voice = %q, want Cherry", v)
	}

	if k, _ := mapFrom(llm["asr"])["key"].(string); k == "sk-asr" {
		t.Fatalf("asr.key leaked in clear text: %q", k)
	}
}

func TestFileAdminStoreWriteLLMConfigPersists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"llm":{"main":{"base":"old"}}}`), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	files := NewFileAdminStore(path, "")
	patch := map[string]any{"asr": map[string]any{"base": "https://dashscope.aliyuncs.com", "model": "paraformer-v2", "enabled": true}}
	if err := files.writeLLMConfig(patch); err != nil {
		t.Fatalf("writeLLMConfig: %v", err)
	}

	reread := NewFileAdminStore(path, "")
	got, err := reread.GetLLMConfig(context.Background())
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	llm := mapFrom(got["llm"])
	if _, ok := llm["main"]; !ok {
		t.Fatalf("main section dropped after merge, got=%v", sortedKeys(llm))
	}
	if base, _ := mapFrom(llm["asr"])["base"].(string); base != "https://dashscope.aliyuncs.com" {
		t.Fatalf("asr.base not persisted, got=%q", base)
	}
}
