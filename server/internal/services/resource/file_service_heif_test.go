package resource

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ftypBox(major string, compatible ...string) []byte {
	body := []byte(major)
	body = append(body, 0, 0, 0, 0)
	for _, brand := range compatible {
		body = append(body, []byte(brand)...)
	}
	size := 8 + len(body)
	box := []byte{byte(size >> 24), byte(size >> 16), byte(size >> 8), byte(size), 'f', 't', 'y', 'p'}
	box = append(box, body...)

	return append(box, 0, 0, 0, 0x22, 'm', 'e', 't', 'a')
}

func TestFileServiceLooksLikeHEIF(t *testing.T) {
	cases := []struct {
		name string
		body []byte
		want bool
	}{
		{"iPhone HEIC", ftypBox("heic", "mif1", "heic"), true},
		{"mif1 major with heic compatible", ftypBox("mif1", "heic"), true},
		{"HEIF sequence", ftypBox("msf1", "hevc"), true},
		{"MP4 video", ftypBox("isom", "isom", "iso2", "mp41"), false},
		{"QuickTime video", ftypBox("qt  ", "qt  "), false},
		{"JPEG", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1}, false},
		{"too short", []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, false},

		{"minor_version is not a brand", append([]byte{0, 0, 0, 0x14, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 'h', 'e', 'i', 'c', 'm', 'p', '4', '1'}, 0, 0, 0, 0), false},
	}
	for _, tc := range cases {
		if got := fileServiceLooksLikeHEIF(tc.body); got != tc.want {
			t.Errorf("%s: fileServiceLooksLikeHEIF = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFileServiceHEIFMimeGetsPreview(t *testing.T) {
	for _, mime := range []string{"image/heic", "IMAGE/HEIF", " image/heic-sequence "} {
		if !fileServiceSupportsPreview(mime) {
			t.Errorf("%q should support preview", mime)
		}
	}
	public := publicFileServiceRecord(FileServiceRecord{FileID: "fil_x", MimeType: "image/heic"})
	if !public.HasPreviewImage || public.ThumbnailMimeType != "image/jpeg" {
		t.Fatalf("HEIC record should advertise a JPEG thumbnail, got %+v", public)
	}
}

func TestFileServiceHEIFPreviewDecodesThroughFFmpeg(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png fixture: %v", err)
	}
	decodedJPG, err := fileServiceImageToJPEGPreview(png)
	if err != nil {
		t.Fatalf("make jpeg fixture: %v", err)
	}
	binDir := t.TempDir()
	fixture := filepath.Join(binDir, "decoded.jpg")
	if err := os.WriteFile(fixture, decodedJPG, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	argsLog := filepath.Join(binDir, "args.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_FFMPEG_ARGS\"\nlast=\"\"\nfor arg in \"$@\"; do last=\"$arg\"; done\n[ -n \"$FAKE_FFMPEG_FAIL\" ] && { echo 'Invalid data found when processing input' >&2; exit 1; }\ncp \"$FAKE_FFMPEG_OUT\" \"$last\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("FAKE_FFMPEG_OUT", fixture)
	t.Setenv("FAKE_FFMPEG_ARGS", argsLog)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	heic := ftypBox("heic", "mif1", "heic")
	jpg, err := convertHEIFToJPEG(context.Background(), heic)
	if err != nil {
		t.Fatalf("convertHEIFToJPEG: %v", err)
	}
	if _, err := fileServiceImageToJPEGPreview(jpg); err != nil {
		t.Fatalf("converted output should be decodable: %v", err)
	}
	args, _ := os.ReadFile(argsLog)

	if strings.Contains(string(args), "\n-vf\n") || strings.Contains(string(args), "-filter:v") {
		t.Fatalf("ffmpeg must not get a simple filter for HEIF input, args:\n%s", args)
	}
	if !strings.Contains(string(args), "\n-frames:v\n1\n") {
		t.Fatalf("ffmpeg should decode exactly one frame, args:\n%s", args)
	}

	t.Setenv("FAKE_FFMPEG_FAIL", "1")
	if _, err := convertHEIFToJPEG(context.Background(), heic); err == nil || !strings.Contains(err.Error(), "heif decode failed") {
		t.Fatalf("ffmpeg failure should surface, got %v", err)
	}
}
