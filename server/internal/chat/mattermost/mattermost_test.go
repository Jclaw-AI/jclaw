package mattermost

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
)

func TestDMPeers(t *testing.T) {
	if p := dmPeers("aaa__bbb", "aaa"); len(p) != 1 || p[0] != "bbb" {
		t.Fatalf("got %v", p)
	}
	if p := dmPeers("aaa__aaa", "aaa"); len(p) != 1 || p[0] != "aaa" {
		t.Fatalf("self DM: %v", p)
	}
}

func TestToPostMarksSystem(t *testing.T) {
	p := toPost(&mmPost{ID: "1", Type: "system_join_channel"})
	if p.Type != "system_join_channel" || p.Files == nil {
		t.Fatalf("unexpected: %+v", p)
	}
	if p := toPost(&mmPost{ID: "2", Type: "custom_plugin"}); p.Type != "system" {
		t.Fatalf("non-system type leaked: %+v", p)
	}
	if p := toPost(&mmPost{ID: "3"}); p.Type != "" {
		t.Fatalf("normal post: %+v", p)
	}
}

func TestTranslatePosted(t *testing.T) {
	inner, _ := json.Marshal(mmPost{ID: "p1", ChannelID: "c1", UserID: "u1", Message: "こんにちは"})
	quoted, _ := json.Marshal(string(inner))
	ev := wsEvent{Event: "posted", Data: map[string]json.RawMessage{"post": quoted}}
	e, ok := translate(ev)
	if !ok || e.Type != chat.EventPostCreated || e.ChannelID != "c1" || e.Post.Message != "こんにちは" {
		t.Fatalf("got %+v %v", e, ok)
	}
	if _, ok := translate(wsEvent{Event: "typing"}); ok {
		t.Fatal("typing should be ignored")
	}
}

func TestMapErr(t *testing.T) {
	err := mapErr(&apiError{StatusCode: 403, ID: "x"})
	if !errors.Is(err, chat.ErrForbidden) {
		t.Fatalf("got %v", err)
	}
	err = mapErr(&apiError{StatusCode: 404, ID: "x"})
	if !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
