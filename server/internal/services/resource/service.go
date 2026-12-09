package resource

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

type Config struct {
	Environment               string
	Addr                      string
	ResourcesFile             string
	SystemDocsFile            string
	HarnessDir                string
	LibraryDir                string
	AuditFile                 string
	SessionSecret             string
	ResourceCredentialKey     string
	DatabaseDriver            string
	DatabaseURL               string
	FileServiceToken          string
	FileRecordsFile           string
	FileDatabaseURL           string
	FileMaxUploadBytes        int64
	FileDownloadRedirect      bool
	FileUploadURLTTLSeconds   int
	FileDownloadURLTTLSeconds int
	FilePendingTTLSeconds     int
	FileCleanupBatchSize      int
	FileS3Endpoint            string
	FileS3Region              string
	FileS3Bucket              string
	FileS3AccessKeyID         string
	FileS3SecretAccessKey     string
	FileS3ForcePathStyle      bool
	FileS3ObjectPrefix        string
	FileStorageProvider       string

	AuthURL string
}

type Service struct {
	config Config
	store  ResourceStore
	docs   SystemDocStore
	files  FileServiceStore
	signer FileServiceSigner
	rows   TableRowStore
	db     *sql.DB
	fileDB *sql.DB

	boundary *orgboundary.Resolver

	teamReadAllOverride func(username string) bool
}

