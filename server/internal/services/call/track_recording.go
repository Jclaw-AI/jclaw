package call

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	recordingModeTrack     = "track"
	recordingModeComposite = "composite"
)

type RecordingTrackEgress struct {
	EgressID            string `json:"egressId"`
	TrackSID            string `json:"trackSid,omitempty"`
	ParticipantIdentity string `json:"participantIdentity,omitempty"`
	Username            string `json:"username,omitempty"`

	Status      string `json:"status,omitempty"`
	RequestedAt string `json:"requestedAt,omitempty"`

	StartedAt string `json:"startedAt,omitempty"`
	EndedAt   string `json:"endedAt,omitempty"`
	Path      string `json:"path,omitempty"`
	Error     string `json:"error,omitempty"`
}

func callRecordingModeFromEnv(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), recordingModeComposite) {
		return recordingModeComposite
	}
	return recordingModeTrack
}

func (s *Service) trackRecordingEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(s.config.RecordingMode), recordingModeTrack)
}

func (s RecordingSession) isTrackRecording() bool {
	return s.RecordingMode == recordingModeTrack
}

func isTerminalEgressStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "complete", "completed", "failed", "aborted", "limit_reached", "start_failed":
		return true
	default:
		return false
	}
}

func (s RecordingSession) ownsTrackEgress(egressID string) bool {
	if strings.TrimSpace(egressID) == "" {
		return false
	}
	for _, entry := range s.TrackEgresses {
		if entry.EgressID == egressID {
			return true
		}
	}
	return false
}

func (s RecordingSession) hasTrack(trackSID string) bool {
	for _, entry := range s.TrackEgresses {
		if entry.TrackSID == trackSID {
			return true
		}
	}
	return false
}

func (s RecordingSession) activeTrackEgresses() []RecordingTrackEgress {
	out := []RecordingTrackEgress{}
	for _, entry := range s.TrackEgresses {
		if !isTerminalEgressStatus(entry.Status) {
			out = append(out, entry)
		}
	}
	return out
}

func (s *RecordingSession) upsertTrackEgress(entry RecordingTrackEgress) {
	if strings.TrimSpace(entry.EgressID) == "" {
		return
	}
	for i := range s.TrackEgresses {
		current := &s.TrackEgresses[i]
		if current.EgressID != entry.EgressID {
			continue
		}
		if entry.Status != "" && !(isTerminalEgressStatus(current.Status) && !isTerminalEgressStatus(entry.Status)) {
			current.Status = entry.Status
		}
		current.TrackSID = firstString(current.TrackSID, entry.TrackSID)
		current.ParticipantIdentity = firstString(current.ParticipantIdentity, entry.ParticipantIdentity)
		current.Username = firstString(current.Username, entry.Username)
		current.RequestedAt = firstString(current.RequestedAt, entry.RequestedAt)
		current.StartedAt = firstString(entry.StartedAt, current.StartedAt)
		current.EndedAt = firstString(entry.EndedAt, current.EndedAt)
		current.Path = firstString(entry.Path, current.Path)
		current.Error = firstString(entry.Error, current.Error)
		return
	}
	s.TrackEgresses = append(s.TrackEgresses, entry)
	if strings.TrimSpace(s.RecordingEgressID) == "" {

		s.RecordingEgressID = entry.EgressID
	}
}

func isMicrophoneAudioTrack(track map[string]any) bool {
	if strings.TrimSpace(firstString(stringFromAny(track["sid"]), stringFromAny(track["trackSid"]), stringFromAny(track["track_sid"]))) == "" {
		return false
	}
	typ := strings.ToLower(stringFromAny(firstNonNil(track["type"], track["trackType"], track["track_type"])))
	if typ != "" && typ != "audio" && typ != "0" {
		return false
	}
	switch liveKitTrackSource(track) {
	case "", "0", "unknown", "microphone", "2":
		return true
	default:
		return false
	}
}

func liveKitTrackSID(track map[string]any) string {
	return strings.TrimSpace(firstString(stringFromAny(track["sid"]), stringFromAny(track["trackSid"]), stringFromAny(track["track_sid"])))
}

