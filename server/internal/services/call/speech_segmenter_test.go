package call

import (
	"encoding/binary"
	"math"
	"testing"
)

func segFrame(speech bool) []byte {
	if speech {
		return loudPCM(0.1)
	}
	return make([]byte, 3200)
}

type segEvent struct {
	frame         int
	before, after bool
}

func runSegmenter(g *speechSegmenter, pattern ...struct {
	speech bool
	frames int
}) []segEvent {
	events := []segEvent{}
	i := 0
	for _, p := range pattern {
		for n := 0; n < p.frames; n++ {
			b, a := g.feed(segFrame(p.speech))
			if b || a {
				events = append(events, segEvent{i, b, a})
			}
			i++
		}
	}
	return events
}

type seg = struct {
	speech bool
	frames int
}

func TestSpeechSegmenterCommitsAfterNaturalPause(t *testing.T) {
	ev := runSegmenter(newSpeechSegmenter(true), seg{true, 40}, seg{false, 15})

	if len(ev) != 1 || !ev[0].after || ev[0].frame != 49 {
		t.Fatalf("events = %+v, want one after-commit at frame 49", ev)
	}
}

func TestSpeechSegmenterShortPauseDoesNotCommit(t *testing.T) {
	ev := runSegmenter(newSpeechSegmenter(true), seg{true, 20}, seg{false, 5}, seg{true, 20})
	if len(ev) != 0 {
		t.Fatalf("events = %+v, want none for a 500ms pause in a short sentence", ev)
	}

	ev = runSegmenter(newSpeechSegmenter(true), seg{true, 40}, seg{false, 8}, seg{true, 40})
	if len(ev) != 0 {
		t.Fatalf("events = %+v, want none for an 800ms breath mid-sentence", ev)
	}
}

func TestSpeechSegmenterShortUtteranceWaitsForMinSegment(t *testing.T) {

	ev := runSegmenter(newSpeechSegmenter(true), seg{true, 10}, seg{false, 40})
	if len(ev) != 1 || !ev[0].after || ev[0].frame != 39 {
		t.Fatalf("events = %+v, want after-commit at frame 39 (segment reaches 4s)", ev)
	}
}

func sinePCM(seconds float64, amplitude float64) []byte {
	n := int(seconds * 16000)
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		v := int16(amplitude * math.Sin(2*math.Pi*220*float64(i)/16000))
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func TestSpeechSegmenterQuietTrackAdaptsThreshold(t *testing.T) {
	g := newSpeechSegmenter(true)
	commits := 0
	feed := func(frame []byte) {
		if b, a := g.feed(frame); b || a {
			commits++
		}
	}

	for i := 0; i < 20; i++ {
		feed(sinePCM(0.1, 30))
	}
	for i := 0; i < 100; i++ {
		if i%5 == 4 {
			feed(sinePCM(0.1, 30))
		} else {
			feed(sinePCM(0.1, 350))
		}
	}
	if commits != 0 {
		t.Fatalf("quiet continuous speech committed %d times; want 0 (it must count as speech)", commits)
	}

	for i := 0; i < 10; i++ {
		feed(sinePCM(0.1, 30))
	}
	if commits != 1 {
		t.Fatalf("commits = %d after 1s of noise floor, want 1", commits)
	}
}

func TestSpeechSegmenterThresholdNeverAboveFixedCap(t *testing.T) {
	g := newSpeechSegmenter(true)
	for i := 0; i < 600; i++ {
		g.feed(segFrame(true))
	}
	if th := g.threshold(); th > segmenterSpeechThreshold {
		t.Fatalf("threshold = %v, must not exceed %v", th, segmenterSpeechThreshold)
	}
}

func TestSpeechSegmenterLongSentenceUsesShortPause(t *testing.T) {
	ev := runSegmenter(newSpeechSegmenter(true), seg{true, 210}, seg{false, 3}, seg{true, 10})
	if len(ev) != 1 || !ev[0].after || ev[0].frame != 212 {
		t.Fatalf("events = %+v, want after-commit at frame 212 (21s + 300ms pause)", ev)
	}
}

func TestSpeechSegmenterHardCommitBeforeServerLimit(t *testing.T) {
	ev := runSegmenter(newSpeechSegmenter(true), seg{true, 300})
	if len(ev) != 1 || ev[0].frame != 279 {
		t.Fatalf("events = %+v, want hard commit at frame 279 (28s)", ev)
	}
}

func TestSpeechSegmenterSilenceNeverCommits(t *testing.T) {
	if ev := runSegmenter(newSpeechSegmenter(true), seg{false, 900}); len(ev) != 0 {
		t.Fatalf("events = %+v, want none for 90s of silence", ev)
	}
}

func TestSpeechSegmenterFlushesLongSilenceBeforeSpeech(t *testing.T) {
	ev := runSegmenter(newSpeechSegmenter(true), seg{false, 80}, seg{true, 5})
	if len(ev) != 1 || !ev[0].before || ev[0].after || ev[0].frame != 80 {
		t.Fatalf("events = %+v, want before-commit on first speech frame 80", ev)
	}
	ev = runSegmenter(newSpeechSegmenter(true), seg{false, 30}, seg{true, 5})
	if len(ev) != 0 {
		t.Fatalf("events = %+v, want no flush after only 3s silence", ev)
	}
}

func TestSpeechSegmenterDisabledInFastMode(t *testing.T) {
	if ev := runSegmenter(newSpeechSegmenter(false), seg{true, 20}, seg{false, 20}, seg{true, 300}); len(ev) != 0 {
		t.Fatalf("fast mode must never commit: %+v", ev)
	}
}
