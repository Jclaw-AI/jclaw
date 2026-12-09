package resource

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestManifest(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	m := svc.Manifest()
	if m.ID != "jclaw-resource" {
		t.Fatalf("manifest ID = %q, want jclaw-resource", m.ID)
	}
	if len(m.Menus) == 0 {
		t.Fatal("manifest menus are empty")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate() returned error: %v", err)
	}
}

func TestCompatStatus(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/resource/compat", nil)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "go-resource-owned") {
		t.Fatalf("body = %q, want go-resource-owned", res.Body.String())
	}
}

func TestProductionRuntimeConfigValidation(t *testing.T) {
	cfg := validProductionResourceRuntimeConfig(t)
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for valid production config: %v", err)
	}

	fileDBConfig := cfg
	fileDBConfig.FileDatabaseURL = "postgres://jclaw:secret@127.0.0.1:5432/jclaw_files?sslmode=disable"
	fileDBConfig.FileRecordsFile = ""
	if err := fileDBConfig.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for file DB config: %v", err)
	}

	cases := []struct {
		name       string
		mutate     func(*Config)
		wantReason string
	}{
		{
			name:       "missing session secret",
			mutate:     func(c *Config) { c.SessionSecret = "" },
			wantReason: "session_secret_required",
		},
		{
			name:       "missing main database",
			mutate:     func(c *Config) { c.DatabaseURL = "" },
			wantReason: "database_url_required",
		},
		{
			name:       "missing file service token",
			mutate:     func(c *Config) { c.FileServiceToken = "" },
			wantReason: "file_service_token_required",
		},
		{
			name:       "missing resource credential key",
			mutate:     func(c *Config) { c.ResourceCredentialKey = "" },
			wantReason: "resource_credential_key_required",
		},
		{
			name:       "invalid resource credential key",
			mutate:     func(c *Config) { c.ResourceCredentialKey = "short" },
			wantReason: "resource_credential_key_invalid",
		},
		{
			name:       "invalid s3 endpoint",
			mutate:     func(c *Config) { c.FileS3Endpoint = "://bad-url" },
			wantReason: "file_s3_endpoint_invalid",
		},
		{
			name:       "missing file metadata store",
			mutate:     func(c *Config) { c.FileDatabaseURL = ""; c.FileRecordsFile = "" },
			wantReason: "file_records_file_required",
		},
		{
			name:       "missing library directory",
			mutate:     func(c *Config) { c.LibraryDir = "" },
			wantReason: "library_dir_required",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			candidate := cfg
			tt.mutate(&candidate)
			err := candidate.ValidateRuntimeConfig()
			if err == nil {
				t.Fatal("ValidateRuntimeConfig() returned nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantReason) {
				t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, tt.wantReason)
			}
		})
	}
}

func TestDevelopmentRuntimeConfigKeepsLooseDefaults(t *testing.T) {
	if err := (Config{Environment: "dev"}).ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error in dev mode: %v", err)
	}
	if _, err := New(Config{Environment: "dev"}); err != nil {
		t.Fatalf("New() returned error in dev mode: %v", err)
	}
}

func TestFileServiceOSSObjectPrefixAndProvider(t *testing.T) {
	svc, err := New(Config{
		FileS3ObjectPrefix:  "/files/",
		FileStorageProvider: "aliyun-oss",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	file := FileServiceRecord{
		FileID:       "fil_oss_prefix",
		Filename:     "contract.pdf",
		SourceModule: "chat",
		CreatedAt:    "2026-08-19T00:00:00Z",
	}
	if got, want := svc.fileServiceObjectKey(file), "files/org/default/chat/2026/08/fil_oss_prefix/contract.pdf"; got != want {
		t.Fatalf("fileServiceObjectKey() = %q, want %q", got, want)
	}
	if got := svc.fileServiceStorageProvider(); got != "aliyun-oss" {
		t.Fatalf("fileServiceStorageProvider() = %q, want aliyun-oss", got)
	}
}

func TestProductionRuntimeRejectsUnsafeFileServiceObjectPrefixAndProvider(t *testing.T) {
	cases := []struct {
		name       string
		prefix     string
		provider   string
		wantReason string
	}{
		{name: "parent traversal", prefix: "../files", provider: "aliyun-oss", wantReason: "file_s3_object_prefix_invalid"},
		{name: "ambiguous separators", prefix: "files//private", provider: "aliyun-oss", wantReason: "file_s3_object_prefix_invalid"},
		{name: "invalid provider", prefix: "files", provider: "Aliyun OSS", wantReason: "file_storage_provider_invalid"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProductionResourceRuntimeConfig(t)
			cfg.FileS3ObjectPrefix = tt.prefix
			cfg.FileStorageProvider = tt.provider
			err := cfg.ValidateRuntimeConfig()
			if err == nil || !strings.Contains(err.Error(), tt.wantReason) {
				t.Fatalf("ValidateRuntimeConfig() error = %v, want %s", err, tt.wantReason)
			}
		})
	}
}

func TestVirtualHostedSigV4URL(t *testing.T) {
	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint:        "https://s3.storage.example.com",
		Region:          "ap-northeast-1",
		Bucket:          "jclaw-files",
		AccessKeyID:     "test-access-key",
		SecretAccessKey: "test-secret-key",
		ForcePathStyle:  false,
	})
	signed, err := signer.PresignPut(context.Background(), FileServiceSignInput{
		Key:       "files/org/default/chat/2026/08/fil_1/contract.pdf",
		ExpiresIn: 300,
		Headers: map[string]string{
			"Content-Type":           "application/pdf",
			"x-oss-forbid-overwrite": "true",
		},
	})
	if err != nil {
		t.Fatalf("PresignPut() error = %v", err)
	}
	req, err := http.NewRequest(http.MethodPut, signed.URL, nil)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	if got, want := req.URL.Host, "jclaw-files.s3.storage.example.com"; got != want {
		t.Fatalf("signed host = %q, want %q", got, want)
	}
	if got, want := req.URL.Path, "/files/org/default/chat/2026/08/fil_1/contract.pdf"; got != want {
		t.Fatalf("signed path = %q, want %q", got, want)
	}
	if got := req.URL.Query().Get("X-Amz-Credential"); !strings.Contains(got, "/ap-northeast-1/s3/aws4_request") {
		t.Fatalf("X-Amz-Credential = %q, want OSS region scope", got)
	}
	if req.URL.Query().Get("X-Amz-Signature") == "" {
		t.Fatal("signed URL is missing X-Amz-Signature")
	}
	if got := req.URL.Query().Get("X-Amz-SignedHeaders"); got != "content-type;host;x-oss-forbid-overwrite" {
		t.Fatalf("X-Amz-SignedHeaders = %q", got)
	}
	if signed.Headers["Content-Type"] != "application/pdf" || signed.Headers["x-oss-forbid-overwrite"] != "true" {
		t.Fatalf("signed upload headers = %#v", signed.Headers)
	}
}

func TestAliyunOSSCustomCNAMEPreservesBucketHostAndSignsRange(t *testing.T) {
	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint:                   "https://downloads.example.com",
		Region:                     "ap-northeast-1",
		Bucket:                     "jclaw-files",
		AccessKeyID:                "test-access-key",
		SecretAccessKey:            "test-secret-key",
		EndpointHostIncludesBucket: true,
	})
	signed, err := signer.PresignGet(context.Background(), FileServiceSignInput{
		Key:       "business-media/releases/JClawWork-android-1.2.97.apk",
		ExpiresIn: 300,
		Headers:   map[string]string{"Range": "bytes=0-0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := u.Host, "downloads.example.com"; got != want {
		t.Fatalf("signed host=%q want=%q", got, want)
	}
	if got, want := u.Path, "/business-media/releases/JClawWork-android-1.2.97.apk"; got != want {
		t.Fatalf("signed path=%q want=%q", got, want)
	}
	if strings.Contains(u.Host, "jclaw-files.") || strings.Contains(u.Path, "/jclaw-files/") {
		t.Fatalf("bucket was duplicated in custom endpoint URL: host=%q path=%q", u.Host, u.Path)
	}
	if got := u.Query().Get("X-Amz-SignedHeaders"); got != "host;range" {
		t.Fatalf("signed headers=%q", got)
	}
	if got := signed.Headers["Range"]; got != "bytes=0-0" {
		t.Fatalf("returned range=%q", got)
	}
	if got := u.Query().Get("X-Amz-Credential"); !strings.Contains(got, "/ap-northeast-1/s3/aws4_request") {
		t.Fatalf("credential scope=%q", got)
	}
}

func TestS3SignerRejectsAmbiguousBucketPlacement(t *testing.T) {
	for _, config := range []S3FileServiceConfig{
		{Endpoint: "http://downloads.example.com", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com:443", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://user@downloads.example.com", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com/", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com/prefix", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com?query=value", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com#fragment", Bucket: "jclaw-files", EndpointHostIncludesBucket: true},
		{Endpoint: "https://downloads.example.com", Bucket: "jclaw-files", ForcePathStyle: true, EndpointHostIncludesBucket: true},
	} {
		signer := NewS3FileServiceSigner(config)
		if _, err := signer.PresignGet(context.Background(), FileServiceSignInput{Key: "installer.apk"}); err == nil {
			t.Fatalf("ambiguous endpoint bucket placement was accepted: %+v", config)
		}
	}
}

func TestS3SignerRejectsBucketOverrideForBucketBoundEndpoint(t *testing.T) {
	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint:                   "https://downloads.example.com",
		Bucket:                     "jclaw-files",
		EndpointHostIncludesBucket: true,
	})
	if _, err := signer.PresignGet(context.Background(), FileServiceSignInput{Bucket: "other-bucket", Key: "installer.apk"}); err == nil {
		t.Fatal("bucket-bound endpoint accepted an input bucket override")
	}
}