func (s *Service) trackEgressPayload(roomName, trackSID, identity string) map[string]any {
	filename := roomName + "-" + slugToken(identity) + "-" + trackSID + "-{time}.ogg"
	file := map[string]any{
		"filepath": strings.TrimRight(s.config.LiveKitContainerRecDir, "/") + "/" + filename,
	}
	return map[string]any{
		"roomName": roomName,
		"trackId":  trackSID,
		"file":     file,
	}
}

func (s *Service) beginPwaTrackRecording(ctx context.Context, session RecordingSession) (RecordingSession, error) {
	updated, err := s.patchRecordingSession(session.SessionID, map[string]any{
		"recordingMode":        recordingModeTrack,
		"status":               "recording",
		"recordingRequestedAt": nowISO(),
		"lastWebhookError":     "",
	})
	if err != nil {
		return session, err
	}
	return s.ensureTrackEgresses(ctx, updated)
}

func (s *Service) resumePwaTrackRecording(ctx context.Context, existing RecordingSession) (RecordingSession, error) {
	switch strings.ToLower(strings.TrimSpace(existing.Status)) {
	case "completed", "archived", "processing":
		return existing, nil
	}
	if existing.RecordingMixClaimedAt != "" {
		return existing, nil
	}
	if existing.RecordingStopRequestedAt != "" {

		humans, err := s.roomHumanParticipantCount(ctx, existing.RoomName)
		if err != nil || humans < s.pwaRecordingMinParticipants() {
			return existing, nil
		}
		resumed, err := s.patchRecordingSession(existing.SessionID, map[string]any{"recordingStopRequestedAt": "", "status": "recording"})
		if err != nil {
			return existing, err
		}
		existing = resumed
	}
	return s.ensureTrackEgresses(ctx, existing)
}

func (s *Service) ensureTrackEgresses(ctx context.Context, session RecordingSession) (RecordingSession, error) {
	data, err := s.liveKitPost(ctx, "/twirp/livekit.RoomService/ListParticipants", map[string]any{"room": session.RoomName}, session.RoomName, false)
	if err != nil {
		log.Printf("[jclaw-call] track recording list participants failed room=%s: %v", session.RoomName, err)
		return session, nil
	}
	list, _ := data["participants"].([]any)
	var firstErr error
	for _, item := range list {
		participant := mapFromAny(item)
		if !isHumanLiveKitParticipant(participant) {
			continue
		}
		tracks, _ := participant["tracks"].([]any)
		for _, rawTrack := range tracks {
			track := mapFromAny(rawTrack)
			if !isMicrophoneAudioTrack(track) || session.hasTrack(liveKitTrackSID(track)) {
				continue
			}
			updated, startErr := s.startTrackEgress(ctx, session, participant, track)
			if startErr != nil {
				if firstErr == nil {
					firstErr = startErr
				}
				continue
			}
			session = updated
		}
	}
	if len(session.TrackEgresses) == 0 && firstErr != nil {
		updated, _ := s.patchRecordingSession(session.SessionID, map[string]any{"status": "error", "lastWebhookError": firstErr.Error()})
		return updated, firstErr
	}
	return session, nil
}

func (s *Service) startTrackEgress(ctx context.Context, session RecordingSession, participant, track map[string]any) (RecordingSession, error) {
	trackSID := liveKitTrackSID(track)
	identity := strings.TrimSpace(firstString(stringFromAny(participant["identity"]), stringFromAny(track["participantIdentity"])))
	res, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StartTrackEgress", s.trackEgressPayload(session.RoomName, trackSID, identity), session.RoomName, false)
	if err != nil {
		log.Printf("[jclaw-call] track egress start failed room=%s track=%s identity=%s: %v", session.RoomName, trackSID, identity, err)
		return session, err
	}
	egressID := firstString(stringFromAny(res["egressId"]), stringFromAny(res["egress_id"]))
	if egressID == "" {
		return session, errors.New("track egress id missing")
	}
	entry := RecordingTrackEgress{
		EgressID:            egressID,
		TrackSID:            trackSID,
		ParticipantIdentity: identity,
		Username:            liveKitParticipantUsername(stringFromAny(participant["name"]), identity),
		Status:              firstString(normalizedEgressStatus(firstNonNil(res["status"], res["Status"])), "starting"),
		RequestedAt:         time.Now().UTC().Format(time.RFC3339Nano),
		StartedAt:           egressTimestamp(firstNonNil(res["startedAt"], res["started_at"])),
	}
	log.Printf("[jclaw-call] track egress started room=%s track=%s identity=%s egress=%s", session.RoomName, trackSID, identity, egressID)
	return s.patchRecordingSession(session.SessionID, map[string]any{"trackEgress": entry})
}

