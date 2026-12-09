package buildinfo

import "testing"

func TestAnnotateAddsBuildIdentity(t *testing.T) {
	payload := Annotate(map[string]any{"ok": true, "service": "jclaw-worker"})
	if payload["ok"] != true || payload["service"] != "jclaw-worker" {
		t.Fatalf("原有字段被改动了：%v", payload)
	}
	revision, ok := payload["revision"].(string)
	if !ok || revision == "" {
		t.Fatalf("revision 缺失或为空：%v", payload["revision"])
	}

	if Revision() == "" {
		t.Fatal("Revision() 不该返回空串")
	}
}

func TestAnnotateHandlesNilAndDoesNotOverride(t *testing.T) {
	if payload := Annotate(nil); payload["revision"] == nil {
		t.Fatalf("nil 入参应返回带 revision 的新 map：%v", payload)
	}

	payload := Annotate(map[string]any{"revision": "caller-wins"})
	if payload["revision"] != "caller-wins" {
		t.Fatalf("覆盖了调用方给的 revision：%v", payload["revision"])
	}
}

func TestAnnotateOmitsEmptyBuiltAt(t *testing.T) {
	if BuiltAt() != "" {
		t.Skip("本次构建带了 built_at，跳过缺省分支")
	}
	if _, exists := Annotate(map[string]any{})["built_at"]; exists {
		t.Fatal("built_at 为空时不该出现该键")
	}
}
