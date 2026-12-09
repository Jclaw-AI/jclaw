package httpserve

import (
	"mime"
	"testing"
)

func TestContentDispositionEncodesNonASCII(t *testing.T) {
	got := ContentDisposition("attachment", "見積書_テスト\"資料\".pdf")
	want := `attachment; filename="___________.pdf"; filename*=UTF-8''%E8%A6%8B%E7%A9%8D%E6%9B%B8_%E3%83%86%E3%82%B9%E3%83%88%22%E8%B3%87%E6%96%99%22.pdf`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	for i := 0; i < len(got); i++ {
		if got[i] >= 0x80 {
			t.Fatalf("header must be pure ASCII: %q", got)
		}
	}

	disposition, params, err := mime.ParseMediaType(got)
	if err != nil || disposition != "attachment" || params["filename"] != "見積書_テスト\"資料\".pdf" {
		t.Fatalf("parse: %v %q %+v", err, disposition, params)
	}
}

func TestContentDispositionASCIIAndEmpty(t *testing.T) {
	if got := ContentDisposition("inline", "report 2026.csv"); got != `inline; filename="report 2026.csv"; filename*=UTF-8''report%202026.csv` {
		t.Fatalf("ascii: %s", got)
	}
	if got := ContentDisposition("", "a\r\nb.txt"); got != `attachment; filename="ab.txt"; filename*=UTF-8''ab.txt` {
		t.Fatalf("control chars: %s", got)
	}
	if got := ContentDisposition("inline", "  "); got != "inline" {
		t.Fatalf("empty: %s", got)
	}
}