func TestPresignGETBindsExactRangeHeader(t *testing.T) {
	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint:        "https://s3.storage.example.com",
		Region:          "ap-northeast-1",
		Bucket:          "jclaw-files",
		AccessKeyID:     "test-access-key",
		SecretAccessKey: "test-secret-key",
	})
	signed, err := signer.PresignGet(context.Background(), FileServiceSignInput{
		Key:       "business-media/releases/installer.dmg",
		ExpiresIn: 300,
		Headers:   map[string]string{"Range": "bytes=1048576-2097151"},
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("X-Amz-SignedHeaders"); got != "host;range" {
		t.Fatalf("signed headers=%q", got)
	}
	if got := signed.Headers["Range"]; got != "bytes=1048576-2097151" {
		t.Fatalf("returned range=%q", got)
	}

	tampered, err := signer.PresignGet(context.Background(), FileServiceSignInput{
		Key: "business-media/releases/installer.dmg", ExpiresIn: 300,
		Headers: map[string]string{"Range": "bytes=0-0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	withoutRange, err := signer.PresignGet(context.Background(), FileServiceSignInput{
		Key: "business-media/releases/installer.dmg", ExpiresIn: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	tamperedURL, _ := url.Parse(tampered.URL)
	withoutRangeURL, _ := url.Parse(withoutRange.URL)
	wantSignature := u.Query().Get("X-Amz-Signature")
	if tamperedURL.Query().Get("X-Amz-Signature") == wantSignature {
		t.Fatal("changing a required Range header did not change the signature")
	}
	if withoutRangeURL.Query().Get("X-Amz-Signature") == wantSignature {
		t.Fatal("omitting a required Range header did not change the signature")
	}
	if got := withoutRangeURL.Query().Get("X-Amz-SignedHeaders"); got != "host" {
		t.Fatalf("unsigned range request headers=%q", got)
	}
	if len(withoutRange.Headers) != 0 {
		t.Fatalf("unexpected no-range headers=%#v", withoutRange.Headers)
	}
}

func TestConfigFromEnvDefaultsToDevelopmentRuntime(t *testing.T) {
	clearResourceRuntimeEnv(t)

	cfg := ConfigFromEnv()
	if cfg.Environment != "development" {
		t.Fatalf("ConfigFromEnv().Environment = %q, want development", cfg.Environment)
	}
	if cfg.FileServiceToken != "dev-file-service-token" {
		t.Fatalf("ConfigFromEnv().FileServiceToken = %q, want dev fallback", cfg.FileServiceToken)
	}
	if cfg.FileRecordsFile == "" || cfg.FileS3Endpoint == "" || cfg.FileS3Bucket == "" {
		t.Fatalf("ConfigFromEnv() development fallbacks missing: %#v", cfg)
	}
	if err := cfg.ValidateRuntimeConfig(); err != nil {
		t.Fatalf("ValidateRuntimeConfig() returned error for default development runtime: %v", err)
	}
}

func TestConfigFromEnvUsesExplicitProductionRuntime(t *testing.T) {
	clearResourceRuntimeEnv(t)
	t.Setenv("JCLAW_ENV", "production")

	cfg := ConfigFromEnv()
	if cfg.Environment != "production" {
		t.Fatalf("ConfigFromEnv().Environment = %q, want production", cfg.Environment)
	}
	if cfg.FileServiceToken != "" || cfg.FileRecordsFile != "" || cfg.FileS3Endpoint != "" || cfg.LibraryDir != "" {
		t.Fatalf("ConfigFromEnv() strict runtime should not use dev fallbacks: %#v", cfg)
	}
	err := cfg.ValidateRuntimeConfig()
	if err == nil {
		t.Fatal("ValidateRuntimeConfig() returned nil, want production runtime config failure")
	}
	for _, want := range []string{
		"session_secret_required",
		"database_url_required",
		"file_service_token_required",
		"resource_credential_key_required",
		"file_s3_endpoint_invalid",
		"file_records_file_required",
		"library_dir_required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want reason %q", err.Error(), want)
		}
	}
}

func TestNewFailsFastInProductionWhenRuntimeConfigMissing(t *testing.T) {
	_, err := New(Config{Environment: "production"})
	if err == nil {
		t.Fatal("New() returned nil error, want production runtime config failure")
	}
	if !strings.Contains(err.Error(), "session_secret_required") ||
		!strings.Contains(err.Error(), "database_url_required") ||
		!strings.Contains(err.Error(), "file_service_token_required") ||
		!strings.Contains(err.Error(), "resource_credential_key_required") {
		t.Fatalf("error = %q, want production runtime config reasons", err.Error())
	}
}

func TestReadyzReportsOKAndProductionFailures(t *testing.T) {
	svc, err := New(Config{})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	okRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || !strings.Contains(okRes.Body.String(), "\"ok\":true") {
		t.Fatalf("readyz ok status=%d body=%s", okRes.Code, okRes.Body.String())
	}

	prodSvc := &Service{config: Config{Environment: "production"}}
	failReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	failRes := httptest.NewRecorder()
	prodSvc.Routes().ServeHTTP(failRes, failReq)
	if failRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz failure status=%d body=%s", failRes.Code, failRes.Body.String())
	}
	if !strings.Contains(failRes.Body.String(), "session_secret_required") ||
		!strings.Contains(failRes.Body.String(), "database_uninitialized") {
		t.Fatalf("readyz failure body=%s, want config and service failure reasons", failRes.Body.String())
	}
}

func TestCheckReadyUsesLocalReadyzEndpoint(t *testing.T) {
	readyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatalf("path = %s, want /readyz", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer readyServer.Close()
	if err := CheckReady(context.Background(), readyServer.Listener.Addr().String()); err != nil {
		t.Fatalf("CheckReady() returned error: %v", err)
	}

	notReadyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "failures": []string{"database_url_required"}})
	}))
	defer notReadyServer.Close()
	if err := CheckReady(context.Background(), notReadyServer.Listener.Addr().String()); err == nil {
		t.Fatal("CheckReady() returned nil, want non-ready error")
	}
}

func TestReadyURLFromAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "http://127.0.0.1:3462/readyz",
		":3462":             "http://127.0.0.1:3462/readyz",
		"0.0.0.0:3462":      "http://127.0.0.1:3462/readyz",
		"127.0.0.1:3462":    "http://127.0.0.1:3462/readyz",
		"http://test:3462/": "http://test:3462/readyz",
	}
	for input, want := range cases {
		if got := ReadyURLFromAddr(input); got != want {
			t.Fatalf("ReadyURLFromAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestResourcesHandledInGo(t *testing.T) {
	svc, err := New(Config{
		ResourcesFile: filepath.Join(t.TempDir(), "resources.json"),
		SessionSecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	createReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(`{"title":"API Key","category":"api_key","summary":"demo","tags":["prod"],"visibility":"company"}`))
	addResourceWebSession(t, createReq, "alice", "")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"ok":true`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	body := createRes.Body.String()
	start := strings.Index(body, `"id":"`)
	if start < 0 {
		t.Fatalf("missing id body=%s", body)
	}
	start += len(`"id":"`)
	end := strings.Index(body[start:], `"`)
	id := body[start : start+end]

	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/resources?q=api", nil)
	addResourceWebSession(t, listReq, "alice", "")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"count":1`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	updateRes := httptest.NewRecorder()
	updateReq := httptest.NewRequest(http.MethodPut, "/api/resources/"+id, strings.NewReader(`{"summary":"updated"}`))
	addResourceWebSession(t, updateReq, "alice", "")
	handler.ServeHTTP(updateRes, updateReq)
	if updateRes.Code != http.StatusOK || !strings.Contains(updateRes.Body.String(), `"updated"`) {
		t.Fatalf("update status=%d body=%s", updateRes.Code, updateRes.Body.String())
	}

	deleteRes := httptest.NewRecorder()
	deleteReq := httptest.NewRequest(http.MethodDelete, "/api/resources/"+id, nil)
	addResourceWebSession(t, deleteReq, "alice", "")
	handler.ServeHTTP(deleteRes, deleteReq)
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"ok":true`) {
		t.Fatalf("delete status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
}

func TestResourceTypedModelCreateValidateAndFilter(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:   filepath.Join(dir, "resources.json"),
		SystemDocsFile:  filepath.Join(dir, "system-docs.json"),
		FileRecordsFile: filepath.Join(dir, "file-service-records.json"),
		SessionSecret:   "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	readyFile, err := normalizeCreateFileRequest(map[string]any{
		"filename":      "contract.pdf",
		"mime_type":     "application/pdf",
		"size_bytes":    1234,
		"owner":         "alice",
		"scope_type":    "private",
		"source_module": "resource",
	}, "alice", 10*1024)
	if err != nil {
		t.Fatalf("normalize ready file: %v", err)
	}
	readyFile.FileID = "fil_typed_ready"
	if _, err := svc.files.CreatePendingFile(contextBackground(), readyFile); err != nil {
		t.Fatalf("create ready file: %v", err)
	}
	if _, ok, err := svc.files.CommitFile(contextBackground(), readyFile.FileID, FileServiceBlob{
		BlobHash:        "typed-ready-hash",
		StorageProvider: "seaweedfs",
		Bucket:          "jclaw-files",
		ObjectKey:       "resource/contract.pdf",
		SizeBytes:       readyFile.SizeBytes,
		MimeType:        readyFile.MimeType,
	}); err != nil || !ok {
		t.Fatalf("commit ready file ok=%v err=%v", ok, err)
	}

	handler := svc.Routes()
	postResource := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(string(payload)))
		addResourceWebSession(t, req, "alice", "")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	articleRes := postResource(map[string]any{
		"title":        "Typed Article",
		"type":         "article",
		"category":     "doc",
		"effective_at": "2026-06-01T00:00:00Z",
		"expires_at":   "2026-07-01T00:00:00Z",
		"payload": map[string]any{
			"format":     "markdown",
			"content_md": "# typed",
		},
	})
	if articleRes.Code != http.StatusCreated {
		t.Fatalf("article status=%d body=%s", articleRes.Code, articleRes.Body.String())
	}
	var articleBody map[string]any
	if err := json.Unmarshal(articleRes.Body.Bytes(), &articleBody); err != nil {
		t.Fatalf("decode article body: %v", err)
	}
	article := mapFromAny(articleBody["resource"])
	if stringFromAny(article["type"]) != "article" || stringFromAny(article["effective_at"]) == "" || stringFromAny(article["expires_at"]) == "" || stringFromAny(mapFromAny(article["payload"])["format"]) != "markdown" {
		t.Fatalf("article resource = %#v", article)
	}

	tableRes := postResource(map[string]any{
		"title": "Typed Table",
		"type":  "table",
		"payload": map[string]any{
			"columns": []any{map[string]any{"key": "name", "label": "Name", "type": "text"}},
			"rows":    []any{map[string]any{"name": "Alice"}},
		},
	})
	if tableRes.Code != http.StatusCreated || !strings.Contains(tableRes.Body.String(), "\"type\":\"table\"") {
		t.Fatalf("table status=%d body=%s", tableRes.Code, tableRes.Body.String())
	}

	fileRes := postResource(map[string]any{
		"title": "Typed File",
		"type":  "file",
		"payload": map[string]any{
			"file_id": readyFile.FileID,
		},
	})
	if fileRes.Code != http.StatusCreated || !strings.Contains(fileRes.Body.String(), readyFile.FileID) {
		t.Fatalf("file status=%d body=%s", fileRes.Code, fileRes.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/resources?type=file", nil)
	addResourceWebSession(t, listReq, "alice", "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), "\"count\":1") || !strings.Contains(listRes.Body.String(), "\"type\":\"file\"") {
		t.Fatalf("type filter status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	badTable := postResource(map[string]any{
		"title":   "Bad Table",
		"type":    "table",
		"payload": map[string]any{"rows": []any{}},
	})
	if badTable.Code != http.StatusBadRequest || !strings.Contains(badTable.Body.String(), "columns") {
		t.Fatalf("bad table status=%d body=%s", badTable.Code, badTable.Body.String())
	}

	badFile := postResource(map[string]any{
		"title":   "Bad File",
		"type":    "file",
		"payload": map[string]any{"file_id": "fil_missing"},
	})
	if badFile.Code != http.StatusBadRequest || !strings.Contains(badFile.Body.String(), "ready") {
		t.Fatalf("bad file status=%d body=%s", badFile.Code, badFile.Body.String())
	}

	badWindow := postResource(map[string]any{
		"title":        "Bad Window",
		"type":         "article",
		"effective_at": "2026-07-01T00:00:00Z",
		"expires_at":   "2026-06-01T00:00:00Z",
	})
	if badWindow.Code != http.StatusBadRequest || !strings.Contains(badWindow.Body.String(), "expires_at") {
		t.Fatalf("bad window status=%d body=%s", badWindow.Code, badWindow.Body.String())
	}
}

func TestResourceCredentialTypedPayloadRejectsPlaintextAndRevealStillWorks(t *testing.T) {
	dir := t.TempDir()
	resourcesFile := filepath.Join(dir, "resources.json")
	svc, err := New(Config{
		ResourcesFile:         resourcesFile,
		SystemDocsFile:        filepath.Join(dir, "system-docs.json"),
		AuditFile:             filepath.Join(dir, "events.jsonl"),
		SessionSecret:         "test-secret",
		ResourceCredentialKey: "0123456789abcdef0123456789abcdef", // gitleaks:allow (test fixture)
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	postResource := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(string(payload)))
		addResourceWebSession(t, req, "alice", "")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}

	bad := postResource(map[string]any{
		"title": "Credential Bad",
		"type":  "credential",
		"payload": map[string]any{
			"username": "ops",
			"password": "plaintext",
		},
	})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "secret_payload") {
		t.Fatalf("bad credential status=%d body=%s", bad.Code, bad.Body.String())
	}

	created := postResource(map[string]any{
		"title":          "Credential Good",
		"type":           "credential",
		"category":       "credential",
		"secret_payload": "api-secret",
		"payload": map[string]any{
			"username":  "ops",
			"login_url": "https://example.com/login",
		},
	})
	if created.Code != http.StatusCreated || strings.Contains(created.Body.String(), "api-secret") || strings.Contains(created.Body.String(), "secret_payload") || !strings.Contains(created.Body.String(), "\"type\":\"credential\"") {
		t.Fatalf("created status=%d body=%s", created.Code, created.Body.String())
	}
	var createBody map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &createBody); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	id := stringFromAny(mapFromAny(createBody["resource"])["id"])
	if id == "" {
		t.Fatalf("missing id in create body: %s", created.Body.String())
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id, strings.NewReader("{\"summary\":\"owner note\"}"))
	addResourceWebSession(t, patchReq, "alice", "")
	patchRes := httptest.NewRecorder()
	handler.ServeHTTP(patchRes, patchReq)
	if patchRes.Code != http.StatusOK || strings.Contains(patchRes.Body.String(), "api-secret") {
		t.Fatalf("patch status=%d body=%s", patchRes.Code, patchRes.Body.String())
	}

	raw, err := os.ReadFile(resourcesFile)
	if err != nil {
		t.Fatalf("read resources file: %v", err)
	}
	if strings.Contains(string(raw), "api-secret") || !strings.Contains(string(raw), encryptedResourceCredentialPrefix) {
		t.Fatalf("secret was not encrypted at rest after typed create/patch: %s", string(raw))
	}

	reveal := httptest.NewRecorder()
	revealReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/reveal", strings.NewReader("{\"reason\":\"verify typed credential\"}"))
	addResourceWebSession(t, revealReq, "alice", "")
	handler.ServeHTTP(reveal, revealReq)
	if reveal.Code != http.StatusOK || !strings.Contains(reveal.Body.String(), "\"credential_plaintext\":\"api-secret\"") {
		t.Fatalf("reveal status=%d body=%s", reveal.Code, reveal.Body.String())
	}
}

func TestResourceACLOwnerAndDefaultDeny(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "private.txt")
	if err := os.WriteFile(filePath, []byte("private file"), 0o600); err != nil {
		t.Fatalf("write private file: %v", err)
	}
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		LibraryDir:     dir,
		AuditFile:      filepath.Join(dir, "events.jsonl"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	secret, err := svc.store.Create(contextBackground(), ResourceRecord{
		ID:        "res-private-secret",
		Category:  "credential",
		Title:     "Private Secret",
		Owner:     "alice",
		Metadata:  map[string]any{"secret_payload": "alice-secret"},
		HasSecret: true,
	})
	if err != nil {
		t.Fatalf("create secret resource: %v", err)
	}
	doc, err := svc.store.Create(contextBackground(), ResourceRecord{
		ID:       "doc-private",
		Category: "doc",
		Title:    "Private File",
		Owner:    "alice",
		Metadata: map[string]any{
			"document_id": "doc-private",
			"file_id":     "fil_private",
			"filename":    "private.txt",
			"mime":        "text/plain",
			"path":        filePath,
		},
	})
	if err != nil {
		t.Fatalf("create doc resource: %v", err)
	}
	handler := svc.Routes()

	ownerDetail := httptest.NewRecorder()
	ownerDetailReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+secret.ID, nil)
	addResourceWebSession(t, ownerDetailReq, "alice", "")
	handler.ServeHTTP(ownerDetail, ownerDetailReq)
	if ownerDetail.Code != http.StatusOK || !strings.Contains(ownerDetail.Body.String(), "Private Secret") {
		t.Fatalf("owner detail status=%d body=%s", ownerDetail.Code, ownerDetail.Body.String())
	}

	ownerUpdate := httptest.NewRecorder()
	ownerUpdateReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+secret.ID, strings.NewReader("{\"summary\":\"owner updated\"}"))
	addResourceWebSession(t, ownerUpdateReq, "alice", "")
	handler.ServeHTTP(ownerUpdate, ownerUpdateReq)
	if ownerUpdate.Code != http.StatusOK || !strings.Contains(ownerUpdate.Body.String(), "owner updated") {
		t.Fatalf("owner update status=%d body=%s", ownerUpdate.Code, ownerUpdate.Body.String())
	}

	deniedList := httptest.NewRecorder()
	deniedListReq := httptest.NewRequest(http.MethodGet, "/api/resources", nil)
	addResourceWebSession(t, deniedListReq, "bob", "")
	handler.ServeHTTP(deniedList, deniedListReq)
	if deniedList.Code != http.StatusOK || !strings.Contains(deniedList.Body.String(), "\"count\":0") || strings.Contains(deniedList.Body.String(), secret.ID) {
		t.Fatalf("denied list status=%d body=%s", deniedList.Code, deniedList.Body.String())
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "detail", method: http.MethodGet, path: "/api/resources/" + secret.ID},
		{name: "reveal", method: http.MethodPost, path: "/api/resources/" + secret.ID + "/reveal", body: "{\"reason\":\"ops check\"}"},
		{name: "file", method: http.MethodGet, path: "/api/library/files/" + stringFromAny(doc.Metadata["file_id"])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			addResourceWebSession(t, req, "bob", "")
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusNotFound {
				t.Fatalf("%s status=%d body=%s", tc.name, res.Code, res.Body.String())
			}
		})
	}

	bossList := httptest.NewRecorder()
	bossListReq := httptest.NewRequest(http.MethodGet, "/api/resources", nil)
	addResourceWebSession(t, bossListReq, "han", "ceo")
	handler.ServeHTTP(bossList, bossListReq)

	if bossList.Code != http.StatusOK || strings.Contains(bossList.Body.String(), secret.ID) || strings.Contains(bossList.Body.String(), doc.ID) {
		t.Fatalf("boss list status=%d body=%s", bossList.Code, bossList.Body.String())
	}

	for _, tc := range []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantBody   string
	}{
		{name: "detail", method: http.MethodGet, path: "/api/resources/" + secret.ID, wantStatus: http.StatusNotFound},
		{name: "file", method: http.MethodGet, path: "/api/library/files/" + stringFromAny(doc.Metadata["file_id"]), wantStatus: http.StatusNotFound},
		{name: "update", method: http.MethodPatch, path: "/api/resources/" + secret.ID, body: "{\"summary\":\"boss edit\"}", wantStatus: http.StatusNotFound},
		{name: "reveal", method: http.MethodPost, path: "/api/resources/" + secret.ID + "/reveal", body: "{\"reason\":\"boss check\"}", wantStatus: http.StatusNotFound},
	} {
		t.Run("boss_"+tc.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			addResourceWebSession(t, req, "han", "ceo")
			handler.ServeHTTP(res, req)
			if res.Code != tc.wantStatus || (tc.wantBody != "" && !strings.Contains(res.Body.String(), tc.wantBody)) {
				t.Fatalf("%s status=%d body=%s", tc.name, res.Code, res.Body.String())
			}
		})
	}
}

