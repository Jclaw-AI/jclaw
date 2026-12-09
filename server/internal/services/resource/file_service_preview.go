package resource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	fileServicePreviewMaxSide      = 640
	fileServicePreviewJPEGQuality  = 82
	fileServicePreviewMaxInputByte = 80 << 20
)

func fileServiceSupportsPreview(mimeType string) bool {
	return fileServiceSupportsImagePreview(mimeType) || fileServiceSupportsVideoPreview(mimeType)
}

func fileServiceSupportsImagePreview(mimeType string) bool {
	mime := strings.ToLower(strings.TrimSpace(mimeType))
	return mime == "image/jpeg" ||
		mime == "image/jpg" ||
		mime == "image/png" ||
		mime == "image/gif" ||
		fileServiceIsHEIFMime(mime)
}

func fileServiceIsHEIFMime(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/heic", "image/heif", "image/heic-sequence", "image/heif-sequence":
		return true
	}
	return false
}

func fileServiceLooksLikeHEIF(body []byte) bool {
	if len(body) < 16 || string(body[4:8]) != "ftyp" {
		return false
	}
	boxSize := int(body[0])<<24 | int(body[1])<<16 | int(body[2])<<8 | int(body[3])
	if boxSize < 16 || boxSize > len(body) {
		boxSize = min(len(body), 64)
	}
	brands := body[8:boxSize]
	for i := 0; i+4 <= len(brands); i += 4 {
		if i == 4 {
			continue
		}
		switch string(brands[i : i+4]) {
		case "heic", "heix", "heim", "heis", "hevc", "hevx", "hevm", "hevs", "mif1", "msf1":
			return true
		}
	}
	return false
}

func fileServiceSupportsVideoPreview(mimeType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "video/")
}

func normalizeFileServicePreviewVariant(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "thumbnail", "thumb", "preview", "poster":
		return "thumbnail", nil
	default:
		return "", fmt.Errorf("unsupported file variant %q", raw)
	}
}

func buildFileServicePreviewObjectKey(blob FileServiceBlob) string {
	return blob.ObjectKey + ".thumbnail.jpg"
}

func fileServicePreviewFilename(file FileServiceRecord) string {
	base := strings.TrimSpace(file.Filename)
	ext := filepath.Ext(base)
	if ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = file.FileID
	}
	return normalizeFileServiceName(base+"-thumbnail.jpg", "thumbnail.jpg")
}

func (s *Service) ensureFileServicePreview(
	ctx context.Context,
	file FileServiceRecord,
	blob FileServiceBlob,
) (FileServiceBlob, bool, error) {
	if !fileServiceSupportsPreview(file.MimeType) {
		return FileServiceBlob{}, false, nil
	}
	key := buildFileServicePreviewObjectKey(blob)
	if meta, err := s.signer.HeadObject(ctx, blob.Bucket, key); err == nil {
		return FileServiceBlob{
			BlobHash:        file.FileID + ":thumbnail",
			StorageProvider: blob.StorageProvider,
			Bucket:          blob.Bucket,
			ObjectKey:       key,
			ETag:            meta.ETag,
			SizeBytes:       meta.SizeBytes,
			MimeType:        firstString(meta.MimeType, "image/jpeg"),
			CreatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		}, true, nil
	}

	var preview []byte
	var err error
	if fileServiceSupportsImagePreview(file.MimeType) {
		preview, err = s.generateFileServiceImagePreview(ctx, file, blob)
	} else {
		preview, err = s.generateFileServiceVideoPreview(ctx, file, blob)
	}
	if err != nil {
		return FileServiceBlob{}, false, err
	}
	if len(preview) == 0 {
		return FileServiceBlob{}, false, nil
	}
	if err := s.putFileServicePreviewObject(ctx, blob.Bucket, key, preview); err != nil {
		return FileServiceBlob{}, false, err
	}
	return FileServiceBlob{
		BlobHash:        file.FileID + ":thumbnail",
		StorageProvider: blob.StorageProvider,
		Bucket:          blob.Bucket,
		ObjectKey:       key,
		SizeBytes:       int64(len(preview)),
		MimeType:        "image/jpeg",
		CreatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}, true, nil
}

