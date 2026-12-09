package authz

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type ErrorWriter func(http.ResponseWriter, int, any)

type Checker struct {
	DB            *sql.DB
	SessionSecret string
}

func (c Checker) RequirePermission(permission string, next http.HandlerFunc, writeError ErrorWriter) http.HandlerFunc {
	return c.RequirePermissionWithError(permission, permission+" required", next, writeError)
}

func (c Checker) RequirePermissionWithError(permission string, forbiddenError string, next http.HandlerFunc, writeError ErrorWriter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity, ok := c.SignedIdentity(w, r, writeError)
		if !ok {
			return
		}
		allowed, _, err := HasPermission(r.Context(), c.DB, identity.Username, identity.UID, identity.Roles, permission)
		if err != nil {
			writeAuthzError(writeError, w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !allowed {
			if strings.TrimSpace(forbiddenError) == "" {
				forbiddenError = permission + " required"
			}
			writeAuthzError(writeError, w, http.StatusForbidden, map[string]any{"error": forbiddenError})
			return
		}
		next(w, r)
	}
}

func (c Checker) SignedIdentity(w http.ResponseWriter, r *http.Request, writeError ErrorWriter) (requestauth.Identity, bool) {
	sessionRequest := requestauth.SanitizedRequest(r, c.SessionSecret)
	identity, ok := requestauth.FromRequest(sessionRequest, c.SessionSecret)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeAuthzError(writeError, w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return requestauth.Identity{}, false
	}
	return identity, true
}

func RemoveSpoofableIdentityHeaders(header http.Header) {
	requestauth.RemoveSpoofableIdentityHeaders(header)
}

func writeAuthzError(writeError ErrorWriter, w http.ResponseWriter, status int, body any) {
	if writeError != nil {
		writeError(w, status, body)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"authorization failed"}`))
}