func (s *Service) handleTrackRecordingPublished(ctx context.Context, session RecordingSession, event map[string]any) (bool, map[string]any) {
	track := mapFromAny(firstNonNil(event["track"], event["trackInfo"], event["track_info"]))
	if session.Mode != "pwa-call" || !isMicrophoneAudioTrack(track) {
		return false, nil
	}
	participant := mapFromAny(event["participant"])
	ignored := func(reason string) (bool, map[string]any) {
		return true, map[string]any{"ok": true, "ignored": reason, "roomName": session.RoomName, "sessionId": session.SessionID}
	}
	if !isHumanLiveKitParticipant(participant) {
		return ignored("non-human-track")
	}
	lock := s.recordingStartLock(session.RoomName)
	lock.Lock()
	defer lock.Unlock()
	current, found, err := s.findRecordingByID(session.SessionID)
	if err != nil || !found {
		return ignored("session-unavailable")
	}
	if !strings.EqualFold(current.Status, "recording") || current.RecordingStopRequestedAt != "" || current.RecordingMixClaimedAt != "" {
		return ignored("recording-not-active")
	}
	trackSID := liveKitTrackSID(track)
	if current.hasTrack(trackSID) {
		return ignored("track-already-recorded")
	}
	updated, err := s.startTrackEgress(ctx, current, participant, track)
	if err != nil {
		return true, map[string]any{"ok": false, "error": err.Error(), "roomName": session.RoomName, "sessionId": session.SessionID}
	}
	return true, map[string]any{"ok": true, "trackEgress": trackSID, "roomName": updated.RoomName, "sessionId": updated.SessionID, "session": updated.client(s.config)}
}

func (s *Service) stopRecordingEgresses(ctx context.Context, session RecordingSession) error {
	if !session.isTrackRecording() {
		if strings.TrimSpace(session.RecordingEgressID) == "" {
			return nil
		}
		_, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StopEgress", map[string]any{"egressId": session.RecordingEgressID}, session.RoomName, false)
		return err
	}
	active := session.activeTrackEgresses()
	var firstErr error
	stopped := 0
	for _, entry := range active {
		if _, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/StopEgress", map[string]any{"egressId": entry.EgressID}, session.RoomName, false); err != nil {
			log.Printf("[jclaw-call] track egress stop failed room=%s egress=%s: %v", session.RoomName, entry.EgressID, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		stopped++
	}
	if stopped == 0 && firstErr != nil {
		return firstErr
	}
	return nil
}

func (s *Service) maybeFinalizeTrackRecording(ctx context.Context, session RecordingSession) bool {
	if !session.isTrackRecording() || session.RecordingMixClaimedAt != "" || len(session.TrackEgresses) == 0 || len(session.activeTrackEgresses()) > 0 {
		return false
	}
	if session.RecordingStopRequestedAt == "" {

		humans, err := s.roomHumanParticipantCount(ctx, session.RoomName)
		if err != nil || humans > 0 {
			return false
		}
	}
	token := nowISO() + "#" + randomClaimSuffix()
	claimed, err := s.patchRecordingSession(session.SessionID, map[string]any{"recordingMixClaim": token})
	if err != nil || claimed.RecordingMixClaimedAt != token {
		return false
	}
	s.goBackground(func() { s.finishTrackRecording(claimed) })
	return true
}

func randomClaimSuffix() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Service) finishTrackRecording(session RecordingSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	tracks := []RecordingTrackEgress{}
	for _, entry := range session.TrackEgresses {
		if strings.TrimSpace(entry.Path) != "" {
			tracks = append(tracks, entry)
		}
	}
	patch := map[string]any{
		"status":                   "completed",
		"recordingStopRequestedAt": firstString(session.RecordingStopRequestedAt, nowISO()),
		"lastWebhookError":         "",
	}
	switch len(tracks) {
	case 0:

		patch["lastWebhookError"] = trackEgressFailureSummary(session.TrackEgresses)
	default:

		mixed, err := s.mixTrackRecordings(ctx, session, tracks)
		if err != nil {
			fallback := longestTrackEgress(tracks)
			log.Printf("[jclaw-call] track recording mix failed room=%s tracks=%d fallback=%s: %v", session.RoomName, len(tracks), recordingPathForLog(fallback.Path), err)
			patch["recordingPath"] = fallback.Path
			patch["lastWebhookError"] = "track_mix_failed: " + truncateString(err.Error(), 300)
		} else {
			patch["recordingPath"] = mixed
		}
	}
	updated, err := s.patchRecordingSession(session.SessionID, patch)
	if err != nil {
		log.Printf("[jclaw-call] track recording finish patch failed room=%s: %v", session.RoomName, err)
		return
	}
	if err := s.queueCallSummaryPipeline(ctx, updated.CallSessionID); err != nil {
		log.Printf("[jclaw-call] queue summary pipeline session=%s room=%s: %v", updated.CallSessionID, updated.RoomName, err)
	}
	s.finalizeCallRecording(updated)
}

