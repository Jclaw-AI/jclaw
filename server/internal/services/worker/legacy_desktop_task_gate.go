package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var desktopBuildUserAgentPattern = regexp.MustCompile(`(^|[[:space:](;])(?i:JClawDesktop)/([0-9]+)($|[[:space:]);])`)

func desktopTaskListBuild(userAgent string) (int, bool) {
	matches := desktopBuildUserAgentPattern.FindStringSubmatch(userAgent)
	if len(matches) != 4 {
		return 0, false
	}
	build, err := strconv.Atoi(matches[2])
	if err != nil {
		return 0, false
	}
	return build, true
}

func desktopMinimumBuildFromManifest(file, platform string) (int, error) {
	body, err := os.ReadFile(strings.TrimSpace(file))
	if err != nil {
		return 0, err
	}
	var payload struct {
		Assets []struct {
			Platform     string `json:"platform"`
			Build        any    `json:"build"`
			MinimumBuild any    `json:"minimum_build"`
		} `json:"assets"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return 0, err
	}
	for _, asset := range payload.Assets {
		if strings.EqualFold(strings.TrimSpace(asset.Platform), platform) {
			if asset.MinimumBuild == nil {

				return nonNegativeDesktopBuild(asset.Build)
			}
			build, err := nonNegativeDesktopBuild(asset.MinimumBuild)
			if err != nil {
				return 0, fmt.Errorf("%s minimum_build: %w", platform, err)
			}
			return build, nil
		}
	}
	return 0, fmt.Errorf("desktop release policy missing platform %q", platform)
}

func nonNegativeDesktopBuild(value any) (int, error) {
	var text string
	switch typed := value.(type) {
	case json.Number:
		text = typed.String()
	case string:
		text = strings.TrimSpace(typed)
	case nil:
		return 0, errors.New("is missing")
	default:
		return 0, fmt.Errorf("must be an integer, got %T", value)
	}
	if text == "" || strings.ContainsAny(text, ".eE+-") {
		return 0, errors.New("must be a non-negative integer")
	}
	build, err := strconv.Atoi(text)
	if err != nil || build < 0 {
		return 0, errors.New("must be a non-negative integer")
	}
	return build, nil
}

func (s *Service) rejectLegacyDesktopTaskList(w http.ResponseWriter, r *http.Request) bool {
	build, desktopClient := desktopTaskListBuild(r.UserAgent())
	if !desktopClient {
		return false
	}
	minimumBuild, err := desktopMinimumBuildFromManifest(s.config.DesktopReleaseFile, "macos")
	if err != nil || minimumBuild <= 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code": "desktop_update_policy_unavailable",
		})
		return true
	}
	if build >= minimumBuild {
		return false
	}
	writeJSON(w, http.StatusUpgradeRequired, map[string]any{
		"code":          "desktop_update_required",
		"minimum_build": minimumBuild,
	})
	return true
}
