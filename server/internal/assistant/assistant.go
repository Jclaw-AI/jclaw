// Package assistant is the AI member of the chat ("JClaw AI"). It answers
// direct messages and @mentions by streaming a reply from the configured
// LLM provider into a chat post.
package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jclaw-AI/jclaw/server/internal/chat"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
	"github.com/Jclaw-AI/jclaw/server/internal/llm"
	"github.com/Jclaw-AI/jclaw/server/internal/secret"
)

// Account of the assistant in the chat backend.
const (
	Username    = "jclaw-ai"
	DisplayName = "JClaw AI"
	accountID   = "assistant"
)

const (
	settingsKey = "ai.settings"
	identityKey = "ai.identity"
	historySize = 30
	replyLimit  = 3 * time.Minute
	flushEvery  = 700 * time.Millisecond
)

// Settings configure the provider. APIKey is never serialized in clear text.
type Settings struct {
	Enabled      bool   `json:"enabled"`
	Protocol     string `json:"protocol"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
	APIKey       string `json:"-"`
}

type storedSettings struct {
	Settings
	SealedKey string `json:"api_key,omitempty"`
}

// Assistant answers in chat.
type Assistant struct {
	Chat   chat.Backend
	DB     *pgxpool.Pool
	Box    *secret.Box
	LLM    *llm.Client
	Env    config.AIEnv
	Locale string
	Log    *slog.Logger
	// Names resolves chat user ids to display names for the transcript.
	Names func(ctx context.Context, chatUserIDs []string) map[string]string

	mu    sync.Mutex
	ident *chat.Identity
	locks map[string]*sync.Mutex
	sem   chan struct{}
}

// New returns an assistant; at most four replies are generated at once.
func New(a *Assistant) *Assistant {
	a.locks = map[string]*sync.Mutex{}
	a.sem = make(chan struct{}, 4)
	if a.LLM == nil {
		a.LLM = llm.New()
	}
	return a
}

// EnvSettings derives settings from the environment, preferring whichever
// protocol has an API key.
func EnvSettings(env config.AIEnv) Settings {
	s := Settings{Protocol: llm.OpenAI, BaseURL: env.OpenAIBaseURL, APIKey: env.OpenAIAPIKey, Model: env.Model}
	if env.OpenAIAPIKey == "" && env.AnthropicAPIKey != "" {
		s = Settings{Protocol: llm.Anthropic, BaseURL: env.AnthropicBaseURL, APIKey: env.AnthropicAPIKey, Model: env.Model}
	}
	s.Enabled = s.APIKey != "" && s.Model != ""
	return s
}

// Settings returns the effective settings and whether they come from the
// admin console ("settings") or the environment ("env").
func (a *Assistant) Settings(ctx context.Context) (Settings, string, error) {
	var raw []byte
	err := a.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, settingsKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvSettings(a.Env), "env", nil
	}
	if err != nil {
		return Settings{}, "", err
	}
	var st storedSettings
	if err := json.Unmarshal(raw, &st); err != nil {
		return Settings{}, "", err
	}
	s := st.Settings
	if st.SealedKey != "" {
		if s.APIKey, err = a.Box.Open(st.SealedKey); err != nil {
			return Settings{}, "", fmt.Errorf("decrypt API key: %w", err)
		}
	}
	return s, "settings", nil
}

// SaveSettings stores settings, encrypting the API key.
func (a *Assistant) SaveSettings(ctx context.Context, s Settings) error {
	st := storedSettings{Settings: s}
	if s.APIKey != "" {
		sealed, err := a.Box.Seal(s.APIKey)
		if err != nil {
			return err
		}
		st.SealedKey = sealed
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = a.DB.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingsKey, b)
	return err
}

// ChatUserID is the assistant's chat user id, or "" before Identity has
// succeeded once.
func (a *Assistant) ChatUserID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ident == nil {
		return ""
	}
	return a.ident.UserID
}

// Identity provisions (once per process) and returns the assistant's chat
// identity. The token is stored encrypted.
func (a *Assistant) Identity(ctx context.Context) (chat.Identity, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ident != nil {
		return *a.ident, nil
	}
	var cur *chat.Identity
	var raw string
	err := a.DB.QueryRow(ctx, `SELECT value #>> '{}' FROM settings WHERE key = $1`, identityKey).Scan(&raw)
	if err == nil {
		if plain, err := a.Box.Open(raw); err == nil {
			var id chat.Identity
			if json.Unmarshal([]byte(plain), &id) == nil {
				cur = &id
			}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return chat.Identity{}, err
	}
	id, err := a.Chat.EnsureUser(ctx, chat.Account{ID: accountID, Username: Username, DisplayName: DisplayName, Active: true}, cur)
	if err != nil {
		return chat.Identity{}, err
	}
	b, _ := json.Marshal(id)
	sealed, err := a.Box.Seal(string(b))
	if err != nil {
		return chat.Identity{}, err
	}
	v, _ := json.Marshal(sealed)
	if _, err := a.DB.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, identityKey, v); err != nil {
		return chat.Identity{}, err
	}
	a.ident = &id
	return id, nil
}

