package resource

import (
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/userlimits"
)

func (s *Service) guardTaskOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity, ok := s.sessionIdentity(r); ok && identity.Username != "" &&
			userlimits.TaskOnly(r.Context(), s.db, identity.Username) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "管理员已将你的账号设为仅任务模式，无法使用资料库"})
			return
		}
		next(w, r)
	}
}
