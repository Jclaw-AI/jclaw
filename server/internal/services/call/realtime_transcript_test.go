package call

import (
	"context"
	"strings"
	"testing"
)

func TestRealtimeTranscriptAssemble(t *testing.T) {
	s := &Service{realtime: newPwaRealtimeHub()}
	cs := "call-1"

	s.realtime.transcript.append(cs, realtimeTranscriptSegment{Username: "aki", StartMs: 3000, Text: "第三句"})
	s.realtime.transcript.append(cs, realtimeTranscriptSegment{Username: "tanaka", StartMs: 1000, Text: "第一句"})
	s.realtime.transcript.append(cs, realtimeTranscriptSegment{Username: "aki", StartMs: 2000, Text: "第二句"})
	s.realtime.transcript.append(cs, realtimeTranscriptSegment{Username: "aki", StartMs: 5000, Text: "   "})

	got, ok, complete := s.assembleRealtimeTranscript(context.Background(), cs)
	if !ok {
		t.Fatal("expected assembled transcript")
	}
	if !complete {
		t.Fatal("in-memory fallback should be complete in no-database mode")
	}

	want := "00:01 tanaka：第一句\n00:02 aki：第二句第三句"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}

	if got2, ok2, _ := s.assembleRealtimeTranscript(context.Background(), cs); !ok2 || got2 != want {
		t.Fatalf("expected stable retry, got %q ok=%v", got2, ok2)
	}

	if _, ok3, _ := s.assembleRealtimeTranscript(context.Background(), "nope"); ok3 {
		t.Fatal("unknown session should return false")
	}
}

func TestFormatRealtimeTranscriptOffset(t *testing.T) {
	tests := map[int64]string{
		-1:        "00:00",
		12_999:    "00:12",
		65_000:    "01:05",
		3_661_000: "01:01:01",
	}
	for startMs, want := range tests {
		if got := formatRealtimeTranscriptOffset(startMs); got != want {
			t.Errorf("formatRealtimeTranscriptOffset(%d) = %q, want %q", startMs, got, want)
		}
	}
}

func TestMergeTranscriptTurnsJoinsSameSpeakerRuns(t *testing.T) {
	rows := []struct {
		user           string
		start, end, at int64
		text           string
	}{
		{"zhouwen", 0, 5474, 6427, "在那片无尽的深渊，隐藏着各种离奇未知。"},
		{"kimura", 0, 1000, 6733, "都还没有。"},
		{"kimura", 1000, 3460, 7733, "在那边，五十八。"},
		{"kimura", 3460, 8920, 10193, "你说的啥呀？"},
		{"zhouwen", 5474, 11190, 11901, "古老甚至让人背脊发凉的生物，完全颠覆你认知的生存法则。"},
		{"zhouwen", 19465, 22110, 25892, "平均深度大约在三千米。"},
		{"zhouwen", 22110, 23560, 28537, "这里孕育了地。"},
		{"zhouwen", 23560, 25181, 29987, "球上超过八成的生命。"},
		{"zhouwen", 25181, 26888, 31608, "可叹的是，就。"},
		{"zhouwen", 26888, 28509, 33315, "这么一个庞大且生机。"},
		{"zhouwen", 28509, 33115, 34936, "勃勃的世界，真正被人类探查过的部分，却还不到百分之五。"},
		{"zhouwen", 33115, 34566, 39542, "那么今天，我将。"},
		{"zhouwen", 34566, 37296, 40993, "带你直面这份来自深海的神秘。"},
		{"zhouwen", 37296, 40111, 43723, "从海平面的浪涛之上开始，直。"},
		{"zhouwen", 40111, 41135, 46538, "直接潜入这片。"},
		{"zhouwen", 41135, 42926, 47562, "深邃的蓝色水域。"},
		{"kimura", 42280, 44170, 49013, "好，带我去看看。"},
		{"kimura", 44170, 46190, 50903, "好的，带我去看看。"},
	}
	segments := make([]realtimeTranscriptSegment, 0, len(rows))
	for _, r := range rows {
		segments = append(segments, realtimeTranscriptSegment{Username: r.user, StartMs: r.start, EndMs: r.end, CallOffsetMs: r.at, Text: r.text})
	}
	turns := mergeTranscriptTurns(segments)
	var got []string
	for _, turn := range turns {
		got = append(got, formatRealtimeTranscriptOffset(turn.CallOffsetMs)+" "+turn.Username)
	}

	want := []string{"00:06 zhouwen", "00:06 kimura", "00:11 zhouwen", "00:25 zhouwen", "00:49 kimura"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("turns = %v, want %v", got, want)
	}
	if !strings.HasPrefix(turns[3].Text, "平均深度") || !strings.HasSuffix(turns[3].Text, "深邃的蓝色水域。") {
		t.Fatalf("zhouwen monologue (11 segments) not merged: %q", turns[3].Text)
	}
	if turns[1].Text != "都还没有。在那边，五十八。你说的啥呀？" {
		t.Fatalf("kimura turn = %q", turns[1].Text)
	}
}

func TestMergeTranscriptTurnsKeepsGapsAndSpans(t *testing.T) {
	seg := func(at, dur int64, text string) realtimeTranscriptSegment {
		return realtimeTranscriptSegment{Username: "aki", StartMs: 0, EndMs: dur, CallOffsetMs: at, Text: text}
	}

	if n := len(mergeTranscriptTurns([]realtimeTranscriptSegment{seg(0, 1000, "a"), seg(4000, 1000, "b")})); n != 2 {
		t.Fatalf("gap 3s merged into %d turns, want 2", n)
	}

	var long []realtimeTranscriptSegment
	for at := int64(0); at < 90000; at += 5000 {
		long = append(long, seg(at, 5000, "x"))
	}
	if n := len(mergeTranscriptTurns(long)); n != 2 {
		t.Fatalf("90s monologue split into %d turns, want 2", n)
	}

	if got := joinTranscriptText("OK", "thanks"); got != "OK thanks" {
		t.Fatalf("latin join = %q", got)
	}
	if got := joinTranscriptText("好的。", "走吧"); got != "好的。走吧" {
		t.Fatalf("cjk join = %q", got)
	}
}
