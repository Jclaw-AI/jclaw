package worker

import (
	"testing"
	"time"
)

func TestParseVoiceHHMM(t *testing.T) {
	cases := []struct {
		in  string
		min int
		ok  bool
	}{
		{"21:00", 21 * 60, true},
		{"09:00", 9 * 60, true},
		{" 9:5 ", 9*60 + 5, true},
		{"00:00", 0, true},
		{"23:59", 23*60 + 59, true},
		{"24:00", 0, false},
		{"12:60", 0, false},
		{"-1:00", 0, false},
		{"abc", 0, false},
		{"", 0, false},
		{"12", 0, false},
	}
	for _, c := range cases {
		got, ok := parseVoiceHHMM(c.in)
		if ok != c.ok || (ok && got != c.min) {
			t.Errorf("parseVoiceHHMM(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.min, c.ok)
		}
	}
}

func TestConfigFromEnvUsesShanghaiQuietHoursViaJSTDefaults(t *testing.T) {
	t.Setenv("JCLAW_WORKER_VOICE_QUIET_START", "")
	t.Setenv("JCLAW_WORKER_VOICE_QUIET_END", "")

	cfg := ConfigFromEnv()
	if cfg.VoiceQuietStart != "22:00" || cfg.VoiceQuietEnd != "10:00" {
		t.Fatalf("quiet hours = %s-%s JST, want 22:00-10:00 JST", cfg.VoiceQuietStart, cfg.VoiceQuietEnd)
	}
}

func TestVoiceInQuietHours(t *testing.T) {

	svc := &Service{config: Config{VoiceQuietStart: "22:00", VoiceQuietEnd: "10:00"}}
	utc := func(h, m, s int) time.Time { return time.Date(2026, 6, 24, h, m, s, 0, time.UTC) }
	cases := []struct {
		name  string
		now   time.Time
		quiet bool
	}{
		{"上海 20:59:59 / JST 21:59:59 开放末端", utc(12, 59, 59), false},
		{"上海 21:00:00 / JST 22:00:00 进入静默", utc(13, 0, 0), true},
		{"上海 08:59:59 / JST 09:59:59 临界仍静默", utc(0, 59, 59), true},
		{"上海 09:00:00 / JST 10:00:00 窗口末端开放", utc(1, 0, 0), false},
		{"上海 12:00 / JST 13:00 工作时段", utc(4, 0, 0), false},
		{"上海 03:00 / JST 04:00 凌晨静默", utc(19, 0, 0), true},
	}
	for _, c := range cases {
		if got := svc.voiceInQuietHours(c.now); got != c.quiet {
			t.Errorf("%s: voiceInQuietHours = %v, want %v", c.name, got, c.quiet)
		}
	}

	day := &Service{config: Config{VoiceQuietStart: "01:00", VoiceQuietEnd: "05:00"}}
	if !day.voiceInQuietHours(utc(18, 0, 0)) {
		t.Errorf("same-day window: 03:00 JST should be quiet")
	}
	if day.voiceInQuietHours(utc(3, 0, 0)) {
		t.Errorf("same-day window: 12:00 JST should not be quiet")
	}

	for _, cfg := range []Config{
		{VoiceQuietStart: "", VoiceQuietEnd: ""},
		{VoiceQuietStart: "22:00", VoiceQuietEnd: "22:00"},
		{VoiceQuietStart: "bad", VoiceQuietEnd: "10:00"},
	} {
		s := &Service{config: cfg}
		if !s.voiceInQuietHours(utc(4, 0, 0)) {
			t.Errorf("cfg %+v: invalid quiet hours must block calls", cfg)
		}
	}
}
