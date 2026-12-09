package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const (
	botReplyTimeout      = 90 * time.Second
	botReplyDedupWindow  = 10 * time.Minute
	botReplyMaxRunes     = chatMessageMaxRunes
	botReplySystemPrompt = "You are JClaw, a helpful assistant inside a team chat. " +
		"Answer concisely in the language the user writes in."
)

var botMentionRE = regexp.MustCompile(`(?i)(^|[\s，,])@jclaw(?:[-_ ]?(?:ai|assistant|助手))?([:：,，\s]|$)`)

func (s *Service) queueBotReply(client mattermostUserClient, identity requestauth.Identity, channelID string, messageText string, post mattermostPost) bool {
	messageText = strings.TrimSpace(messageText)
	channelID = strings.TrimSpace(channelID)
	botUserID := strings.TrimSpace(s.config.MattermostBotUserID)
	if channelID == "" || messageText == "" || botUserID == "" || strings.TrimSpace(s.config.MattermostBotToken) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(post.UserID), botUserID) || s.isBotUsername(identity.Username) {
		return false
	}
	if isBot, _ := post.Props["jclaw_assistant"].(bool); isBot {
		return false
	}
	rootID := ""
	addressed := false
	if s.messageMentionsBot(messageText) {
		addressed = true
		rootID = firstString(post.RootID, post.ID)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		channel, err := client.channel(ctx, channelID)
		cancel()
		if err == nil && strings.EqualFold(channel.Type, "D") && strings.Contains(strings.ToLower(channel.Name), strings.ToLower(botUserID)) {
			addressed = true
		}
	}
	if !addressed {
		return false
	}

	dedupKey := strings.TrimSpace(post.ID)
	if dedupKey == "" {
		sum := sha256.Sum256([]byte(channelID + "|" + identity.Username + "|" + messageText))
		dedupKey = "h:" + hex.EncodeToString(sum[:8])
	}
	if _, dup := s.botReplySeen.LoadOrStore(dedupKey, time.Now()); dup {
		return true
	}
	time.AfterFunc(botReplyDedupWindow, func() { s.botReplySeen.Delete(dedupKey) })
	go s.runBotReply(identity, channelID, rootID, messageText)
	return true
}

func (s *Service) runBotReply(identity requestauth.Identity, channelID, rootID, messageText string) {
	defer logRecoveredPanic("chat bot reply")
	ctx, cancel := context.WithTimeout(withCompanyViewer(context.Background(), identity), botReplyTimeout)
	defer cancel()
	bot, err := s.mattermostBotUserClient()
	if err != nil {
		log.Printf("chat bot reply skipped: %v", err)
		return
	}
	reply, _, err := s.generateAIReplyContext(ctx, map[string]any{
		"messages": []map[string]any{
			{"role": "system", "content": botReplySystemPrompt},
			{"role": "user", "content": messageText},
		},
	})
	if err != nil {
		log.Printf("chat bot reply failed channel=%s: %v", channelID, err)
		return
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return
	}
	if runes := []rune(reply); len(runes) > botReplyMaxRunes {
		reply = string(runes[:botReplyMaxRunes])
	}
	if _, err := bot.send(ctx, channelID, reply, rootID, nil, map[string]any{"jclaw_assistant": true}); err != nil {
		log.Printf("chat bot reply post failed channel=%s: %v", channelID, err)
	}
}

func (s *Service) messageMentionsBot(message string) bool {
	message = strings.TrimSpace(message)
	if message == "" {
		return false
	}
	if botMentionRE.MatchString(message) {
		return true
	}
	name := strings.Trim(strings.ToLower(s.config.MattermostBotName), "@ ")
	if name == "" || name == "jclaw" {
		return false
	}
	return strings.Contains(strings.ToLower(message), "@"+name)
}

func (s *Service) mattermostBotUserClient() (mattermostUserClient, error) {
	token := strings.TrimSpace(s.config.MattermostBotToken)
	if token == "" {
		return mattermostUserClient{}, fmt.Errorf("MATTERMOST_BOT_TOKEN not configured")
	}
	apiBase := normalizeChatMattermostAPIURL(s.config.MattermostAPIURL)
	if apiBase == "" {
		return mattermostUserClient{}, fmt.Errorf("JCLAW_CHAT_MATTERMOST_API_URL not configured")
	}
	return mattermostUserClient{
		apiBase: apiBase,
		token:   token,
		client:  &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (s *Service) isBotUsername(username string) bool {
	username = strings.Trim(strings.ToLower(username), "@ ")
	if username == "" {
		return false
	}
	botName := strings.Trim(strings.ToLower(s.config.MattermostBotName), "@ ")
	return username == "jclaw" || username == "jclaw-assistant" || username == "jclaw-ai" || (botName != "" && username == botName)
}