func trackEgressFailureSummary(entries []RecordingTrackEgress) string {
	for _, entry := range entries {
		status := normalizedEgressStatus(entry.Status)
		if status == "" {
			continue
		}
		if entry.Error == "" {
			return egressEndedErrorPrefix + status
		}
		return egressEndedErrorPrefix + status + ": " + truncateString(entry.Error, 300)
	}
	return ""
}

func longestTrackEgress(tracks []RecordingTrackEgress) RecordingTrackEgress {
	best := tracks[0]
	bestDuration := time.Duration(-1)
	for _, entry := range tracks {
		start, end := parseTrackTime(entry.StartedAt), parseTrackTime(entry.EndedAt)
		duration := time.Duration(0)
		if !start.IsZero() && !end.IsZero() {
			duration = end.Sub(start)
		}
		if duration > bestDuration {
			best, bestDuration = entry, duration
		}
	}
	return best
}

func parseTrackTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t
	}
	return time.Time{}
}

func trackMixOffsets(tracks []RecordingTrackEgress) []int64 {
	starts := make([]time.Time, len(tracks))
	var base time.Time
	for i, entry := range tracks {
		start := parseTrackTime(entry.StartedAt)
		if start.IsZero() {
			start = parseTrackTime(entry.RequestedAt)
		}
		starts[i] = start
		if !start.IsZero() && (base.IsZero() || start.Before(base)) {
			base = start
		}
	}
	offsets := make([]int64, len(tracks))
	for i, start := range starts {
		if start.IsZero() || base.IsZero() {
			continue
		}
		offsets[i] = start.Sub(base).Milliseconds()
	}
	return offsets
}

func trackMixArgs(inputs []string, offsets []int64, output string) []string {
	args := []string{"-nostdin", "-v", "error", "-y"}
	for _, input := range inputs {
		args = append(args, "-i", input)
	}
	var filter strings.Builder
	labels := ""
	for i := range inputs {
		delay := int64(0)
		if i < len(offsets) && offsets[i] > 0 {
			delay = offsets[i]
		}
		fmt.Fprintf(&filter, "[%d:a]aresample=48000,adelay=%d:all=1[a%d];", i, delay, i)
		labels += fmt.Sprintf("[a%d]", i)
	}
	fmt.Fprintf(&filter, "%samix=inputs=%d:duration=longest:dropout_transition=0:normalize=0[mix]", labels, len(inputs))
	args = append(args, "-filter_complex", filter.String(), "-map", "[mix]", "-ac", "1", "-ar", "48000", "-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", output)
	return args
}

