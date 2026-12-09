package chat

import (
	"strings"
	"testing"
)

func TestChatMessageLimitCountsUnicodeCharacters(t *testing.T) {
	tests := []struct {
		name    string
		message string
		tooLong bool
	}{
		{name: "four thousand Chinese characters", message: strings.Repeat("信", 4000)},
		{name: "four thousand emoji", message: strings.Repeat("🙂", 4000)},
		{name: "four thousand and one Chinese characters", message: strings.Repeat("信", 4001), tooLong: true},
		{name: "four thousand and one ASCII characters", message: strings.Repeat("a", 4001), tooLong: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := chatMessageTooLong(tt.message); got != tt.tooLong {
				t.Fatalf("chatMessageTooLong() = %v, want %v", got, tt.tooLong)
			}
		})
	}
}
