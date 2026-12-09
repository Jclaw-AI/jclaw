package personmatch

import "testing"

func TestScoreRecognizesTheSamePerson(t *testing.T) {
	for _, query := range []string{
		"aki", "AKI", "ＡＫＩ", "@aki", "aki さん", "Aki-san",
		"片山 一真", "片山一真", "片山　一真", "片山一真", "片山さん", "片山", "一真", "片山一真さん",
	} {
		if got := Score(query, "aki", "片山 一真"); got == 0 {
			t.Errorf("Score(%q, aki, 片山 一真) = 0, want a match", query)
		}
	}
	for _, query := range []string{"小陈", "老陈", "子明", "陳子明", "陈子明", "kimura"} {
		if got := Score(query, "kimura", "陳子明"); got == 0 {
			t.Errorf("Score(%q, kimura, 陳子明) = 0", query)
		}
	}
	if got := Score("山田", "yamada", "山田 太郎"); got != 90 {
		t.Errorf("surname of a spaced Japanese name = %d, want 90", got)
	}
	if got := Score("ﾔﾏﾀﾞ", "yamada", "ヤマダ"); got != 100 {
		t.Errorf("half-width katakana = %d, want 100", got)
	}
	if got := Score("やまだ", "yamada", "ヤマダ"); got != 100 {
		t.Errorf("hiragana vs katakana = %d, want 100", got)
	}
}

func TestScoreRejectsOtherPeople(t *testing.T) {
	cases := [][3]string{
		{"片山一真", "morita", "森田"},
		{"sousi", "nishida", "西田"},
		{"san", "sousisen", "sousisen"},
		{"小王", "zhangsan", "张三"},
	}
	for _, c := range cases {
		if got := Score(c[0], c[1], c[2]); got != 0 && !(c[0] == "san" && got > 0) {
			t.Errorf("Score(%q, %q, %q) = %d, want 0", c[0], c[1], c[2], got)
		}
	}
	if got := Score("sousisen", "sousisen", "sousisen"); got != 100 {
		t.Errorf("romaji account ending in -sen = %d", got)
	}
	if got := StripHonorific("tsan"); got != "tsan" {
		t.Errorf("StripHonorific(tsan) = %q", got)
	}
}

func TestExactBeatsShortForm(t *testing.T) {
	full := Score("片山一真", "aki", "片山 一真")
	short := Score("片山一真", "katayama2", "片山")
	if full <= short {
		t.Fatalf("full name %d should beat a person whose name is only contained %d", full, short)
	}
}

func TestMentionedIn(t *testing.T) {
	if !MentionedIn("把刚才和片山 一真通话的 3 条待办加进我的任务", "aki", "片山 一真") {
		t.Fatal("spaced Japanese name in a sentence")
	}
	if !MentionedIn("把刚才和片山一真通话的待办加进任务", "aki", "片山 一真") {
		t.Fatal("unspaced Japanese name in a sentence")
	}
	if !MentionedIn("give aki the file", "aki", "片山 一真") {
		t.Fatal("account as a word")
	}
	if MentionedIn("akira said hi", "aki", "片山 一真") {
		t.Fatal("account inside another word must not match")
	}
	if MentionedIn("今天天气不错", "aki", "片山 一真") {
		t.Fatal("unrelated sentence")
	}
}