func (s *Service) mixTrackRecordings(ctx context.Context, session RecordingSession, tracks []RecordingTrackEgress) (string, error) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", errors.New("ffmpeg not found")
	}
	inputs := make([]string, 0, len(tracks))
	for _, entry := range tracks {
		if _, err := os.Stat(entry.Path); err != nil {
			return "", fmt.Errorf("fetch track %s: %w", entry.EgressID, err)
		}
		inputs = append(inputs, entry.Path)
	}
	dir := strings.TrimSpace(s.config.LiveKitRecordingsDir)
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	filename := slugToken(session.RoomName) + "-mixed-" + time.Now().UTC().Format("2006-01-02T150405") + ".mp4"
	output := filepath.Join(dir, filename)
	mixCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(mixCtx, bin, trackMixArgs(inputs, trackMixOffsets(tracks), output)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(output)
		return "", fmt.Errorf("ffmpeg amix: %v: %s", err, truncateString(strings.TrimSpace(stderr.String()), 300))
	}
	if info, err := os.Stat(output); err != nil || info.Size() == 0 {
		_ = os.Remove(output)
		return "", errors.New("ffmpeg amix produced empty file")
	}
	return output, nil
}

func (s *Service) reconcileTrackRecordingFromLiveKit(ctx context.Context, session RecordingSession) (RecordingSession, bool) {
	if session.RecordingMixClaimedAt != "" || strings.EqualFold(session.Status, "completed") {
		return session, false
	}
	changed := false
	if len(session.activeTrackEgresses()) > 0 {
		res, err := s.liveKitPost(ctx, "/twirp/livekit.Egress/ListEgress", map[string]any{"roomName": session.RoomName}, session.RoomName, false)
		if err != nil {
			return session, false
		}
		items, _ := firstNonNil(res["items"], res["egressItems"], res["egress_items"]).([]any)
		for _, item := range items {
			entry, ok := trackEgressFromInfo(mapFromAny(item), s.config)
			if !ok || !session.ownsTrackEgress(entry.EgressID) || !isTerminalEgressStatus(entry.Status) {
				continue
			}
			for _, existing := range session.TrackEgresses {
				if existing.EgressID == entry.EgressID && !isTerminalEgressStatus(existing.Status) {
					updated, perr := s.patchRecordingSession(session.SessionID, map[string]any{"trackEgress": entry})
					if perr == nil {
						session = updated
						changed = true
					}
				}
			}
		}
	}
	if s.maybeFinalizeTrackRecording(ctx, session) {
		if current, found, err := s.findRecordingByID(session.SessionID); err == nil && found {
			session = current
		}
		changed = true
	}
	return session, changed
}

func trackEgressFromInfo(info map[string]any, config Config) (RecordingTrackEgress, bool) {
	egressID := firstString(stringFromAny(info["egressId"]), stringFromAny(info["egress_id"]))
	if egressID == "" {
		return RecordingTrackEgress{}, false
	}
	file := mapFromAny(firstNonNil(firstListItem(info["fileResults"]), firstListItem(info["file_results"]), info["file"]))
	trackRequest := mapFromAny(info["track"])
	entry := RecordingTrackEgress{
		EgressID:  egressID,
		TrackSID:  firstString(stringFromAny(trackRequest["trackId"]), stringFromAny(trackRequest["track_id"])),
		Status:    normalizedEgressStatus(firstNonNil(info["status"], info["Status"])),
		StartedAt: egressTimestamp(firstNonNil(file["startedAt"], file["started_at"], info["startedAt"], info["started_at"])),
		EndedAt:   egressTimestamp(firstNonNil(file["endedAt"], file["ended_at"], info["endedAt"], info["ended_at"])),
		Path:      recordingPathFromWebhook(map[string]any{"egressInfo": info}, config),
		Error:     truncateString(firstString(stringFromAny(info["error"]), stringFromAny(info["Error"]), stringFromAny(info["details"])), 300),
	}
	return entry, true
}

func egressTimestamp(value any) string {
	var ns int64
	switch typed := value.(type) {
	case nil:
		return ""
	case float64:
		ns = int64(typed)
	case int64:
		ns = typed
	case int:
		ns = int64(typed)
	case json.Number:
		ns, _ = typed.Int64()
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return ""
		}
		ns = parsed
	default:
		return ""
	}
	if ns <= 0 {
		return ""
	}
	return time.Unix(0, ns).UTC().Format(time.RFC3339Nano)
}