func TestResourceACLReadDimensions(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	fixtures := []ResourceRecord{
		{ID: "res-public", Category: "doc", Title: "Public", Owner: "alice", ACL: map[string]any{"public": true}},
		{ID: "res-user", Category: "doc", Title: "User ACL", Owner: "alice", ACL: map[string]any{"users": []string{"bob"}}},
		{ID: "res-role", Category: "doc", Title: "Role ACL", Owner: "alice", ACL: map[string]any{"roles": []string{"manager"}}},
		{ID: "res-group", Category: "doc", Title: "Group ACL", Owner: "alice", ACL: map[string]any{"groups": []string{"ops"}}},
		{ID: "res-department", Category: "doc", Title: "Department ACL", Owner: "alice", ACL: map[string]any{"departments": []string{"sales"}}},
		{ID: "res-project", Category: "doc", Title: "Project ACL", Owner: "alice", ACL: map[string]any{"projects": []string{"jclaw"}}},
	}
	for _, fixture := range fixtures {
		if _, err := svc.store.Create(contextBackground(), fixture); err != nil {
			t.Fatalf("create %s: %v", fixture.ID, err)
		}
	}
	handler := svc.Routes()
	claims := map[string]any{
		"groups":     []string{"ops"},
		"department": "sales",
		"projects":   []string{"jclaw"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.ID, func(t *testing.T) {
			res := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/resources/"+fixture.ID, nil)
			addResourceWebSessionClaims(t, req, "bob", "manager", claims)
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), fixture.Title) {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}

	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/resources", nil)
	addResourceWebSessionClaims(t, listReq, "bob", "manager", claims)
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), "\"count\":6") {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	inactiveRes := httptest.NewRecorder()
	inactiveReq := httptest.NewRequest(http.MethodGet, "/api/resources/res-public", nil)
	addResourceWebSession(t, inactiveReq, "inactive-user", "")
	inactiveReq.Header.Set("X-JClaw-Active", "false")
	handler.ServeHTTP(inactiveRes, inactiveReq)
	if inactiveRes.Code != http.StatusOK {
		t.Fatalf("spoofed inactive header status=%d body=%s", inactiveRes.Code, inactiveRes.Body.String())
	}
	if !strings.Contains(inactiveRes.Body.String(), `"title":"Public"`) {
		t.Fatalf("spoofed inactive header should be ignored; body=%s", inactiveRes.Body.String())
	}
}

func TestResourceRevealRequiresReasonAndAudits(t *testing.T) {
	dir := t.TempDir()
	auditFile := filepath.Join(dir, "events.jsonl")
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		AuditFile:      auditFile,
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	record, err := svc.store.Create(contextBackground(), ResourceRecord{
		ID:        "res-shared-secret",
		Category:  "credential",
		Title:     "Shared Secret",
		Owner:     "alice",
		ACL:       map[string]any{"users": []string{"bob"}},
		Metadata:  map[string]any{"secret_payload": "super-secret"},
		HasSecret: true,
	})
	if err != nil {
		t.Fatalf("create secret resource: %v", err)
	}
	handler := svc.Routes()

	missingReason := httptest.NewRecorder()
	missingReasonReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+record.ID+"/reveal", strings.NewReader("{}"))
	addResourceWebSession(t, missingReasonReq, "bob", "")
	handler.ServeHTTP(missingReason, missingReasonReq)
	if missingReason.Code != http.StatusBadRequest || !strings.Contains(missingReason.Body.String(), "reason") {
		t.Fatalf("missing reason status=%d body=%s", missingReason.Code, missingReason.Body.String())
	}

	success := httptest.NewRecorder()
	successReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+record.ID+"/reveal", strings.NewReader("{\"reason\":\"rotate key\"}"))
	addResourceWebSession(t, successReq, "bob", "")
	handler.ServeHTTP(success, successReq)
	if success.Code != http.StatusOK || !strings.Contains(success.Body.String(), "\"credential_plaintext\":\"super-secret\"") || !strings.Contains(success.Body.String(), "\"ttl_seconds\":30") {
		t.Fatalf("success status=%d body=%s", success.Code, success.Body.String())
	}

	detail := httptest.NewRecorder()
	detailReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+record.ID, nil)
	addResourceWebSession(t, detailReq, "bob", "")
	handler.ServeHTTP(detail, detailReq)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", detail.Code, detail.Body.String())
	}
	if strings.Contains(detail.Body.String(), "super-secret") || strings.Contains(detail.Body.String(), "credential_plaintext") || strings.Contains(detail.Body.String(), "secret_payload") {
		t.Fatalf("detail leaked credential material: %s", detail.Body.String())
	}

	auditBody, err := os.ReadFile(auditFile)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	audit := string(auditBody)
	if strings.Count(audit, "\"type\":\"resource.reveal\"") != 2 ||
		!strings.Contains(audit, "\"outcome\":\"failed\"") ||
		!strings.Contains(audit, "\"outcome\":\"success\"") ||
		!strings.Contains(audit, "\"reason\":\"rotate key\"") ||
		strings.Contains(audit, "super-secret") {
		t.Fatalf("audit body missing reveal outcomes or leaked secret: %s", audit)
	}
}

func TestResourceCreateEncryptsSecretPayload(t *testing.T) {
	dir := t.TempDir()
	resourcesFile := filepath.Join(dir, "resources.json")
	svc, err := New(Config{
		ResourcesFile:         resourcesFile,
		SystemDocsFile:        filepath.Join(dir, "system-docs.json"),
		AuditFile:             filepath.Join(dir, "events.jsonl"),
		SessionSecret:         "test-secret",
		ResourceCredentialKey: "0123456789abcdef0123456789abcdef", // gitleaks:allow (test fixture)
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	create := httptest.NewRecorder()
	createReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader("{\"title\":\"API Secret\",\"category\":\"credential\",\"secret_payload\":\"api-secret\"}"))
	addResourceWebSession(t, createReq, "alice", "")
	handler.ServeHTTP(create, createReq)
	if create.Code != http.StatusCreated || strings.Contains(create.Body.String(), "api-secret") {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body.String())
	}
	start := strings.Index(create.Body.String(), "\"id\":\"")
	if start < 0 {
		t.Fatalf("missing id in create body=%s", create.Body.String())
	}
	start += len("\"id\":\"")
	end := strings.Index(create.Body.String()[start:], "\"")
	id := create.Body.String()[start : start+end]

	raw, err := os.ReadFile(resourcesFile)
	if err != nil {
		t.Fatalf("read resources file: %v", err)
	}
	if strings.Contains(string(raw), "api-secret") || !strings.Contains(string(raw), encryptedResourceCredentialPrefix) {
		t.Fatalf("secret was not encrypted at rest: %s", string(raw))
	}

	reveal := httptest.NewRecorder()
	revealReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/reveal", strings.NewReader("{\"reason\":\"verify encryption\"}"))
	addResourceWebSession(t, revealReq, "alice", "")
	handler.ServeHTTP(reveal, revealReq)
	if reveal.Code != http.StatusOK || !strings.Contains(reveal.Body.String(), "\"credential_plaintext\":\"api-secret\"") {
		t.Fatalf("reveal status=%d body=%s", reveal.Code, reveal.Body.String())
	}
}

func TestResourceWebDataRoutesRejectAnonymousAndSpoofedHeaders(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	resourceRecord, err := svc.store.Create(context.Background(), ResourceRecord{
		Category: "doc",
		Title:    "Private resource",
		Summary:  "not anonymous",
		Owner:    "alice",
	})
	if err != nil {
		t.Fatalf("create resource: %v", err)
	}
	doc, err := svc.docs.Create(context.Background(), SystemDocRecord{
		Title:     "Release 1",
		Category:  "系统更新",
		Summary:   "release summary",
		ContentMD: "# release",
		Status:    "published",
		Tags:      []string{"更新说明"},
		CreatedBy: "alice",
		UpdatedBy: "alice",
	})
	if err != nil {
		t.Fatalf("create system doc: %v", err)
	}
	for _, path := range []string{"/api/resources", "/api/resources/" + resourceRecord.ID, "/api/release-notes?limit=5", "/api/system-docs?status=published"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("X-JClaw-Username", "alice")
			req.Header.Set("X-JClaw-Roles", "system_admin")
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("status=%d body=%s, want 401 not authenticated", res.Code, res.Body.String())
			}
			if strings.Contains(res.Body.String(), resourceRecord.ID) || strings.Contains(res.Body.String(), doc.ID) {
				t.Fatalf("anonymous response leaked business data: %s", res.Body.String())
			}
		})
	}
}

