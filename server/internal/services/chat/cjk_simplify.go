package chat

import "github.com/Jclaw-AI/jclaw/server/internal/platform/textnorm"

func toSimplified(s string) string {
	return textnorm.ToSimplified(s)
}