var mentionRE = regexp.MustCompile(`(?i)(^|[^\w@.-])@(jclaw-ai|ai)\b`)

// Mentioned reports whether a message calls the assistant.
func Mentioned(message string) bool { return mentionRE.MatchString(message) }

func stripMention(message string) string {
	return strings.TrimSpace(mentionRE.ReplaceAllString(message, "$1"))
}

// ShouldReply reports whether a new post in channel c needs an answer.
func ShouldReply(c chat.Channel, aiUserID, message string) bool {
	if aiUserID == "" {
		return false
	}
	switch c.Type {
	case chat.TypeDirect:
		return len(c.Peers) == 1 && c.Peers[0] == aiUserID
	case chat.TypePublic, chat.TypePrivate:
		return Mentioned(message)
	}
	return false
}

// Reply answers in channelID in the background. limited tells the user they
// have hit the rate limit instead of calling the provider.
func (a *Assistant) Reply(channelID string, limited bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), replyLimit)
		defer cancel()
		if err := a.reply(ctx, channelID, limited); err != nil {
			a.Log.Warn("assistant reply failed", "channel", channelID, "err", err)
		}
	}()
}

func (a *Assistant) channelLock(id string) *sync.Mutex {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, ok := a.locks[id]
	if !ok {
		l = &sync.Mutex{}
		a.locks[id] = l
	}
	return l
}

