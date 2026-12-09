package admin

import (
	"errors"
	"net/http"
)

func llmControlPlaneETag(revision string) string {
	return `"` + revision + `"`
}

func llmControlPlaneRevisionFromPayload(payload map[string]any) (string, error) {
	revision, ok := payload["revision"].(string)
	if !ok || !validLLMControlPlaneRevision(revision) {
		return "", errors.New("llm control plane response has no valid revision")
	}
	return revision, nil
}

func parseLLMControlPlaneExpectedRevision(r *http.Request, payload map[string]any) (*string, error) {
	var headerRevision string
	headerPresent := false
	if values := r.Header.Values("If-Match"); len(values) > 0 {
		if len(values) != 1 {
			return nil, errors.New("If-Match must contain exactly one strong ETag")
		}
		value := values[0]
		if len(value) != 66 || value[0] != '"' || value[len(value)-1] != '"' {
			return nil, errors.New("If-Match must be one quoted strong 64-hex ETag")
		}
		headerRevision = value[1 : len(value)-1]
		if !validLLMControlPlaneRevision(headerRevision) {
			return nil, errors.New("If-Match must be one quoted strong 64-hex ETag")
		}
		headerPresent = true
	}

	bodyRevision := ""
	bodyPresent := false
	if raw, exists := payload["expected_revision"]; exists {
		value, ok := raw.(string)
		if !ok || !validLLMControlPlaneRevision(value) {
			return nil, errors.New("expected_revision must be one lowercase 64-hex revision")
		}
		bodyRevision = value
		bodyPresent = true
		delete(payload, "expected_revision")
	}
	if headerPresent && bodyPresent && headerRevision != bodyRevision {
		return nil, errors.New("If-Match and expected_revision must match")
	}
	if headerPresent {
		return &headerRevision, nil
	}
	if bodyPresent {
		return &bodyRevision, nil
	}
	return nil, nil
}