func (s *Service) generateFileServiceImagePreview(
	ctx context.Context,
	file FileServiceRecord,
	blob FileServiceBlob,
) ([]byte, error) {
	signed, err := s.signer.PresignGet(ctx, FileServiceSignInput{
		Bucket:    blob.Bucket,
		Key:       blob.ObjectKey,
		ExpiresIn: 300,
		Filename:  file.Filename,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed.URL, nil)
	if err != nil {
		return nil, err
	}
	res, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil, fmt.Errorf("preview source status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, fileServicePreviewMaxInputByte+1))
	if err != nil {
		return nil, err
	}
	if len(body) > fileServicePreviewMaxInputByte {
		return nil, errors.New("preview source too large")
	}
	if fileServiceLooksLikeHEIF(body) {
		body, err = convertHEIFToJPEG(ctx, body)
		if err != nil {
			return nil, err
		}
	}
	return fileServiceImageToJPEGPreview(body)
}

func convertHEIFToJPEG(ctx context.Context, body []byte) ([]byte, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "jclaw-heif-preview-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	inPath := filepath.Join(dir, "source.heic")
	outPath := filepath.Join(dir, "decoded.jpg")
	if err := os.WriteFile(inPath, body, 0o600); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(
		runCtx,
		ffmpegPath,
		"-y",
		"-nostdin",
		"-hide_banner",
		"-loglevel",
		"error",
		"-i",
		inPath,
		"-frames:v",
		"1",
		"-q:v",
		"3",
		"-f",
		"image2",
		outPath,
	)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		return nil, fmt.Errorf("ffmpeg heif decode failed: %v %s", runErr, strings.TrimSpace(string(out)))
	}
	decoded, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if len(decoded) == 0 {
		return nil, errors.New("ffmpeg heif decode is empty")
	}
	return decoded, nil
}

func (s *Service) generateFileServiceVideoPreview(
	ctx context.Context,
	file FileServiceRecord,
	blob FileServiceBlob,
) ([]byte, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	signed, err := s.signer.PresignGet(ctx, FileServiceSignInput{
		Bucket:    blob.Bucket,
		Key:       blob.ObjectKey,
		ExpiresIn: 300,
		Filename:  file.Filename,
	})
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "jclaw-video-preview-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	outPath := filepath.Join(dir, "poster.jpg")
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var lastErr error
	for _, seek := range []string{"00:00:01", "00:00:00"} {
		cmd := exec.CommandContext(
			runCtx,
			ffmpegPath,
			"-y",
			"-nostdin",
			"-hide_banner",
			"-loglevel",
			"error",
			"-ss",
			seek,
			"-i",
			signed.URL,
			"-frames:v",
			"1",
			"-f",
			"image2",
			outPath,
		)
		if out, runErr := cmd.CombinedOutput(); runErr == nil {
			lastErr = nil
			break
		} else {
			lastErr = fmt.Errorf("seek %s: %v %s", seek, runErr, strings.TrimSpace(string(out)))
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("ffmpeg poster failed: %w", lastErr)
	}
	body, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, errors.New("ffmpeg poster is empty")
	}
	if len(body) > fileServicePreviewMaxInputByte {
		return nil, errors.New("ffmpeg poster too large")
	}
	return fileServiceImageToJPEGPreview(body)
}

func (s *Service) putFileServicePreviewObject(
	ctx context.Context,
	bucket string,
	key string,
	body []byte,
) error {
	upload, err := s.signer.PresignPut(ctx, FileServiceSignInput{
		Bucket:    bucket,
		Key:       key,
		MimeType:  "image/jpeg",
		ExpiresIn: 300,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "image/jpeg")
	res, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("preview upload status %d", res.StatusCode)
	}
	return nil
}

func fileServiceImageToJPEGPreview(body []byte) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	thumb := resizeImageOverWhite(src, fileServicePreviewMaxSide)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, thumb, &jpeg.Options{Quality: fileServicePreviewJPEGQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func resizeImageOverWhite(src image.Image, maxSide int) *image.RGBA {
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if maxSide <= 0 {
		maxSide = fileServicePreviewMaxSide
	}
	dstW, dstH := srcW, srcH
	if srcW > maxSide || srcH > maxSide {
		if srcW >= srcH {
			dstW = maxSide
			dstH = max(1, srcH*maxSide/srcW)
		} else {
			dstH = maxSide
			dstW = max(1, srcW*maxSide/srcH)
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		srcY := bounds.Min.Y + y*srcH/dstH
		for x := 0; x < dstW; x++ {
			srcX := bounds.Min.X + x*srcW/dstW
			dst.SetRGBA(x, y, colorOverWhite(src.At(srcX, srcY)))
		}
	}
	return dst
}

func colorOverWhite(c color.Color) color.RGBA {
	r, g, b, a := c.RGBA()
	if a >= 0xffff {
		return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 0xff}
	}
	return color.RGBA{
		R: uint8((r + 0xffff - a) >> 8),
		G: uint8((g + 0xffff - a) >> 8),
		B: uint8((b + 0xffff - a) >> 8),
		A: 0xff,
	}
}