func (a *Assistant) reply(ctx context.Context, channelID string, limited bool) error {
	lock := a.channelLock(channelID)
	lock.Lock()
	defer lock.Unlock()
	select {
	case a.sem <- struct{}{}:
		defer func() { <-a.sem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	me, err := a.Identity(ctx)
	if err != nil {
		return err
	}
	c, err := a.Chat.Channel(ctx, me, channelID)
	// Mentioned in a channel it is not in yet: join it (also private ones;
	// mentioning the assistant is how members invite it).
	if errors.Is(err, chat.ErrForbidden) || (err == nil && !c.Member && c.Type != chat.TypeDirect && c.Type != chat.TypeGroup) {
		if err := a.Chat.AddMember(ctx, channelID, me.UserID); err != nil {
			return fmt.Errorf("join channel: %w", err)
		}
	} else if err != nil {
		return err
	}

	t := texts[a.Locale]
	if t == nil {
		t = texts["ja"]
	}
	if limited {
		_, err := a.Chat.CreatePost(ctx, me, channelID, t["limited"], nil)
		return err
	}
	settings, _, err := a.Settings(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled || settings.APIKey == "" || settings.Model == "" {
		_, err := a.Chat.CreatePost(ctx, me, channelID, t["disabled"], nil)
		return err
	}

	history, err := a.Chat.Posts(ctx, me, channelID, "", historySize)
	if err != nil {
		return err
	}
	msgs := a.transcript(ctx, me.UserID, history)
	if len(msgs) == 0 {
		return nil
	}

	post, err := a.Chat.CreatePost(ctx, me, channelID, "…", nil)
	if err != nil {
		return err
	}
	var (
		buf       strings.Builder
		lastFlush = time.Now()
		flushed   string
	)
	flush := func(final bool) {
		text := buf.String()
		if text == flushed || (!final && text == "") {
			return
		}
		if !final {
			text += " ▍"
		}
		if err := a.Chat.UpdatePost(ctx, me, post.ID, text); err != nil {
			a.Log.Warn("assistant update failed", "err", err)
		}
		flushed = buf.String()
		lastFlush = time.Now()
	}
	system := settings.SystemPrompt
	if strings.TrimSpace(system) == "" {
		system = t["system"]
	}
	system += "\n\n" + fmt.Sprintf(t["today"], time.Now().Format("2006-01-02"))

	_, err = a.LLM.Stream(ctx, llm.Config{
		Protocol: settings.Protocol, BaseURL: settings.BaseURL, APIKey: settings.APIKey, Model: settings.Model,
	}, system, msgs, func(delta string) {
		buf.WriteString(delta)
		if time.Since(lastFlush) >= flushEvery {
			flush(false)
		}
	})
	if err != nil {
		a.Log.Warn("assistant provider error", "err", err)
		var pe *llm.Error
		detail := t["providerDown"]
		if errors.As(err, &pe) {
			detail = fmt.Sprintf("HTTP %d: %s", pe.Status, pe.Message)
		} else if errors.Is(err, context.DeadlineExceeded) {
			detail = t["timeout"]
		}
		if buf.Len() > 0 {
			buf.WriteString("\n\n")
		}
		buf.WriteString(fmt.Sprintf(t["error"], detail))
	}
	if strings.TrimSpace(buf.String()) == "" {
		buf.WriteString(t["empty"])
	}
	flush(true)
	return nil
}

// transcript turns recent posts into a conversation. The assistant's own
// posts are assistant turns; everyone else's are user turns prefixed with
// the author's name, so the model can follow group conversations.
func (a *Assistant) transcript(ctx context.Context, self string, posts []chat.Post) []llm.Message {
	var ids []string
	for _, p := range posts {
		ids = append(ids, p.UserID)
	}
	names := map[string]string{}
	if a.Names != nil {
		names = a.Names(ctx, ids)
	}
	var out []llm.Message
	for _, p := range posts {
		if p.Type != "" || strings.TrimSpace(p.Message) == "" || p.Message == "…" {
			continue
		}
		if p.UserID == self {
			out = append(out, llm.Message{Role: "assistant", Content: strings.TrimSuffix(p.Message, " ▍")})
			continue
		}
		name := names[p.UserID]
		if name == "" {
			name = "user"
		}
		out = append(out, llm.Message{Role: "user", Content: name + ": " + stripMention(p.Message)})
	}
	// The conversation must end with the user's turn.
	for len(out) > 0 && out[len(out)-1].Role != "user" {
		out = out[:len(out)-1]
	}
	return out
}

var texts = map[string]map[string]string{
	"ja": {
		"system":       "あなたはチームチャット JClaw に参加している AI アシスタント「JClaw AI」です。相手と同じ言語で、簡潔かつ丁寧に答えてください。メッセージの先頭には発言者の名前が付いています。",
		"today":        "今日の日付: %s",
		"disabled":     "AI アシスタントはまだ設定されていません。管理者が「AI 設定」で接続先を設定すると使えるようになります。",
		"limited":      "短時間に多くの依頼があったため、しばらくしてからもう一度お試しください。",
		"error":        "⚠️ AI の応答中にエラーが発生しました（%s）",
		"providerDown": "接続先に接続できません",
		"timeout":      "時間切れ",
		"empty":        "（応答がありませんでした）",
	},
	"en": {
		"system":       "You are \"JClaw AI\", an AI assistant in the JClaw team chat. Answer concisely and politely in the user's language. Each message starts with the author's name.",
		"today":        "Today's date: %s",
		"disabled":     "The AI assistant is not configured yet. An admin can set up a provider under \"AI settings\".",
		"limited":      "Too many requests in a short time. Please try again later.",
		"error":        "⚠️ The AI reply failed (%s)",
		"providerDown": "cannot reach the provider",
		"timeout":      "timed out",
		"empty":        "(no reply)",
	},
}
