package resource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileServiceStorageSmoke(t *testing.T) {
	if os.Getenv("JCLAW_STORAGE_SMOKE") != "1" {
		t.Skip("set JCLAW_STORAGE_SMOKE=1 with a SeaweedFS endpoint (see scripts/storage-smoke.sh)")
	}

	cfg := ConfigFromEnv()

	cfg.DatabaseURL = ""
	cfg.FileDatabaseURL = ""
	cfg.FileRecordsFile = filepath.Join(t.TempDir(), "file-service-records.json")
	cfg.ResourcesFile = filepath.Join(t.TempDir(), "resources.json")
	cfg.SystemDocsFile = filepath.Join(t.TempDir(), "system-docs.json")

	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("build resource service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ts := httptest.NewServer(svc.Routes())
	t.Cleanup(ts.Close)

	c := &smokeClient{t: t, base: ts.URL, token: cfg.FileServiceToken, actor: "storage-smoke"}
	content := []byte(fmt.Sprintf("jclaw unified storage smoke %d", time.Now().UnixNano()))
	sum := sha256.Sum256(content)
	hexSum := hex.EncodeToString(sum[:])

	id1 := c.uploadCommit(content, "smoke-one.txt", hexSum)
	got := c.download(id1)
	if !bytes.Equal(got, content) {
		t.Fatalf("downloaded bytes mismatch: got %q want %q", got, content)
	}

	id2 := c.uploadCommit(content, "smoke-two.txt", hexSum)
	if got2 := c.download(id2); !bytes.Equal(got2, content) {
		t.Fatalf("second download bytes mismatch")
	}

	ctx := context.Background()
	f1, ok1, err1 := svc.files.GetFile(ctx, id1)
	f2, ok2, err2 := svc.files.GetFile(ctx, id2)
	if err1 != nil || err2 != nil || !ok1 || !ok2 {
		t.Fatalf("get committed files: err1=%v ok1=%v err2=%v ok2=%v", err1, ok1, err2, ok2)
	}
	if f1.BlobHash != hexSum || f2.BlobHash != hexSum {
		t.Fatalf("blob_hash mismatch: f1=%q f2=%q want %q", f1.BlobHash, f2.BlobHash, hexSum)
	}
	if f1.BlobHash != f2.BlobHash {
		t.Fatalf("dedup failed: distinct blob_hash for identical content")
	}
	if _, found, err := svc.files.GetBlob(ctx, hexSum); err != nil || !found {
		t.Fatalf("shared blob not found after dedup: found=%v err=%v", found, err)
	}

	multipartContent := bytes.Repeat([]byte("jclaw-multipart-smoke-"), 500000)
	multipartSum := sha256.Sum256(multipartContent)
	multipartSHA := hex.EncodeToString(multipartSum[:])
	multipartID := c.multipartUploadCommit(multipartContent, "multipart-smoke.bin", multipartSHA)
	if got := c.download(multipartID); !bytes.Equal(got, multipartContent) {
		t.Fatalf("multipart downloaded bytes mismatch")
	}

	t.Logf("storage smoke OK: file_id=%s/%s multipart=%s blob=%s size=%d", id1, id2, multipartID, hexSum, len(content))
}

type smokeClient struct {
	t     *testing.T
	base  string
	token string
	actor string
}

func (c *smokeClient) do(method, path string, body any) map[string]any {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		c.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	req.Header.Set("X-JClaw-Service-Token", c.token)
	req.Header.Set("X-JClaw-Actor", c.actor)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	raw, _ := io.ReadAll(resp.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("%s %s -> %d: %s", method, path, resp.StatusCode, string(raw))
	}
	return out
}

func (c *smokeClient) uploadCommit(content []byte, filename, sha256hex string) string {
	c.t.Helper()
	pres := c.do(http.MethodPost, "/v1/files/presign-upload", map[string]any{
		"filename":   filename,
		"mime_type":  "text/plain",
		"size_bytes": len(content),
		"scope_type": "private",
	})
	fileID, _ := pres["file_id"].(string)
	upload, _ := pres["upload"].(map[string]any)
	url, _ := upload["url"].(string)
	if fileID == "" || url == "" {
		c.t.Fatalf("bad presign-upload response: %v", pres)
	}

	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(content))
	if err != nil {
		c.t.Fatalf("new PUT: %v", err)
	}
	if headers, ok := upload["headers"].(map[string]any); ok {
		for k, v := range headers {
			if s, ok := v.(string); ok {
				req.Header.Set(k, s)
			}
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("PUT object: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		c.t.Fatalf("PUT object -> %d: %s", resp.StatusCode, string(raw))
	}

	c.do(http.MethodPost, "/v1/files/"+fileID+"/commit", map[string]any{
		"sha256":     sha256hex,
		"size_bytes": len(content),
	})
	return fileID
}

func (c *smokeClient) multipartUploadCommit(content []byte, filename, sha256hex string) string {
	c.t.Helper()
	contract := c.do(http.MethodPost, "/v1/files/multipart/initiate", map[string]any{
		"filename": filename, "mime_type": "application/octet-stream", "size_bytes": len(content),
		"scope_type": "private", "source_module": "storage-smoke", "part_size_bytes": fileServiceMultipartPartSize,
	})
	fileID, _ := contract["file_id"].(string)
	uploadID, _ := contract["upload_id"].(string)
	partContracts, _ := contract["parts"].([]any)
	if fileID == "" || uploadID == "" || len(partContracts) == 0 {
		c.t.Fatalf("bad multipart initiate response: %v", contract)
	}
	completedParts := make([]map[string]any, 0, len(partContracts))
	for index, raw := range partContracts {
		part, _ := raw.(map[string]any)
		upload, _ := part["upload"].(map[string]any)
		target, _ := upload["url"].(string)
		partNumber := int(int64FromAny(part["part_number"], 0))
		start := index * int(fileServiceMultipartPartSize)
		end := start + int(fileServiceMultipartPartSize)
		if end > len(content) {
			end = len(content)
		}
		req, err := http.NewRequest(http.MethodPut, target, bytes.NewReader(content[start:end]))
		if err != nil {
			c.t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			c.t.Fatalf("multipart PUT part %d: %v", partNumber, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		etag := strings.Trim(resp.Header.Get("ETag"), `"`)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || etag == "" {
			c.t.Fatalf("multipart PUT part %d -> %d etag=%q", partNumber, resp.StatusCode, etag)
		}
		completedParts = append(completedParts, map[string]any{"part_number": partNumber, "etag": etag})
	}
	c.do(http.MethodPost, "/v1/files/"+fileID+"/multipart/complete", map[string]any{"upload_id": uploadID, "parts": completedParts})
	c.do(http.MethodPost, "/v1/files/"+fileID+"/commit", map[string]any{"sha256": sha256hex, "size_bytes": len(content)})
	return fileID
}

func (c *smokeClient) download(fileID string) []byte {
	c.t.Helper()
	res := c.do(http.MethodGet, "/v1/files/"+fileID+"/presign-download", nil)
	dl, _ := res["download"].(map[string]any)
	url, _ := dl["url"].(string)
	if url == "" {
		c.t.Fatalf("bad presign-download response: %v", res)
	}
	resp, err := http.Get(url)
	if err != nil {
		c.t.Fatalf("GET object: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("GET object -> %d: %s", resp.StatusCode, string(raw))
	}
	return raw
}
