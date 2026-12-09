package call

import (
	"testing"
	"time"
)

func TestDecideRecordingWatchdog(t *testing.T) {
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	iso := func(min int) string { return now.Add(-time.Duration(min) * time.Minute).Format(time.RFC3339) }
	base := func() RecordingSession {
		return RecordingSession{
			SessionID:            "s1",
			Mode:                 "pwa-call",
			Status:               "recording",
			RoomName:             "jclaw-room",
			RecordingEgressID:    "EG_x",
			RecordingRequestedAt: iso(10),
		}
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.RecordingRequestedAt = iso(130) }), now, 120, 120); !a.stop || a.reason != "max-duration" {
		t.Fatalf("over-max should stop with max-duration, got %+v", a)
	}

	if a := decideRecordingWatchdog(base(), now, 120, 120); a.stop || !a.checkRoom {
		t.Fatalf("pwa-call past grace should request room check, got %+v", a)
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.RecordingRequestedAt = iso(0) }), now, 120, 120); a.stop || a.checkRoom {
		t.Fatalf("within grace should be no-op, got %+v", a)
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.RecordingStopRequestedAt = iso(1) }), now, 120, 120); a.stop || a.checkRoom {
		t.Fatalf("already stopping should be no-op, got %+v", a)
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.RecordingEgressID = "" }), now, 120, 120); a.stop || a.checkRoom {
		t.Fatalf("no egress should be no-op, got %+v", a)
	}
	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.Status = "completed" }), now, 120, 120); a.stop || a.checkRoom {
		t.Fatalf("completed should be no-op, got %+v", a)
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) { s.Mode = "calls-recording-bridge" }), now, 120, 120); a.stop || a.checkRoom {
		t.Fatalf("non-pwa under max should be no-op, got %+v", a)
	}

	if a := decideRecordingWatchdog(mut(base(), func(s *RecordingSession) {
		s.Mode = "calls-recording-bridge"
		s.RecordingRequestedAt = iso(200)
	}), now, 120, 120); !a.stop {
		t.Fatalf("non-pwa over max should still stop, got %+v", a)
	}
}

func mut(s RecordingSession, f func(*RecordingSession)) RecordingSession {
	f(&s)
	return s
}