func ConfigFromEnv() Config {
	dbConfig := database.ConfigFromEnv()
	environment := firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development")
	strictRuntime := isStrictRuntimeEnvironment(environment)
	harnessDir := env("JCLAW_RESOURCE_HARNESS_DIR", env("JCLAW_HARNESS_DIR", filepath.Join("apps", "harness")))
	fileServiceTokenFallback := "dev-file-service-token"
	fileRecordsFallback := filepath.Join("data", "file-service-records.json")
	fileS3EndpointFallback := "http://127.0.0.1:8333"
	fileS3RegionFallback := "us-east-1"
	fileS3BucketFallback := "jclaw-files"
	fileS3AccessKeyIDFallback := "jclaw-dev"
	fileS3SecretAccessKeyFallback := "jclaw-dev-secret"
	libraryDirFallback := filepath.Join(harnessDir, "data", "library-uploads")
	if strictRuntime {
		fileServiceTokenFallback = ""
		fileRecordsFallback = ""
		fileS3EndpointFallback = ""
		fileS3RegionFallback = ""
		fileS3BucketFallback = ""
		fileS3AccessKeyIDFallback = ""
		fileS3SecretAccessKeyFallback = ""
		libraryDirFallback = ""
	}
	return Config{
		Environment:    environment,
		Addr:           env("JCLAW_RESOURCE_ADDR", ":3462"),
		ResourcesFile:  env("JCLAW_RESOURCE_FILE", filepath.Join("data", "resources.json")),
		SystemDocsFile: env("JCLAW_SYSTEM_DOCS_FILE", filepath.Join("data", "system-docs.json")),
		HarnessDir:     harnessDir,
		LibraryDir:     env("JCLAW_LIBRARY_UPLOAD_DIR", libraryDirFallback),
		AuditFile:      env("JCLAW_RESOURCE_AUDIT_FILE", filepath.Join(harnessDir, "harness", "deploy-log", "events.jsonl")),
		SessionSecret:  firstEnv("JCLAW_RESOURCE_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		AuthURL:        env("JCLAW_AUTH_URL", "http://127.0.0.1:3463"),
		ResourceCredentialKey: firstEnv(
			"JCLAW_RESOURCE_CREDENTIAL_KEY",
			"JCLAW_RESOURCE_SECRET_KEY",
			"JCLAW_CREDENTIAL_ENCRYPTION_KEY",
		),
		DatabaseDriver: dbConfig.Driver,
		DatabaseURL:    dbConfig.URL,

		FileServiceToken:          firstNonEmpty(firstEnv("JCLAW_FILE_SERVICE_TOKEN", "FILE_SERVICE_TOKEN"), fileServiceTokenFallback),
		FileRecordsFile:           env("JCLAW_RESOURCE_FILE_SERVICE_RECORDS_FILE", fileRecordsFallback),
		FileDatabaseURL:           firstEnv("FILE_SERVICE_DATABASE_URL"),
		FileMaxUploadBytes:        int64Env("FILE_SERVICE_MAX_UPLOAD_BYTES", 5*1024*1024*1024),
		FileDownloadRedirect:      boolEnv("JCLAW_RESOURCE_DOWNLOAD_REDIRECT", true),
		FileUploadURLTTLSeconds:   intEnv("FILE_SERVICE_UPLOAD_URL_TTL_SECONDS", 900),
		FileDownloadURLTTLSeconds: intEnv("FILE_SERVICE_DOWNLOAD_URL_TTL_SECONDS", 300),
		FilePendingTTLSeconds:     intEnv("FILE_SERVICE_PENDING_TTL_SECONDS", 24*3600),
		FileCleanupBatchSize:      intEnv("FILE_SERVICE_CLEANUP_BATCH_SIZE", 100),
		FileS3Endpoint:            env("FILE_SERVICE_S3_ENDPOINT", fileS3EndpointFallback),
		FileS3Region:              env("FILE_SERVICE_S3_REGION", fileS3RegionFallback),
		FileS3Bucket:              env("FILE_SERVICE_S3_BUCKET", fileS3BucketFallback),
		FileS3AccessKeyID:         env("FILE_SERVICE_S3_ACCESS_KEY_ID", fileS3AccessKeyIDFallback),
		FileS3SecretAccessKey:     env("FILE_SERVICE_S3_SECRET_ACCESS_KEY", fileS3SecretAccessKeyFallback),
		FileS3ForcePathStyle:      boolEnv("FILE_SERVICE_S3_FORCE_PATH_STYLE", true),
		FileS3ObjectPrefix:        env("FILE_SERVICE_S3_OBJECT_PREFIX", ""),
		FileStorageProvider:       env("FILE_SERVICE_STORAGE_PROVIDER", "seaweedfs"),
	}
}

func New(config Config) (*Service, error) {
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	var err error
	var db *sql.DB
	var fileDB *sql.DB
	var store ResourceStore
	var docs SystemDocStore
	var files FileServiceStore
	var rowStore TableRowStore
	if strings.TrimSpace(config.DatabaseURL) != "" {
		dbConfig := database.ConfigFromEnv()
		dbConfig.Driver = firstNonEmpty(config.DatabaseDriver, dbConfig.Driver)
		dbConfig.URL = config.DatabaseURL
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		db, err = database.Open(ctx, dbConfig)
		if err != nil {
			return nil, err
		}
		store = NewSQLResourceStore(db)
		docs = NewSQLSystemDocStore(db)
		rowStore = NewSQLTableRowStore(db)
	} else {
		store = NewFileResourceStore(config.ResourcesFile)
		docs = NewFileSystemDocStore(config.SystemDocsFile)
		rowStore = NewMemoryTableRowStore()
	}
	if config.FileServiceToken == "" {
		config.FileServiceToken = "dev-file-service-token"
	}
	if config.FileMaxUploadBytes <= 0 {
		config.FileMaxUploadBytes = 5 * 1024 * 1024 * 1024
	}
	if config.FileUploadURLTTLSeconds <= 0 {
		config.FileUploadURLTTLSeconds = 900
	}
	if config.FileDownloadURLTTLSeconds <= 0 {
		config.FileDownloadURLTTLSeconds = 300
	}
	if config.FilePendingTTLSeconds <= 0 {
		config.FilePendingTTLSeconds = 24 * 3600
	}
	if config.FileCleanupBatchSize <= 0 {
		config.FileCleanupBatchSize = 100
	}
	if config.FileS3Endpoint == "" {
		config.FileS3Endpoint = "http://127.0.0.1:8333"
	}
	if config.FileS3Region == "" {
		config.FileS3Region = "us-east-1"
	}
	if config.FileS3Bucket == "" {
		config.FileS3Bucket = "jclaw-files"
	}
	if config.FileS3AccessKeyID == "" {
		config.FileS3AccessKeyID = "jclaw-dev"
	}
	if config.FileS3SecretAccessKey == "" {
		config.FileS3SecretAccessKey = "jclaw-dev-secret"
	}
	config.FileS3ObjectPrefix = normalizeFileServiceObjectPrefix(config.FileS3ObjectPrefix)
	if config.FileStorageProvider == "" {
		config.FileStorageProvider = "seaweedfs"
	}
	if strings.TrimSpace(config.FileDatabaseURL) != "" {
		fileDBConfig := database.ConfigFromEnv()
		fileDBConfig.Driver = firstNonEmpty(config.DatabaseDriver, fileDBConfig.Driver)
		fileDBConfig.URL = config.FileDatabaseURL
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		fileDB, err = database.Open(ctx, fileDBConfig)
		if err != nil {
			if db != nil {
				_ = db.Close()
			}
			return nil, err
		}
		if err := ensureFileServiceSchema(ctx, fileDB); err != nil {
			_ = fileDB.Close()
			if db != nil {
				_ = db.Close()
			}
			return nil, err
		}
		files = NewSQLFileServiceStore(fileDB)
	} else {
		files = NewFileServiceStore(config.FileRecordsFile)
	}
	signer := NewS3FileServiceSigner(S3FileServiceConfig{
		Endpoint:        config.FileS3Endpoint,
		Region:          config.FileS3Region,
		Bucket:          config.FileS3Bucket,
		AccessKeyID:     config.FileS3AccessKeyID,
		SecretAccessKey: config.FileS3SecretAccessKey,
		ForcePathStyle:  config.FileS3ForcePathStyle,
	})
	svc := &Service{config: config, store: store, docs: docs, files: files, signer: signer, rows: rowStore, db: db, fileDB: fileDB, boundary: orgboundary.New(db)}
	if db != nil {
		if err := svc.requireRuntimeTables(context.Background()); err != nil {
			if fileDB != nil {
				_ = fileDB.Close()
			}
			_ = db.Close()
			return nil, err
		}
	}
	return svc, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	mux.HandleFunc("/api/resource/compat", s.guardTaskOnly(s.handleCompat))

	mux.HandleFunc("/api/resource-folders", s.guardTaskOnly(s.handleFoldersRoot))
	mux.HandleFunc("/api/resource-folders/", s.guardTaskOnly(s.handleFoldersNested))
	mux.HandleFunc("/api/resources", s.guardTaskOnly(s.handleResourcesRoot))

	mux.HandleFunc("/api/resources/files/upload", s.guardTaskOnly(s.handleBrowserFileUpload))
	mux.HandleFunc("/api/resources/files/presign-upload", s.guardTaskOnly(s.handleBrowserPresignUpload))
	mux.HandleFunc("/api/resources/files/", s.guardTaskOnly(s.handleBrowserFileDownload))
	mux.HandleFunc("/api/resources/open/", s.handleDatasetOpenAPI)
	mux.HandleFunc("/api/resources/", s.handleResourcesNested)
	mux.HandleFunc("/api/system-docs", s.webSessionOnly(s.handleSystemDocsRoot))
	mux.HandleFunc("/api/system-docs/", s.handleSystemDocsNested)
	mux.HandleFunc("/api/release-notes", s.webSessionOnly(s.handleReleaseNotes))
	mux.HandleFunc("/api/library/documents", s.handleLibraryDocumentsRoot)
	mux.HandleFunc("/api/library/documents/", s.handleLibraryDocumentsNested)
	mux.HandleFunc("/api/library/files/", s.handleLibraryFilesNested)
	mux.HandleFunc("/v1/files/presign-upload", s.handleFileServicePresignUpload)
	mux.HandleFunc("/v1/files/multipart/initiate", s.handleFileServiceMultipartInitiate)
	mux.HandleFunc("/v1/files/", s.handleFileServiceNested)
	mux.HandleFunc("/v1/admin/cleanup-pending", s.handleFileServiceCleanupPending)
	return mux
}

func (s *Service) Close() error {
	var first error
	if s.db != nil {
		first = s.db.Close()
	}
	if s.fileDB != nil {
		if err := s.fileDB.Close(); first == nil {
			first = err
		}
	}
	return first
}

func resourceBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-resource",
		Name:        "JClaw Resource",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "Resource domain facade for library documents, secure resources and system documentation.",
		Health:      "/healthz",
		Entry:       "/api/resource/compat",
		Menus: []manifest.MenuItem{
			{Key: "resource.library", Label: "资料库", Path: "/api/library/documents", Icon: "library", Permission: "resource.read", Order: 10, UIPath: "/vue/library", UISection: "content"},
			{Key: "resource.records", Label: "凭据库", Path: "/api/resources", Icon: "folder-open", Permission: "resource.read", Order: 20, UIPath: "/vue/admin?tab=vault", UISection: "content"},
			{Key: "resource.system-docs", Label: "系统说明", Path: "/api/system-docs", Icon: "book-open", Permission: "resource.read", Order: 40, UIPath: "/vue/admin?tab=system-docs", UISection: "content"},
			{Key: "resource.release-notes", Label: "发布说明", Path: "/api/release-notes", Icon: "newspaper", Permission: "resource.read", Order: 50, UIPath: "/vue/admin?tab=system-docs", UISection: "content"},
		},
		Permissions: []manifest.Permission{
			{Key: "resource.read", Label: "查看资料库"},
			{Key: "resource.write", Label: "编辑资料库"},
			{Key: "resource.reveal", Label: "查看加密内容"},
			{Key: "resource.admin", Label: "资料库管理"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"resource.created",
				"resource.updated",
				"resource.deleted",
				"library.document_uploaded",
				"system_doc.updated",
			},
			Subscribes: []string{
				"user.updated",
				"task.completed",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return manifest.LoadRuntime(resourceBaseManifest(), "JCLAW_RESOURCE_MANIFEST_FILE")
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-resource",
		"mode":    "go-resource-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-resource",
		"mode":    "go-resource-owned",
		"next": []string{
			"Move encrypted reveal flow to Go vault abstraction.",
			"Move library document metadata and files into managed storage.",
			"Move system docs into versioned resource records.",
			"Expose file preview contracts for image, video, PDF, Word and Markdown.",
		},
	})
}

