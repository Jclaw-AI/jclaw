package call

import (
	"context"
	"log"
	"strings"
	"time"
)

const recordingWatchdogInterval = 60 * time.Second

const recordingWatchdogGraceSeconds = 120

type recordingWatchdogAction struct {
	stop      bool
	reason    string
	checkRoom bool
}

func decideRecordingWatchdog(sess RecordingSession, now time.Time, maxMinutes, graceSeconds int) recordingWatchdogAction {

	if strings.TrimSpace(sess.RecordingEgressID) == "" || strings.TrimSpace(sess.RecordingStopRequestedAt) != "" {
		return recordingWatchdogAction{}
	}
	if !strings.EqualFold(strings.TrimSpace(sess.Status), "recording") {
		return recordingWatchdogAction{}
	}
	started := recordingStartedAt(sess)
	if started.IsZero() {
		return recordingWatchdogAction{}
	}
	age := now.Sub(started)
	if maxMinutes > 0 && age >= time.Duration(maxMinutes)*time.Minute {
		return recordingWatchdogAction{stop: true, reason: "max-duration"}
	}

	if strings.EqualFold(sess.Mode, "pwa-call") && age >= time.Duration(graceSeconds)*time.Second {
		return recordingWatchdogAction{checkRoom: true}
	}
	return recordingWatchdogAction{}
}

func recordingStartedAt(sess RecordingSession) time.Time {
	for _, v := range []string{sess.RecordingRequestedAt, sess.CreatedAt} {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (s *Service) startRecordingWatchdog() {
	go func() {
		ticker := time.NewTicker(recordingWatchdogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.sweepStop:
				return
			case <-ticker.C:
				s.sweepStuckRecordings()
			}
		}
	}()
}

func (s *Service) sweepStuckRecordings() {

	state, err := s.loadRecordingStateWhere(recordingWhereRecordingStatus)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	maxMinutes := s.config.RecordingMaxMinutes
	for _, sess := range state.Sessions {
		action := decideRecordingWatchdog(sess, now, maxMinutes, recordingWatchdogGraceSeconds)
		if !action.stop && !action.checkRoom {
			continue
		}
		reason := action.reason
		if action.checkRoom {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			humans, herr := s.roomHumanParticipantCount(ctx, sess.RoomName)
			cancel()
			if herr != nil || humans > 0 {
				continue
			}
			reason = "room-empty"
		}
		s.watchdogStopRecording(sess, reason)
	}
}

func (s *Service) watchdogStopRecording(sess RecordingSession, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.stopRecordingEgresses(ctx, sess); err != nil {
		log.Printf("[jclaw-call] recording watchdog stop failed room=%s egress=%s reason=%s: %v", sess.RoomName, sess.RecordingEgressID, reason, err)
		return
	}
	updated, err := s.patchRecordingSession(sess.SessionID, map[string]any{"status": "stopping", "recordingStopRequestedAt": nowISO(), "lastWebhookError": ""})
	if err == nil && updated.isTrackRecording() {

		s.maybeFinalizeTrackRecording(ctx, updated)
	}
	log.Printf("[jclaw-call] recording watchdog stopped room=%s egress=%s reason=%s ageMax=%dm", sess.RoomName, sess.RecordingEgressID, reason, s.config.RecordingMaxMinutes)
}
