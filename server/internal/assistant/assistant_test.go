package assistant

import (
	"context"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
)

func TestMentioned(t *testing.T) {
	for msg, want := range map[string]bool{
		"@jclaw-ai 要約して":  true,
		"ねえ @ai これは？":     true,
		"@AI help":        true,
		"mail@ai.example": false,
		"@aide is a user": false,
		"@jclaw-aide":     false,
		"no mention here": false,
		"(@jclaw-ai) 教えて": true,
	} {
		if got := Mentioned(msg); got != want {
			t.Errorf("Mentioned(%q) = %v, want %v", msg, got, want)
		}
	}
	if got := stripMention("@jclaw-ai  今日の予定は？"); got != "今日の予定は？" {
		t.Errorf("stripMention = %q", got)
	}
}

func TestShouldReply(t *testing.T) {
	dm := chat.Channel{Type: chat.TypeDirect, Peers: []string{"bot"}}
	other := chat.Channel{Type: chat.TypeDirect, Peers: []string{"hanako"}}
	room := chat.Channel{Type: chat.TypePublic}
	cases := []struct {
		c    chat.Channel
		msg  string
		want bool
	}{
		{dm, "hello", true},
		{other, "@ai hello", false},
		{room, "hello", false},
		{room, "@ai hello", true},
		{chat.Channel{Type: chat.TypePrivate}, "@jclaw-ai hi", true},
	}
	for _, c := range cases {
		if got := ShouldReply(c.c, "bot", c.msg); got != c.want {
			t.Errorf("ShouldReply(%v, %q) = %v", c.c, c.msg, got)
		}
	}
	if ShouldReply(dm, "", "x") {
		t.Error("reply without identity")
	}
}

func TestTranscript(t *testing.T) {
	a := New(&Assistant{Names: func(context.Context, []string) map[string]string {
		return map[string]string{"u1": "山田"}
	}})
	msgs := a.transcript(context.Background(), "bot", []chat.Post{
		{UserID: "u1", Type: "system_join_channel", Message: "joined"},
		{UserID: "bot", Message: "an earlier answer"},
		{UserID: "u1", Message: "@ai 質問です"},
		{UserID: "bot", Message: "…"},
		{UserID: "u2", Message: "me too"},
	})
	if len(msgs) != 3 || msgs[0].Role != "assistant" || msgs[1].Content != "山田: 質問です" || msgs[2].Content != "user: me too" {
		t.Fatalf("transcript = %+v", msgs)
	}
	if got := a.transcript(context.Background(), "bot", []chat.Post{{UserID: "bot", Message: "x"}}); len(got) != 0 {
		t.Fatalf("assistant-only transcript = %+v", got)
	}
}

func TestEnvSettings(t *testing.T) {
	s := EnvSettings(config.AIEnv{OpenAIBaseURL: "https://o", AnthropicBaseURL: "https://a", AnthropicAPIKey: "k", Model: "m"})
	if s.Protocol != "anthropic" || s.BaseURL != "https://a" || !s.Enabled {
		t.Fatalf("anthropic fallback: %+v", s)
	}
	s = EnvSettings(config.AIEnv{OpenAIBaseURL: "https://o", OpenAIAPIKey: "k"})
	if s.Protocol != "openai" || s.Enabled {
		t.Fatalf("no model must stay disabled: %+v", s)
	}
}
