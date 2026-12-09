package resource

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFileSystemDocStorePreservesLongMultibyteText(t *testing.T) {
	store := NewFileSystemDocStore(filepath.Join(t.TempDir(), "system-docs.json"))
	original := SystemDocRecord{
		Title:       strings.Repeat("系统说明标题", 20),
		Category:    "系统更新",
		Summary:     strings.Repeat("这是需要完整保存的中文摘要。", 30),
		ContentMD:   strings.Repeat("## 正文\n这段中文和日本語内容必须完整保留。\n", 500) + "正文结束",
		Version:     "WEB: V110  MACOS: 1.0.72  IOS/ANDROID: 1.2.63  BUILD: 20260721",
		ReleaseDate: "2026-07-21",
		Status:      "published",
		Tags: []string{
			"JClaw助手、聊天记录、晨报、任务催办、计划时刻表",
			strings.Repeat("多语言标签", 10),
		},
		CreatedBy: "alice",
		UpdatedBy: "alice",
	}
	if len(original.Title) <= 160 || len(original.Summary) <= 500 || len(original.ContentMD) <= 20000 || len(original.Version) <= 40 || len(original.Tags[0]) <= 30 {
		t.Fatal("test data must exceed every former byte truncation boundary")
	}

	created, err := store.Create(context.Background(), original)
	if err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}
	assertSystemDocTextPreserved(t, created, original)

	updatedText := SystemDocRecord{
		Title:     strings.Repeat("更新后的标题", 20),
		Summary:   strings.Repeat("更新后的摘要仍然不能被截断。", 30),
		ContentMD: strings.Repeat("## 更新正文\n中文、日本語和 English 都要保留。\n", 500) + "更新结束",
		Version:   "WEB: V111  MACOS: 1.0.73  IOS/ANDROID: 1.2.64  BUILD: 20260722",
		Tags: []string{
			"更新说明、移动端、macOS、iOS、Android、Web",
			strings.Repeat("更新标签", 12),
		},
	}
	updated, found, err := store.Update(context.Background(), created.ID, map[string]any{
		"title":      updatedText.Title,
		"summary":    updatedText.Summary,
		"content_md": updatedText.ContentMD,
		"version":    updatedText.Version,
		"tags":       updatedText.Tags,
	}, "bob")
	if err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}
	if !found {
		t.Fatal("Update() did not find the created document")
	}
	assertSystemDocTextPreserved(t, updated, updatedText)

	persisted, found, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("Get() returned error: %v", err)
	}
	if !found {
		t.Fatal("Get() did not find the updated document")
	}
	assertSystemDocTextPreserved(t, persisted, updatedText)
}

func assertSystemDocTextPreserved(t *testing.T, got, want SystemDocRecord) {
	t.Helper()
	fields := []struct {
		name string
		got  string
		want string
	}{
		{name: "title", got: got.Title, want: want.Title},
		{name: "summary", got: got.Summary, want: want.Summary},
		{name: "content_md", got: got.ContentMD, want: want.ContentMD},
		{name: "version", got: got.Version, want: want.Version},
	}
	for _, field := range fields {
		if field.got != field.want {
			t.Errorf("%s was changed: got %d bytes, want %d bytes", field.name, len(field.got), len(field.want))
		}
		if !utf8.ValidString(field.got) {
			t.Errorf("%s is not valid UTF-8", field.name)
		}
	}
	if !reflect.DeepEqual(got.Tags, want.Tags) {
		t.Errorf("tags were changed: got %#v, want %#v", got.Tags, want.Tags)
	}
	for _, tag := range got.Tags {
		if !utf8.ValidString(tag) {
			t.Errorf("tag is not valid UTF-8: %q", tag)
		}
	}
}