func TestSystemDocsHandledInGo(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	createReq := httptest.NewRequest(http.MethodPost, "/api/system-docs", strings.NewReader(`{"title":"Release 1","category":"系统更新","summary":"demo","content_md":"# hello","version":"1","release_date":"2026-06-05","tags":["更新说明"],"status":"published"}`))

	addResourceWebSession(t, createReq, "alice", "boss")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK || !strings.Contains(createRes.Body.String(), `"ok":true`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	if !strings.Contains(createRes.Body.String(), `"category":"release_notes"`) || !strings.Contains(createRes.Body.String(), `"category_label":"发布说明"`) {
		t.Fatalf("create body did not normalize legacy category: %s", createRes.Body.String())
	}
	body := createRes.Body.String()
	start := strings.Index(body, `"id":"`)
	if start < 0 {
		t.Fatalf("missing id body=%s", body)
	}
	start += len(`"id":"`)
	end := strings.Index(body[start:], `"`)
	id := body[start : start+end]

	listRes := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/system-docs?q=release&status=published", nil)
	addResourceWebSession(t, listReq, "alice", "")
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"count":1`) || !strings.Contains(listRes.Body.String(), `"category_options"`) {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	releaseRes := httptest.NewRecorder()
	releaseReq := httptest.NewRequest(http.MethodGet, "/api/release-notes?limit=5", nil)
	addResourceWebSession(t, releaseReq, "alice", "")
	handler.ServeHTTP(releaseRes, releaseReq)
	if releaseRes.Code != http.StatusOK || !strings.Contains(releaseRes.Body.String(), `"ok":true`) || !strings.Contains(releaseRes.Body.String(), `"latest_id":"`+id+`"`) {
		t.Fatalf("release notes status=%d body=%s", releaseRes.Code, releaseRes.Body.String())
	}

	releaseByIDRes := httptest.NewRecorder()
	releaseByIDReq := httptest.NewRequest(http.MethodGet, "/api/release-notes?id="+id, nil)
	addResourceWebSession(t, releaseByIDReq, "alice", "")
	handler.ServeHTTP(releaseByIDRes, releaseByIDReq)
	if releaseByIDRes.Code != http.StatusOK || !strings.Contains(releaseByIDRes.Body.String(), `"count":1`) || !strings.Contains(releaseByIDRes.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("release note by id status=%d body=%s", releaseByIDRes.Code, releaseByIDRes.Body.String())
	}

	updateReq := httptest.NewRequest(http.MethodPut, "/api/system-docs/"+id, strings.NewReader(`{"summary":"updated"}`))
	addResourceWebSession(t, updateReq, "bob", "boss")
	updateRes := httptest.NewRecorder()
	handler.ServeHTTP(updateRes, updateReq)
	if updateRes.Code != http.StatusOK || !strings.Contains(updateRes.Body.String(), `"updated"`) {
		t.Fatalf("update status=%d body=%s", updateRes.Code, updateRes.Body.String())
	}

	deleteReq := httptest.NewRequest(http.MethodDelete, "/api/system-docs/"+id, nil)
	addResourceWebSession(t, deleteReq, "alice", "boss")
	deleteRes := httptest.NewRecorder()
	handler.ServeHTTP(deleteRes, deleteReq)
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"ok":true`) {
		t.Fatalf("delete status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
}

func TestReleaseNotesLegacySlugIDHandledInGo(t *testing.T) {
	legacyID := "76ccdba1-1004-4e3b-91df-b97b5bbaba34"
	note := SystemDocRecord{
		ID:          "a3df8041-ee58-4dba-9356-f3e422a48884",
		Title:       "2026/6/9更新说明",
		Category:    "系统更新",
		Summary:     "release summary",
		ContentMD:   "# 2026/6/9",
		ReleaseDate: "2026-06-09",
		Status:      "published",
		Tags:        []string{"更新说明"},
		CreatedAt:   "2026-06-09T00:00:00Z",
		UpdatedAt:   "2026-06-09T01:00:00Z",
	}
	store := &legacyReleaseNoteStore{
		list: SystemDocList{Docs: []SystemDocRecord{note}, Count: 1},
		byID: map[string]SystemDocRecord{
			legacyID: note,
		},
	}
	svc := &Service{
		config: Config{SessionSecret: "test-secret"},
		docs:   store,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/release-notes?id="+legacyID, nil)
	addResourceWebSession(t, req, "alice", "")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("release note by legacy id status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		OK    bool              `json:"ok"`
		Count int               `json:"count"`
		Notes []SystemDocRecord `json:"notes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode release note body: %v", err)
	}
	if !body.OK || body.Count != 1 || len(body.Notes) != 1 {
		t.Fatalf("release note by legacy id body=%#v, want one note", body)
	}
	if body.Notes[0].ID != note.ID || body.Notes[0].Title != note.Title {
		t.Fatalf("release note = %#v, want current row for legacy id %s", body.Notes[0], legacyID)
	}
}

func TestLibraryDocumentsExposeFileContract(t *testing.T) {
	dir := t.TempDir()
	objects := map[string][]byte{}
	objectTypes := map[string]string{}
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Amz-Signature") == "" {
			t.Fatalf("missing presigned signature: %s", r.URL.RawQuery)
		}
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read upload body: %v", err)
			}
			objects[r.URL.Path] = append([]byte(nil), body...)
			objectTypes[r.URL.Path] = firstString(r.Header.Get("Content-Type"), "application/octet-stream")
			w.Header().Set("ETag", `"library-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			body, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", firstString(objectTypes[r.URL.Path], "application/octet-stream"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s3.Close()
	svc, err := New(Config{
		ResourcesFile:             filepath.Join(dir, "resources.json"),
		SystemDocsFile:            filepath.Join(dir, "system-docs.json"),
		LibraryDir:                filepath.Join(dir, "library"),
		FileRecordsFile:           filepath.Join(dir, "file-service-records.json"),
		FileServiceToken:          "test-service-token",
		FileS3Endpoint:            s3.URL,
		FileS3Bucket:              "jclaw-test",
		FileS3Region:              "us-east-1",
		FileS3AccessKeyID:         "jclaw-dev",
		FileS3SecretAccessKey:     "jclaw-dev-secret",
		FileS3ForcePathStyle:      true,
		FileUploadURLTTLSeconds:   900,
		FileDownloadURLTTLSeconds: 300,
		SessionSecret:             "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/api/library/documents", strings.NewReader(`{"filename":"contract.txt","mime":"text/plain","title":"Contract Smoke","base64":"aGVsbG8gbGlicmFyeQ=="}`))
	addResourceWebSession(t, createReq, "alice", "")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	var createBody map[string]any
	if err := json.Unmarshal(createRes.Body.Bytes(), &createBody); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	docID := stringFromAny(createBody["id"])
	fileID := stringFromAny(createBody["file_id"])
	if docID == "" || !strings.HasPrefix(fileID, "fil_") {
		t.Fatalf("create body missing ids: %#v", createBody)
	}
	if got, want := stringFromAny(createBody["url"]), "/api/library/files/"+fileID; got != want {
		t.Fatalf("url = %q, want %q", got, want)
	}
	if got, want := stringFromAny(createBody["download_url"]), "/api/library/files/"+fileID+"?download=1"; got != want {
		t.Fatalf("download_url = %q, want %q", got, want)
	}
	record, found, err := svc.store.Get(contextBackground(), stringFromAny(createBody["resource_id"]))
	if err != nil || !found {
		t.Fatalf("get created library record found=%v err=%v", found, err)
	}
	if got := strings.TrimSpace(stringFromAny(record.Metadata["path"])); got != "" {
		t.Fatalf("new library record should not keep local path, got %q", got)
	}
	if got := strings.TrimSpace(stringFromAny(record.Metadata["file_path"])); got != "" {
		t.Fatalf("new library record should not keep legacy file_path, got %q", got)
	}
	if got := strings.TrimSpace(stringFromAny(record.Metadata["file_id"])); got != fileID {
		t.Fatalf("record file_id = %q, want %q", got, fileID)
	}
	fileRecord, found, err := svc.files.GetFile(contextBackground(), fileID)
	if err != nil || !found {
		t.Fatalf("get created file found=%v err=%v", found, err)
	}
	if fileRecord.SourceModule != "library" || fileRecord.SourceRef != docID {
		t.Fatalf("file record source = %#v, want library/%s", fileRecord, docID)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/library/documents?limit=10", nil)
	addResourceWebSession(t, listReq, "alice", "")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body.String())
	}
	var listBody map[string]any
	if err := json.Unmarshal(listRes.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode list body: %v", err)
	}
	docs := listBody["documents"].([]any)
	if len(docs) != 1 {
		t.Fatalf("documents = %#v, want one", docs)
	}
	doc := docs[0].(map[string]any)
	if stringFromAny(doc["file_id"]) != fileID || stringFromAny(doc["url"]) != "/api/library/files/"+fileID || stringFromAny(doc["download_url"]) != "/api/library/files/"+fileID+"?download=1" {
		t.Fatalf("list document missing file contract: %#v", doc)
	}

	fileReq := httptest.NewRequest(http.MethodGet, "/api/library/files/"+fileID, nil)
	addResourceWebSession(t, fileReq, "alice", "")
	fileRes := httptest.NewRecorder()
	handler.ServeHTTP(fileRes, fileReq)
	if fileRes.Code != http.StatusOK || fileRes.Body.String() != "hello library" || !strings.Contains(fileRes.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("file status=%d disposition=%q body=%q", fileRes.Code, fileRes.Header().Get("Content-Disposition"), fileRes.Body.String())
	}

	memberFileReq := httptest.NewRequest(http.MethodGet, "/api/library/files/"+fileID, nil)
	addResourceWebSession(t, memberFileReq, "bob", "member")
	memberFileRes := httptest.NewRecorder()
	handler.ServeHTTP(memberFileRes, memberFileReq)
	if memberFileRes.Code != http.StatusNotFound {
		t.Fatalf("member file status=%d body=%q", memberFileRes.Code, memberFileRes.Body.String())
	}

	bossFileReq := httptest.NewRequest(http.MethodGet, "/api/library/files/"+fileID, nil)
	addResourceWebSession(t, bossFileReq, "han", "ceo")
	bossFileRes := httptest.NewRecorder()
	handler.ServeHTTP(bossFileRes, bossFileReq)

	if bossFileRes.Code != http.StatusNotFound {
		t.Fatalf("boss file status=%d body=%q", bossFileRes.Code, bossFileRes.Body.String())
	}

	downloadReq := httptest.NewRequest(http.MethodGet, "/api/library/files/"+fileID+"?download=1", nil)
	addResourceWebSession(t, downloadReq, "alice", "")
	downloadRes := httptest.NewRecorder()
	handler.ServeHTTP(downloadRes, downloadReq)
	if downloadRes.Code != http.StatusOK || !strings.Contains(downloadRes.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download status=%d disposition=%q body=%q", downloadRes.Code, downloadRes.Header().Get("Content-Disposition"), downloadRes.Body.String())
	}

	legacyReq := httptest.NewRequest(http.MethodGet, "/api/library/documents/"+docID+"/file", nil)
	addResourceWebSession(t, legacyReq, "alice", "")
	legacyRes := httptest.NewRecorder()
	handler.ServeHTTP(legacyRes, legacyReq)
	if legacyRes.Code != http.StatusOK || legacyRes.Body.String() != "hello library" {
		t.Fatalf("legacy status=%d body=%q", legacyRes.Code, legacyRes.Body.String())
	}

	legacyDir := filepath.Join(dir, "library", "alice")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatalf("mkdir legacy dir: %v", err)
	}
	legacyPath := filepath.Join(legacyDir, "legacy.txt")
	if err := os.WriteFile(legacyPath, []byte("legacy library"), 0o600); err != nil {
		t.Fatalf("write legacy file: %v", err)
	}
	if _, err := svc.store.Create(contextBackground(), ResourceRecord{
		ID:         "legacy-doc",
		Category:   "doc",
		Title:      "Legacy Contract",
		Summary:    "legacy.txt",
		Owner:      "alice",
		Visibility: "private",
		Tags:       []string{"document"},
		Metadata: map[string]any{
			"document_id": "legacy-doc",
			"filename":    "legacy.txt",
			"mime":        "text/plain",
			"path":        legacyPath,
		},
	}); err != nil {
		t.Fatalf("create legacy library record: %v", err)
	}
	legacyFileReq := httptest.NewRequest(http.MethodGet, "/api/library/files/"+libraryDocumentFileIDFromDocumentID("legacy-doc"), nil)
	addResourceWebSession(t, legacyFileReq, "alice", "")
	legacyFileRes := httptest.NewRecorder()
	handler.ServeHTTP(legacyFileRes, legacyFileReq)
	if legacyFileRes.Code != http.StatusOK || legacyFileRes.Body.String() != "legacy library" {
		t.Fatalf("legacy file-service compat status=%d body=%q", legacyFileRes.Code, legacyFileRes.Body.String())
	}
}

func TestResourceMutationRoutesRejectSpoofedHeadersWhenSessionSecretConfigured(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		LibraryDir:     filepath.Join(dir, "library"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()
	tests := []struct {
		name       string
		req        *http.Request
		statusCode int
	}{
		{
			name:       "resources create",
			req:        httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(`{"title":"private"}`)),
			statusCode: http.StatusUnauthorized,
		},
		{
			name:       "system docs create",
			req:        httptest.NewRequest(http.MethodPost, "/api/system-docs", strings.NewReader(`{"title":"release"}`)),
			statusCode: http.StatusUnauthorized,
		},
		{
			name:       "library upload",
			req:        httptest.NewRequest(http.MethodPost, "/api/library/documents", strings.NewReader(`{"filename":"contract.txt","base64":"aGVsbG8="}`)),
			statusCode: http.StatusOK,
		},
		{
			name:       "bulk import",
			req:        httptest.NewRequest(http.MethodPost, "/api/resources/bulk-import", strings.NewReader(`{"rows":[{"title":"secret"}]}`)),
			statusCode: http.StatusUnauthorized,
		},
		{
			name:       "browser upload",
			req:        httptest.NewRequest(http.MethodPost, "/api/resources/files/upload?scope=general", strings.NewReader("hello")),
			statusCode: http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.Header.Set("X-JClaw-Username", "alice")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, tt.req)
			if res.Code != tt.statusCode {
				t.Fatalf("status=%d body=%s, want %d", res.Code, res.Body.String(), tt.statusCode)
			}
			if !strings.Contains(res.Body.String(), "no session") && !strings.Contains(res.Body.String(), "not authenticated") {
				t.Fatalf("body=%s, want rejected authentication", res.Body.String())
			}
		})
	}
}

func TestResourceAuditHandledInGo(t *testing.T) {
	dir := t.TempDir()
	auditFile := filepath.Join(dir, "events.jsonl")
	body := strings.Join([]string{
		`{"type":"resource.view","resource_id":"res-1","viewer":"alice","ts":"2026-06-05T01:00:00Z"}`,
		`{"type":"task.done","resource_id":"res-1","viewer":"alice"}`,
		`{"type":"resource.edit","resource_id":"res-2","editor":"bob","ts":"2026-06-05T02:00:00Z"}`,
		`{"type":"resource.delete","resource_id":"res-1","by":"alice","ts":"2026-06-05T03:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(auditFile, []byte(body), 0o600); err != nil {
		t.Fatalf("write audit: %v", err)
	}
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		AuditFile:      auditFile,
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/resources/audit?resource_id=res-1&viewer=alice&limit=10", nil)
	addResourceWebSession(t, req, "alice", "")
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), `"count":2`) ||
		!strings.Contains(res.Body.String(), `"resource.delete"`) ||
		!strings.Contains(res.Body.String(), `"resource.view"`) ||
		strings.Contains(res.Body.String(), `"task.done"`) ||
		strings.Contains(res.Body.String(), `"res-2"`) {
		t.Fatalf("audit status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestFileServiceHandledInGo(t *testing.T) {
	dir := t.TempDir()
	deleteAttempts := 0
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleteAttempts++
			if r.URL.Query().Get("X-Amz-Signature") == "" {
				t.Fatalf("missing delete presigned signature: %s", r.URL.RawQuery)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("X-Amz-Signature") == "" {
			t.Fatalf("missing presigned signature: %s", r.URL.RawQuery)
		}
		switch {
		case strings.Contains(r.URL.Path, "meeting.mp3"):
			w.Header().Set("Content-Length", "8192")
		case strings.Contains(r.URL.Path, "plan.md"):
			w.Header().Set("Content-Length", "2048")
		default:
			w.Header().Set("Content-Length", "4096")
		}
		w.Header().Set("ETag", `"fake-etag"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer s3.Close()

	svc, err := New(Config{
		ResourcesFile:             filepath.Join(dir, "resources.json"),
		SystemDocsFile:            filepath.Join(dir, "system-docs.json"),
		FileRecordsFile:           filepath.Join(dir, "file-service-records.json"),
		FileServiceToken:          "test-service-token",
		FilePendingTTLSeconds:     60,
		FileCleanupBatchSize:      10,
		FileS3Endpoint:            s3.URL,
		FileS3Bucket:              "jclaw-test",
		FileS3Region:              "us-east-1",
		FileS3AccessKeyID:         "jclaw-dev",
		FileS3SecretAccessKey:     "jclaw-dev-secret",
		FileS3ForcePathStyle:      true,
		FileUploadURLTTLSeconds:   900,
		FileDownloadURLTTLSeconds: 300,
		FileMaxUploadBytes:        100 * 1024 * 1024,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/presign-upload", "test-service-token", "sunqinxue", map[string]any{
		"filename":      "meeting.mp3",
		"mime_type":     "audio/mpeg",
		"size_bytes":    8192,
		"scope_type":    "private",
		"source_module": "call-recording",
		"source_ref":    "room-1",
	}))
	if createRes.Code != http.StatusOK || !strings.Contains(createRes.Body.String(), `"method":"PUT"`) || !strings.Contains(createRes.Body.String(), "X-Amz-Signature") {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	var createBody map[string]any
	if err := json.Unmarshal(createRes.Body.Bytes(), &createBody); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	fileID := stringFromAny(createBody["file_id"])
	if !strings.HasPrefix(fileID, "fil_") {
		t.Fatalf("file_id = %q, want fil_ prefix", fileID)
	}
	file, found, err := svc.files.GetFile(contextBackground(), fileID)
	if err != nil || !found {
		t.Fatalf("get created file found=%v err=%v", found, err)
	}
	if file.Owner != "sunqinxue" || file.Status != "pending" {
		t.Fatalf("created file = %#v", file)
	}

	commitRes := httptest.NewRecorder()
	handler.ServeHTTP(commitRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/"+fileID+"/commit", "test-service-token", "sunqinxue", map[string]any{
		"sha256":     strings.Repeat("a", 64),
		"etag":       `"etag-1"`,
		"size_bytes": 8192,
	}))
	if commitRes.Code != http.StatusOK || !strings.Contains(commitRes.Body.String(), `"status":"ready"`) {
		t.Fatalf("commit status=%d body=%s", commitRes.Code, commitRes.Body.String())
	}

	downloadRes := httptest.NewRecorder()
	downloadReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+fileID+"/presign-download", nil)
	downloadReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	downloadReq.Header.Set("X-JClaw-Actor", "sunqinxue")
	handler.ServeHTTP(downloadRes, downloadReq)
	if downloadRes.Code != http.StatusOK || !strings.Contains(downloadRes.Body.String(), `"filename":"meeting.mp3"`) ||
		!strings.Contains(downloadRes.Body.String(), "X-Amz-Signature") ||
		!strings.Contains(downloadRes.Body.String(), `"content_length":8192`) ||
		!strings.Contains(downloadRes.Body.String(), `"sha256":"`+strings.Repeat("a", 64)+`"`) ||
		!strings.Contains(downloadRes.Body.String(), `"cache_key":"`+fileID+`:`) {
		t.Fatalf("download status=%d body=%s", downloadRes.Code, downloadRes.Body.String())
	}
	metadataRes := httptest.NewRecorder()
	metadataReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+fileID, nil)
	metadataReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	metadataReq.Header.Set("X-JClaw-Actor", "sunqinxue")
	handler.ServeHTTP(metadataRes, metadataReq)
	if metadataRes.Code != http.StatusOK || !strings.Contains(metadataRes.Body.String(), `"source_module":"call-recording"`) {
		t.Fatalf("metadata status=%d body=%s", metadataRes.Code, metadataRes.Body.String())
	}

	unauthorizedRes := httptest.NewRecorder()
	handler.ServeHTTP(unauthorizedRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/presign-upload", "wrong-token", "sunqinxue", map[string]any{
		"filename": "x.txt", "mime_type": "text/plain", "size_bytes": 10,
	}))
	if unauthorizedRes.Code != http.StatusUnauthorized || !strings.Contains(unauthorizedRes.Body.String(), "unauthorized") {
		t.Fatalf("unauthorized status=%d body=%s", unauthorizedRes.Code, unauthorizedRes.Body.String())
	}

	projectCreateRes := httptest.NewRecorder()
	handler.ServeHTTP(projectCreateRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/presign-upload", "test-service-token", "sunqinxue", map[string]any{
		"filename":      "plan.md",
		"mime_type":     "text/markdown",
		"size_bytes":    2048,
		"owner":         "han",
		"scope_type":    "project",
		"scope_value":   "jclaw",
		"source_module": "library",
	}))
	if projectCreateRes.Code != http.StatusOK {
		t.Fatalf("project create status=%d body=%s", projectCreateRes.Code, projectCreateRes.Body.String())
	}
	var projectCreateBody map[string]any
	if err := json.Unmarshal(projectCreateRes.Body.Bytes(), &projectCreateBody); err != nil {
		t.Fatalf("decode project create body: %v", err)
	}
	projectFileID := stringFromAny(projectCreateBody["file_id"])
	projectCommitRes := httptest.NewRecorder()
	handler.ServeHTTP(projectCommitRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/"+projectFileID+"/commit", "test-service-token", "sunqinxue", map[string]any{
		"sha256":     strings.Repeat("b", 64),
		"size_bytes": 2048,
	}))
	if projectCommitRes.Code != http.StatusOK {
		t.Fatalf("project commit status=%d body=%s", projectCommitRes.Code, projectCommitRes.Body.String())
	}
	deniedReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+projectFileID+"/presign-download", nil)
	deniedReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	deniedReq.Header.Set("X-JClaw-Actor", "lisi")
	deniedRes := httptest.NewRecorder()
	handler.ServeHTTP(deniedRes, deniedReq)
	if deniedRes.Code != http.StatusNotFound {
		t.Fatalf("denied status=%d body=%s", deniedRes.Code, deniedRes.Body.String())
	}
	allowedReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+projectFileID+"/presign-download", nil)
	allowedReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	allowedReq.Header.Set("X-JClaw-Actor", "lisi")
	allowedReq.Header.Set("X-JClaw-Scope-Type", "project")
	allowedReq.Header.Set("X-JClaw-Scope-Value", "jclaw")
	allowedRes := httptest.NewRecorder()
	handler.ServeHTTP(allowedRes, allowedReq)
	if allowedRes.Code != http.StatusOK || !strings.Contains(allowedRes.Body.String(), `"ok":true`) {
		t.Fatalf("allowed status=%d body=%s", allowedRes.Code, allowedRes.Body.String())
	}
	deleteRes := httptest.NewRecorder()
	deleteReq := httptest.NewRequest(http.MethodDelete, "/v1/files/"+projectFileID, nil)
	deleteReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	deleteReq.Header.Set("X-JClaw-Actor", "han")
	handler.ServeHTTP(deleteRes, deleteReq)
	if deleteRes.Code != http.StatusOK || !strings.Contains(deleteRes.Body.String(), `"status":"deleted"`) {
		t.Fatalf("delete status=%d body=%s", deleteRes.Code, deleteRes.Body.String())
	}
	deletedMetadataReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+projectFileID, nil)
	deletedMetadataReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	deletedMetadataReq.Header.Set("X-JClaw-Actor", "han")
	deletedMetadataRes := httptest.NewRecorder()
	handler.ServeHTTP(deletedMetadataRes, deletedMetadataReq)
	if deletedMetadataRes.Code != http.StatusNotFound {
		t.Fatalf("deleted metadata status=%d body=%s", deletedMetadataRes.Code, deletedMetadataRes.Body.String())
	}

	staleFile, err := normalizeCreateFileRequest(map[string]any{
		"filename":      "stale.txt",
		"mime_type":     "text/plain",
		"size_bytes":    128,
		"source_module": "library",
	}, "sunqinxue", 1024)
	if err != nil {
		t.Fatalf("normalize stale file: %v", err)
	}
	staleFile.FileID = "fil_stale"
	staleFile.CreatedAt = time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	if _, err := svc.files.CreatePendingFile(contextBackground(), staleFile); err != nil {
		t.Fatalf("create stale file: %v", err)
	}
	cleanupRes := httptest.NewRecorder()
	cleanupReq := httptest.NewRequest(http.MethodPost, "/v1/admin/cleanup-pending", nil)
	cleanupReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	cleanupReq.Header.Set("X-JClaw-Actor", "sunqinxue")
	handler.ServeHTTP(cleanupRes, cleanupReq)
	if cleanupRes.Code != http.StatusOK || !strings.Contains(cleanupRes.Body.String(), `"deleted_files":1`) || deleteAttempts < 1 {
		t.Fatalf("cleanup status=%d deleteAttempts=%d body=%s", cleanupRes.Code, deleteAttempts, cleanupRes.Body.String())
	}
}