func (s *Service) handleResourcesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
		typeQuery := strings.TrimSpace(r.URL.Query().Get("type"))
		filter := ResourceFilter{
			Query:    strings.TrimSpace(r.URL.Query().Get("q")),
			Category: normalizeResourceCategory(r.URL.Query().Get("category")),
			Type:     normalizeResourceType(typeQuery),

			Summary: strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("fields")), "summary"),
		}
		if r.URL.Query().Get("category") == "" {
			filter.Category = ""
		}
		if typeQuery != "" && filter.Type == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid resource type"})
			return
		}
		resources, err := s.store.List(r.Context(), filter)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		principal, _ := s.resourcePrincipalFromRequest(r)

		matched := resources
		resources = s.newResolver(r.Context()).readableResourcesResolved(resources, principal)

		withheld, withheldByType := withheldResourceCounts(matched, resources, principal)
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("row_storage_only")), "true") || strings.TrimSpace(r.URL.Query().Get("row_storage_only")) == "1" {
			filtered := resources[:0]
			for _, resource := range resources {
				if isRowStorageDataset(resource) {
					filtered = append(filtered, resource)
				}
			}
			resources = filtered
		}

		if r.URL.Query().Has("folder_id") {
			want := strings.TrimSpace(r.URL.Query().Get("folder_id"))
			filtered := resources[:0]
			for _, res := range resources {
				if res.FolderID == want {
					filtered = append(filtered, res)
				}
			}
			resources = filtered
		}
		response := map[string]any{"resources": resources, "count": len(resources), "viewer": principal.Username, "withheld_count": withheld, "withheld_by_type": withheldByType}
		if filter.Summary {

			response["fields"] = "summary"
		}
		writeJSON(w, http.StatusOK, response)
	case http.MethodPost:
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
		principal, ok := s.resourcePrincipalFromRequest(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		payload, err := resourcePayloadFromWriteBody(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		effectiveAt, err := resourceTimeFromWriteBody(body, "effective_at", "effectiveAt", "effectiveat")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "effective_at must be RFC3339 or YYYY-MM-DD: " + err.Error()})
			return
		}
		expiresAt, err := resourceTimeFromWriteBody(body, "expires_at", "expiresAt", "expiresat")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expires_at must be RFC3339 or YYYY-MM-DD: " + err.Error()})
			return
		}
		secret := strings.TrimSpace(stringFrom(body, "secret_payload"))
		record := ResourceRecord{
			Category:    stringFrom(body, "category"),
			Type:        stringFrom(body, "type"),
			Title:       strings.TrimSpace(stringFrom(body, "title")),
			Summary:     truncate(stringFrom(body, "summary"), 500),
			Details:     truncate(stringFrom(body, "details"), 4000),
			Owner:       principal.Username,
			Visibility:  firstString(stringFrom(body, "visibility"), visibilityInherit),
			FolderID:    strings.TrimSpace(stringFrom(body, "folder_id")),
			Tags:        toStringSlice(body["tags"]),
			ACL:         aclFromBody(body["acl"]),
			HasSecret:   secret != "",
			Metadata:    mapFromAny(body["metadata"]),
			Payload:     payload,
			EffectiveAt: effectiveAt,
			ExpiresAt:   expiresAt,
		}
		if record.Metadata == nil {
			record.Metadata = map[string]any{}
		}
		if record.FolderID != "" {
			parent, found, err := s.getFolder(r.Context(), record.FolderID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !s.newResolver(r.Context()).canReadFolderResolved(parent, principal) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
				return
			}
		}
		if secret != "" {
			protected, err := s.protectResourceCredential(secret)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			record.Metadata["secret_payload"] = protected
		}
		if record.Title == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "title 必填"})
			return
		}

		if isRowStorageDataset(record) && boolish(record.Payload["company_table"]) && !s.requestIsDatasetAdmin(r, principal) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "company tables require admin or boss role"})
			return
		}
		if err := s.validateResourceRecordForWrite(r.Context(), record); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if s.resourceGrantGateFailed(w, r, record.Visibility, record.ACL, record.Payload) {
			return
		}
		created, err := s.store.Create(r.Context(), record)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "resource": created})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleResourcesNested(w http.ResponseWriter, r *http.Request) {
	var ok bool
	r, ok = s.webSessionRequest(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/resources/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	if rest == "audit" {
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
		s.handleResourcesAudit(w, r)
		return
	}
	if rest == "dataset-permissions" {
		s.handleDatasetPermissions(w, r)
		return
	}
	if rest == "bulk-import" {
		s.handleResourceBulkImport(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[1] == "reveal" {
		s.handleResourceReveal(w, r, parts[0])
		return
	}
	if len(parts) >= 2 && len(parts) <= 3 && parts[1] == "rows" {
		s.handleResourceRows(w, r, parts)
		return
	}
	if len(parts) >= 2 && len(parts) <= 3 && parts[1] == "tokens" {
		principal, ok := s.resourcePrincipalFromRequest(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
			return
		}
		record, found, err := s.store.Get(r.Context(), parts[0])
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found || !s.newResolver(r.Context()).canReadResolved(record, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.handleDatasetTokens(w, r, record, principal, parts)
		return
	}
	if len(parts) != 1 {
		http.NotFound(w, r)
		return
	}
	principal, ok := s.resourcePrincipalFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	id := parts[0]
	resolver := s.newResolver(r.Context())
	switch r.Method {
	case http.MethodGet:
		record, found, err := s.store.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found || !resolver.canReadResolved(record, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resource": record})
	case http.MethodPut, http.MethodPatch:
		current, found, err := s.store.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found || !resolver.canEditResolved(current, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		body, err = s.protectResourceCredentialPatch(body)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		body, err = normalizeResourceWritePatch(body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if folderID, hasFolder := body["folder_id"]; hasFolder && strings.TrimSpace(stringFromAny(folderID)) != "" {
			parent, parentFound, parentErr := s.getFolder(r.Context(), strings.TrimSpace(stringFromAny(folderID)))
			if parentErr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": parentErr.Error()})
				return
			}
			if !parentFound || !resolver.canReadFolderResolved(parent, principal) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
				return
			}
		}

		if isRowStorageDataset(current) {
			if payload, ok := body["payload"].(map[string]any); ok && !boolish(payload["row_storage"]) {
				payload["row_storage"] = true
			}
		}
		candidate := applyResourcePatch(current, body)

		if isRowStorageDataset(current) || isRowStorageDataset(candidate) {
			oldFlag := boolish(current.Payload["company_table"])
			newFlag := boolish(candidate.Payload["company_table"])
			if oldFlag != newFlag && !s.requestIsDatasetAdmin(r, principal) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "company table flag requires admin or boss role"})
				return
			}
		}
		if err := s.validateResourceRecordForWrite(r.Context(), candidate); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if s.resourceGrantGateFailed(w, r, candidate.Visibility, candidate.ACL, candidate.Payload) {
			return
		}
		record, found, err := s.store.Update(r.Context(), id, body)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resource": record})
	case http.MethodDelete:
		current, found, err := s.store.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found || !resolver.canEditResolved(current, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}

		if isRowStorageDataset(current) {
			purgedRows := 0
			if s.db != nil {
				n, err := s.deleteDatasetTx(r.Context(), id)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "彻底删除失败,已整体回滚(表和数据完好,可重试): " + err.Error()})
					return
				}
				purgedRows = n
			} else {
				if err := s.revokeAllDatasetTokens(r.Context(), id); err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "吊销 token 失败,删除已中止(数据完好,可重试): " + err.Error()})
					return
				}
				deleted, err := s.store.Delete(r.Context(), id)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				if !deleted {
					writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
					return
				}
				if n, err := s.rows.HardDeleteAll(r.Context(), id); err != nil {
					log.Printf("dataset %s rows purge failed (orphan rows, unreachable via API): %v", id, err)
				} else {
					purgedRows = n
				}
			}
			s.auditRowEvent("resource.dataset.delete", id, "", principal.Username, map[string]any{"rows_purged": purgedRows, "title": current.Title})
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
			return
		}
		deleted, err := s.store.Delete(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !deleted {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleSystemDocsRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/system-docs" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		list, err := s.docs.List(r.Context(), SystemDocFilter{
			Query:    r.URL.Query().Get("q"),
			Category: r.URL.Query().Get("category"),
			Status:   r.URL.Query().Get("status"),
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:

		identity, ok := s.requireSystemDocWrite(w, r)
		if !ok {
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		doc, err := s.docs.Create(r.Context(), SystemDocRecord{
			Title:       stringFrom(body, "title"),
			Category:    stringFrom(body, "category"),
			Summary:     stringFrom(body, "summary"),
			ContentMD:   stringFrom(body, "content_md"),
			Version:     stringFrom(body, "version"),
			ReleaseDate: stringFrom(body, "release_date"),
			Status:      stringFrom(body, "status"),
			Tags:        toStringSlice(body["tags"]),
			CreatedBy:   firstString(identity.Username, "dashboard"),
			UpdatedBy:   firstString(identity.Username, "dashboard"),
		})
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "doc": doc, "push": nil, "push_error": ""})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleSystemDocsNested(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/system-docs/"), "/")
	if id == "" {
		http.NotFound(w, r)
		return
	}

	identity, ok := s.requireSystemDocWrite(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		doc, found, err := s.docs.Update(r.Context(), id, body, firstString(identity.Username, "dashboard"))
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusOK, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "doc": doc, "push": nil, "push_error": ""})
	case http.MethodDelete:
		deleted, err := s.docs.Delete(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !deleted {
			writeJSON(w, http.StatusOK, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleReleaseNotes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	limit := intQuery(r, "limit", 10, 1, 50)
	noteID := strings.TrimSpace(r.URL.Query().Get("id"))
	if noteID != "" {
		doc, found, err := s.docs.Get(r.Context(), noteID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		notes := []SystemDocRecord{}
		if found && isReleaseNoteDoc(doc) && normalizeSystemDocStatus(doc.Status, "") == "published" {
			notes = append(notes, doc)
		}
		latestID := any(nil)
		latestUpdatedAt := any(nil)
		if len(notes) > 0 {
			latestID = notes[0].ID
			latestUpdatedAt = firstString(notes[0].UpdatedAt, notes[0].CreatedAt)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"notes":             notes,
			"count":             len(notes),
			"latest_id":         latestID,
			"latest_updated_at": latestUpdatedAt,
		})
		return
	}
	list, err := s.docs.List(r.Context(), SystemDocFilter{
		Category: string(SystemDocCategoryReleaseNotes),
		Status:   "published",
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	notes := []SystemDocRecord{}
	for _, doc := range list.Docs {
		if !isReleaseNoteDoc(doc) || normalizeSystemDocStatus(doc.Status, "") != "published" {
			continue
		}
		notes = append(notes, doc)
		if len(notes) >= limit {
			break
		}
	}
	latestID := any(nil)
	latestUpdatedAt := any(nil)
	if len(notes) > 0 {
		latestID = notes[0].ID
		latestUpdatedAt = firstString(notes[0].UpdatedAt, notes[0].CreatedAt)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"notes":             notes,
		"count":             len(notes),
		"latest_id":         latestID,
		"latest_updated_at": latestUpdatedAt,
	})
}

func readJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	return body, true
}

func stringFrom(body map[string]any, key string) string {
	if body == nil || body[key] == nil {
		return ""
	}
	if value, ok := body[key].(string); ok {
		return value
	}
	return ""
}

func aclFromBody(value any) map[string]any {
	if acl, ok := value.(map[string]any); ok {
		return acl
	}
	return map[string]any{}
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func intQuery(r *http.Request, key string, fallback int, min int, max int) int {
	value := fallback
	if raw := strings.TrimSpace(r.URL.Query().Get(key)); raw != "" {
		var parsed int
		if _, err := fmt.Sscanf(raw, "%d", &parsed); err == nil {
			value = parsed
		}
	}
	if value < min {
		value = min
	}
	if value > max {
		value = max
	}
	return value
}

func isReleaseNoteDoc(doc SystemDocRecord) bool {
	if normalizeSystemDocCategory(doc.Category) == string(SystemDocCategoryReleaseNotes) {
		return true
	}
	for _, tag := range doc.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "更新说明" || strings.EqualFold(tag, "release-note") || strings.EqualFold(tag, "release-notes") {
			return true
		}
	}
	return false
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
