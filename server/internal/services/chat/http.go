package chat

import (
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"

	"encoding/json"
	"net/http"
)

func writeJSONWithETag(w http.ResponseWriter, r *http.Request, status int, value any) {
	etagjson.Write(w, r, status, value)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