func TestFileServicePreviewVariantsHandledInGo(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode png fixture: %v", err)
	}
	posterJPG, err := fileServiceImageToJPEGPreview(png)
	if err != nil {
		t.Fatalf("make poster fixture: %v", err)
	}
	binDir := t.TempDir()
	posterPath := filepath.Join(binDir, "poster.jpg")
	if err := os.WriteFile(posterPath, posterJPG, 0o600); err != nil {
		t.Fatalf("write poster fixture: %v", err)
	}
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	ffmpegLogPath := filepath.Join(binDir, "ffmpeg.log")
	if err := os.WriteFile(ffmpegPath, []byte("#!/bin/sh\nlast=\"\"\nseek=\"\"\nprev=\"\"\nfor arg in \"$@\"; do [ \"$prev\" = \"-ss\" ] && seek=\"$arg\"; prev=\"$arg\"; last=\"$arg\"; done\nprintf '%s\\n' \"$seek\" >> \"$FAKE_FFMPEG_LOG\"\n[ \"$seek\" = \"00:00:01\" ] && exit 1\ncp \"$FAKE_FFMPEG_POSTER\" \"$last\"\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("FAKE_FFMPEG_POSTER", posterPath)
	t.Setenv("FAKE_FFMPEG_LOG", ffmpegLogPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	type object struct {
		body        []byte
		contentType string
	}
	var mu sync.Mutex
	objects := map[string]object{}
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			objects[key] = object{body: body, contentType: firstString(r.Header.Get("Content-Type"), "application/octet-stream")}
			mu.Unlock()
			w.Header().Set("ETag", `"fake-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			mu.Lock()
			obj, ok := objects[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(obj.body)))
			w.Header().Set("Content-Type", obj.contentType)
			w.Header().Set("ETag", `"fake-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			mu.Lock()
			obj, ok := objects[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", obj.contentType)
			_, _ = w.Write(obj.body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s3.Close()

	svc, err := New(Config{
		ResourcesFile:             filepath.Join(t.TempDir(), "resources.json"),
		SystemDocsFile:            filepath.Join(t.TempDir(), "system-docs.json"),
		FileRecordsFile:           filepath.Join(t.TempDir(), "file-service-records.json"),
		FileServiceToken:          "test-service-token",
		FileS3Endpoint:            s3.URL,
		FileS3Bucket:              "jclaw-test",
		FileS3Region:              "us-east-1",
		FileS3AccessKeyID:         "jclaw-dev",
		FileS3SecretAccessKey:     "jclaw-dev-secret",
		FileS3ForcePathStyle:      true,
		FileUploadURLTTLSeconds:   900,
		FileDownloadURLTTLSeconds: 300,
		FileMaxUploadBytes:        100 * 1024 * 1024,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	imageID := uploadAndCommitFileServiceFixture(t, handler, "shot.png", "image/png", png)
	metadataReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+imageID, nil)
	metadataReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	metadataReq.Header.Set("X-JClaw-Actor", "sunqinxue")
	metadataRes := httptest.NewRecorder()
	handler.ServeHTTP(metadataRes, metadataReq)
	if metadataRes.Code != http.StatusOK ||
		!strings.Contains(metadataRes.Body.String(), `"has_preview_image":true`) ||
		!strings.Contains(metadataRes.Body.String(), `"thumbnail_mime_type":"image/jpeg"`) {
		t.Fatalf("metadata status=%d body=%s", metadataRes.Code, metadataRes.Body.String())
	}
	assertFileServiceThumbnailVariant(t, handler, s3.Client(), imageID)

	videoID := uploadAndCommitFileServiceFixture(t, handler, "clip.mp4", "video/mp4", []byte("fake-video"))
	assertFileServiceThumbnailVariant(t, handler, s3.Client(), videoID)
	ffmpegLog, err := os.ReadFile(ffmpegLogPath)
	if err != nil {
		t.Fatalf("read ffmpeg fallback log: %v", err)
	}
	if got := string(ffmpegLog); !strings.Contains(got, "00:00:01\n") || !strings.Contains(got, "00:00:00\n") {
		t.Fatalf("expected one-second attempt and zero-second fallback, got %q", got)
	}
}

func uploadAndCommitFileServiceFixture(t *testing.T, handler http.Handler, filename string, mimeType string, body []byte) string {
	t.Helper()
	sum := sha256.Sum256(body)
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/presign-upload", "test-service-token", "sunqinxue", map[string]any{
		"filename":      filename,
		"mime_type":     mimeType,
		"size_bytes":    len(body),
		"scope_type":    "private",
		"source_module": "chat-attachment",
	}))
	if createRes.Code != http.StatusOK {
		t.Fatalf("create %s status=%d body=%s", filename, createRes.Code, createRes.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create %s: %v", filename, err)
	}
	fileID := stringFromAny(created["file_id"])
	upload, _ := created["upload"].(map[string]any)
	uploadURL := stringFromAny(upload["url"])
	if fileID == "" || uploadURL == "" {
		t.Fatalf("create %s returned incomplete contract: %#v", filename, created)
	}
	putRealReq, err := http.NewRequest(http.MethodPut, uploadURL, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new put request %s: %v", filename, err)
	}
	putRealReq.Header.Set("Content-Type", mimeType)
	putRealReq.ContentLength = int64(len(body))
	putRealRes, err := http.DefaultClient.Do(putRealReq)
	if err != nil {
		t.Fatalf("put %s: %v", filename, err)
	}
	_, _ = io.Copy(io.Discard, putRealRes.Body)
	_ = putRealRes.Body.Close()
	if putRealRes.StatusCode < 200 || putRealRes.StatusCode >= 300 {
		t.Fatalf("put %s status=%d", filename, putRealRes.StatusCode)
	}
	commitRes := httptest.NewRecorder()
	handler.ServeHTTP(commitRes, fileServiceJSONRequest(http.MethodPost, "/v1/files/"+fileID+"/commit", "test-service-token", "sunqinxue", map[string]any{
		"sha256":     fmt.Sprintf("%x", sum[:]),
		"size_bytes": len(body),
	}))
	if commitRes.Code != http.StatusOK {
		t.Fatalf("commit %s status=%d body=%s", filename, commitRes.Code, commitRes.Body.String())
	}
	return fileID
}

func assertFileServiceThumbnailVariant(t *testing.T, handler http.Handler, client *http.Client, fileID string) {
	t.Helper()
	thumbReq := httptest.NewRequest(http.MethodGet, "/v1/files/"+fileID+"/presign-download?variant=thumbnail", nil)
	thumbReq.Header.Set("X-JClaw-Service-Token", "test-service-token")
	thumbReq.Header.Set("X-JClaw-Actor", "sunqinxue")
	thumbRes := httptest.NewRecorder()
	handler.ServeHTTP(thumbRes, thumbReq)
	if thumbRes.Code != http.StatusOK || !strings.Contains(thumbRes.Body.String(), `"variant":"thumbnail"`) {
		t.Fatalf("thumbnail status=%d body=%s", thumbRes.Code, thumbRes.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(thumbRes.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode thumbnail body: %v", err)
	}
	download, _ := body["download"].(map[string]any)
	thumbURL := stringFromAny(download["url"])
	if thumbURL == "" {
		t.Fatalf("thumbnail URL missing: %#v", body)
	}
	res, err := client.Get(thumbURL)
	if err != nil {
		t.Fatalf("get thumbnail: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("get thumbnail status=%d", res.StatusCode)
	}
	thumbnail, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read thumbnail: %v", err)
	}
	if got := int64FromAny(download["content_length"], 0); got != int64(len(thumbnail)) {
		t.Fatalf("thumbnail content_length=%d actual=%d body=%#v", got, len(thumbnail), body)
	}
	if stringFromAny(download["sha256"]) == "" || stringFromAny(download["cache_key"]) == "" {
		t.Fatalf("thumbnail cache identity missing: %#v", download)
	}
	if _, err := jpeg.Decode(bytes.NewReader(thumbnail)); err != nil {
		t.Fatalf("thumbnail is not jpeg: %v", err)
	}
}

func fileServiceJSONRequest(method string, target string, token string, actor string, body map[string]any) *http.Request {
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(method, target, strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Service-Token", token)
	req.Header.Set("X-JClaw-Actor", actor)
	return req
}

func validProductionResourceRuntimeConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	libraryDir := filepath.Join(dir, "library-uploads")
	if err := os.MkdirAll(libraryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return Config{
		Environment:           "production",
		SessionSecret:         "resource-session-secret",
		ResourceCredentialKey: "0123456789abcdef0123456789abcdef", // gitleaks:allow (test fixture)
		DatabaseURL:           "postgres://jclaw:secret@127.0.0.1:5432/jclaw?sslmode=disable",
		FileServiceToken:      "resource-file-service-token",
		FileRecordsFile:       filepath.Join(dir, "file-service-records.json"),
		LibraryDir:            libraryDir,
		FileS3Endpoint:        "http://127.0.0.1:8333",
		FileS3Region:          "us-east-1",
		FileS3Bucket:          "jclaw-files",
		FileS3AccessKeyID:     "jclaw-prod",
		FileS3SecretAccessKey: "jclaw-prod-secret",
		FileS3ForcePathStyle:  true,
	}
}

func clearResourceRuntimeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"JCLAW_ENV",
		"APP_ENV",
		"ENVIRONMENT",
		"JCLAW_DATABASE_URL",
		"DATABASE_URL",
		"JCLAW_RESOURCE_SESSION_SECRET",
		"JCLAW_AUTH_SESSION_SECRET",
		"DASHBOARD_SESSION_SECRET",
		"JCLAW_FILE_SERVICE_TOKEN",
		"FILE_SERVICE_TOKEN",
		"JCLAW_RESOURCE_CREDENTIAL_KEY",
		"JCLAW_RESOURCE_SECRET_KEY",
		"JCLAW_CREDENTIAL_ENCRYPTION_KEY",
		"JCLAW_RESOURCE_FILE_SERVICE_RECORDS_FILE",
		"FILE_SERVICE_DATABASE_URL",
		"FILE_SERVICE_S3_ENDPOINT",
		"FILE_SERVICE_S3_REGION",
		"FILE_SERVICE_S3_BUCKET",
		"FILE_SERVICE_S3_ACCESS_KEY_ID",
		"FILE_SERVICE_S3_SECRET_ACCESS_KEY",
		"FILE_SERVICE_S3_OBJECT_PREFIX",
		"FILE_SERVICE_STORAGE_PROVIDER",
		"JCLAW_LIBRARY_UPLOAD_DIR",
	} {
		t.Setenv(key, "")
	}
}

func addResourceWebSession(t *testing.T, r *http.Request, username string, roles string) {
	t.Helper()
	addResourceWebSessionClaims(t, r, username, roles, nil)
}

func addResourceWebSessionClaims(t *testing.T, r *http.Request, username string, roles string, claims map[string]any) {
	t.Helper()
	payload := map[string]any{
		"username": username,
		"roles":    roles,
		"exp":      time.Now().Add(time.Hour).UnixMilli(),
	}
	for key, value := range claims {
		payload[key] = value
	}
	r.AddCookie(&http.Cookie{
		Name:  requestauth.SessionCookieName,
		Value: signedResourceWebSessionToken(t, "test-secret", payload),
	})
}

func signedResourceWebSessionToken(t *testing.T, secret string, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	encodedBody := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encodedBody))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedBody + "." + sig
}

func contextBackground() context.Context {
	return context.Background()
}

type legacyReleaseNoteStore struct {
	list SystemDocList
	byID map[string]SystemDocRecord
}

func (s *legacyReleaseNoteStore) List(_ context.Context, _ SystemDocFilter) (SystemDocList, error) {
	return s.list, nil
}

func (s *legacyReleaseNoteStore) Create(_ context.Context, doc SystemDocRecord) (SystemDocRecord, error) {
	return doc, nil
}

func (s *legacyReleaseNoteStore) Update(_ context.Context, _ string, _ map[string]any, _ string) (SystemDocRecord, bool, error) {
	return SystemDocRecord{}, false, nil
}

func (s *legacyReleaseNoteStore) Delete(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (s *legacyReleaseNoteStore) Get(_ context.Context, id string) (SystemDocRecord, bool, error) {
	doc, ok := s.byID[strings.TrimSpace(id)]
	return doc, ok, nil
}

func TestSystemDocsWriteRequiresCapability(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	handler := svc.Routes()

	createReq := httptest.NewRequest(http.MethodPost, "/api/system-docs", strings.NewReader(`{"title":"Seed","category":"release_notes","content_md":"x","status":"published"}`))
	addResourceWebSession(t, createReq, "boss-user", "boss")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusOK {
		t.Fatalf("boss 应当能建：status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	body := createRes.Body.String()
	start := strings.Index(body, `"id":"`)
	if start < 0 {
		t.Fatalf("missing id body=%s", body)
	}
	start += len(`"id":"`)
	id := body[start : start+strings.Index(body[start:], `"`)]

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"新建", http.MethodPost, "/api/system-docs", `{"title":"员工发的全员广播","content_md":"x"}`},
		{"修改", http.MethodPut, "/api/system-docs/" + id, `{"title":"被员工改掉"}`},
		{"删除", http.MethodDelete, "/api/system-docs/" + id, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader
			if tc.body != "" {
				reader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, reader)
			addResourceWebSession(t, req, "member-user", "member")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden {
				t.Fatalf("member %s 系统文档应当 403，实际 status=%d body=%s", tc.name, res.Code, res.Body.String())
			}
		})
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/system-docs", nil)
	addResourceWebSession(t, listReq, "member-user", "member")
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK {
		t.Fatalf("普通员工应当能读系统文档，status=%d body=%s", listRes.Code, listRes.Body.String())
	}
}
