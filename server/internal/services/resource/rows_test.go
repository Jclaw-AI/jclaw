package resource

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newRowsTestService(t *testing.T) (*Service, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:         filepath.Join(dir, "resources.json"),
		SystemDocsFile:        filepath.Join(dir, "system-docs.json"),
		AuditFile:             filepath.Join(dir, "events.jsonl"),
		SessionSecret:         "test-secret",
		ResourceCredentialKey: "0123456789abcdef0123456789abcdef", // gitleaks:allow (test fixture)
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	return svc, svc.Routes()
}

func rowsTestDatasetBody(visibility string, extraACL map[string]any) string {
	acl := map[string]any{}
	for k, v := range extraACL {
		acl[k] = v
	}
	body := map[string]any{
		"title": "客户信息", "type": "table", "visibility": visibility, "acl": acl,
		"payload": map[string]any{
			"row_storage": true,
			"columns": []map[string]any{
				{"key": "name", "label": "客户名", "type": "text", "required": true},
				{"key": "area", "label": "区域", "type": "select", "options": []string{"北区", "中央区"}},
				{"key": "budget", "label": "预算", "type": "number"},
				{"key": "code", "label": "编号", "type": "text", "unique": true},
			},
		},
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func createRowsDataset(t *testing.T, handler http.Handler, visibility string, extraACL map[string]any) string {
	t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(rowsTestDatasetBody(visibility, extraACL)))
	addResourceWebSession(t, req, "boss1", "admin")
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("create dataset status=%d body=%s", res.Code, res.Body.String())
	}
	var parsed struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil || parsed.Resource.ID == "" {
		t.Fatalf("create dataset: cannot parse id from %s", res.Body.String())
	}
	return parsed.Resource.ID
}

func postRow(t *testing.T, handler http.Handler, datasetID, username, roles, data string) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/resources/"+datasetID+"/rows", strings.NewReader(data))
	addResourceWebSession(t, req, username, roles)
	handler.ServeHTTP(res, req)
	return res
}

func rowIDFrom(t *testing.T, res *httptest.ResponseRecorder) string {
	t.Helper()
	var parsed struct {
		Row struct {
			ID string `json:"id"`
		} `json:"row"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil || parsed.Row.ID == "" {
		t.Fatalf("cannot parse row id from %s", res.Body.String())
	}
	return parsed.Row.ID
}

func TestDatasetCreateRequiresAdmin(t *testing.T) {
	_, handler := newRowsTestService(t)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(rowsTestDatasetBody("private", nil)))
	addResourceWebSession(t, req, "staff1", "")
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("anyone can create personal dataset, got %d body=%s", res.Code, res.Body.String())
	}

	companyBody := strings.Replace(rowsTestDatasetBody("company", nil), `"row_storage":true`, `"row_storage":true,"company_table":true`, 1)
	coStaff := httptest.NewRecorder()
	coStaffReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(companyBody))
	addResourceWebSession(t, coStaffReq, "staff1", "")
	handler.ServeHTTP(coStaff, coStaffReq)
	if coStaff.Code != http.StatusForbidden {
		t.Fatalf("staff company table should be 403, got %d body=%s", coStaff.Code, coStaff.Body.String())
	}
	coBoss := httptest.NewRecorder()
	coBossReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(companyBody))
	addResourceWebSession(t, coBossReq, "boss1", "admin")
	handler.ServeHTTP(coBoss, coBossReq)
	if coBoss.Code != http.StatusCreated {
		t.Fatalf("admin company table create: %d body=%s", coBoss.Code, coBoss.Body.String())
	}

	plain := httptest.NewRecorder()
	plainBody := `{"title":"小清单","type":"table","visibility":"private","payload":{"columns":[{"key":"a","label":"A"}],"rows":[{"a":"1"}]}}`
	plainReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(plainBody))
	addResourceWebSession(t, plainReq, "staff1", "")
	handler.ServeHTTP(plain, plainReq)
	if plain.Code != http.StatusCreated {
		t.Fatalf("plain table create should stay open, got %d body=%s", plain.Code, plain.Body.String())
	}
	rowStorageList := httptest.NewRecorder()
	rowStorageListReq := httptest.NewRequest(http.MethodGet, "/api/resources?type=table&row_storage_only=true", nil)
	addResourceWebSession(t, rowStorageListReq, "staff1", "")
	handler.ServeHTTP(rowStorageList, rowStorageListReq)
	if rowStorageList.Code != http.StatusOK || !strings.Contains(rowStorageList.Body.String(), `"row_storage":true`) || strings.Contains(rowStorageList.Body.String(), `"title":"小清单"`) {
		t.Fatalf("row-storage-only list status=%d body=%s", rowStorageList.Code, rowStorageList.Body.String())
	}

	inline := httptest.NewRecorder()
	inlineBody := `{"title":"内联","type":"table","visibility":"private","payload":{"row_storage":true,"columns":[{"key":"a","label":"A"}],"rows":[{"a":"1"}]}}`
	inlineReq := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(inlineBody))
	addResourceWebSession(t, inlineReq, "boss1", "admin")
	handler.ServeHTTP(inline, inlineReq)
	if inline.Code != http.StatusBadRequest {
		t.Fatalf("row_storage with inline rows should be 400, got %d body=%s", inline.Code, inline.Body.String())
	}
}

func TestDatasetRowCRUDAndValidation(t *testing.T) {
	_, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "private", nil)

	for _, bad := range []struct{ name, data, want string }{
		{"missing required", `{"data":{"area":"北区"}}`, "必填"},
		{"bad number", `{"data":{"name":"田中","budget":"未定"}}`, "数字"},
		{"bad select", `{"data":{"name":"田中","area":"西区"}}`, "之一"},
	} {
		res := postRow(t, handler, id, "boss1", "admin", bad.data)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), bad.want) {
			t.Fatalf("%s: want 400 with %q, got %d body=%s", bad.name, bad.want, res.Code, res.Body.String())
		}
	}

	created := postRow(t, handler, id, "boss1", "admin", `{"data":{"name":"田中太郎","area":"北区","budget":"4,800","code":"C001"}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("valid row create: %d body=%s", created.Code, created.Body.String())
	}
	rowID := rowIDFrom(t, created)
	if !strings.Contains(created.Body.String(), `"budget":4800`) {
		t.Fatalf("number should be normalized (comma stripped): %s", created.Body.String())
	}
	get := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows/"+rowID, nil)
	addResourceWebSession(t, getReq, "boss1", "admin")
	handler.ServeHTTP(get, getReq)
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"resource_id":"`+id+`"`) ||
		!strings.Contains(get.Body.String(), `"id":"`+rowID+`"`) {
		t.Fatalf("row detail must bind resource and row IDs: %d body=%s", get.Code, get.Body.String())
	}

	dup := postRow(t, handler, id, "boss1", "admin", `{"data":{"name":"佐藤","code":"C001"}}`)
	if dup.Code != http.StatusBadRequest || !strings.Contains(dup.Body.String(), "相同值") {
		t.Fatalf("unique conflict: want 400, got %d body=%s", dup.Code, dup.Body.String())
	}

	patch := httptest.NewRecorder()
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id+"/rows/"+rowID, strings.NewReader(`{"data":{"budget":"5200"}}`))
	addResourceWebSession(t, patchReq, "boss1", "admin")
	handler.ServeHTTP(patch, patchReq)
	if patch.Code != http.StatusOK || !strings.Contains(patch.Body.String(), `"budget":5200`) || !strings.Contains(patch.Body.String(), "田中太郎") {
		t.Fatalf("patch merge: %d body=%s", patch.Code, patch.Body.String())
	}

	del := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/resources/"+id+"/rows/"+rowID, nil)
	addResourceWebSession(t, delReq, "boss1", "admin")
	handler.ServeHTTP(del, delReq)
	if del.Code != http.StatusOK {
		t.Fatalf("delete row: %d body=%s", del.Code, del.Body.String())
	}
	list := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows", nil)
	addResourceWebSession(t, listReq, "boss1", "admin")
	handler.ServeHTTP(list, listReq)
	if !strings.Contains(list.Body.String(), `"total":0`) {
		t.Fatalf("deleted row should not appear: %s", list.Body.String())
	}
}

func TestDatasetRowsPaginationFilterSort(t *testing.T) {
	_, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "private", nil)
	areas := []string{"北区", "中央区", "北区", "中央区", "北区"}
	for i, area := range areas {
		res := postRow(t, handler, id, "boss1", "admin",
			fmt.Sprintf(`{"data":{"name":"客户%d","area":"%s","code":"K%03d"}}`, i+1, area, i+1))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed row %d: %d body=%s", i, res.Code, res.Body.String())
		}
	}

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		u := "/api/resources/" + id + "/rows?limit=2"
		if cursor != "" {
			u += "&cursor=" + cursor
		}
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, u, nil)
		addResourceWebSession(t, req, "boss1", "admin")
		handler.ServeHTTP(res, req)
		var parsed struct {
			ResourceID string `json:"resource_id"`
			Rows       []struct {
				ID string `json:"id"`
			} `json:"rows"`
			Total      int    `json:"total"`
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("page parse: %v body=%s", err, res.Body.String())
		}
		if parsed.Total != 5 {
			t.Fatalf("total want 5 got %d", parsed.Total)
		}
		if parsed.ResourceID != id {
			t.Fatalf("resource_id want %s got %s", id, parsed.ResourceID)
		}
		for _, row := range parsed.Rows {
			if seen[row.ID] {
				t.Fatalf("duplicate row across pages: %s", row.ID)
			}
			seen[row.ID] = true
		}
		pages++
		if parsed.NextCursor == "" {
			break
		}
		cursor = parsed.NextCursor
		if pages > 5 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 5 || pages != 3 {
		t.Fatalf("want 5 rows over 3 pages, got %d rows %d pages", len(seen), pages)
	}

	filtered := httptest.NewRecorder()
	filterReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows?filter%5Barea%5D=北区", nil)
	addResourceWebSession(t, filterReq, "boss1", "admin")
	handler.ServeHTTP(filtered, filterReq)
	var f struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(filtered.Body.Bytes(), &f)
	if f.Total != 3 {
		t.Fatalf("filter area=北区 want 3 got %d body=%s", f.Total, filtered.Body.String())
	}

	sorted := httptest.NewRecorder()
	sortReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows?sort=name&order=desc&limit=1", nil)
	addResourceWebSession(t, sortReq, "boss1", "admin")
	handler.ServeHTTP(sorted, sortReq)
	if !strings.Contains(sorted.Body.String(), "客户5") {
		t.Fatalf("sort desc first should be 客户5: %s", sorted.Body.String())
	}
}

func TestDatasetRowWriterPermissions(t *testing.T) {
	_, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "company", map[string]any{"row_writers": []string{"staff1"}})

	bossRow := postRow(t, handler, id, "boss1", "admin", `{"data":{"name":"老板的行","code":"B001"}}`)
	if bossRow.Code != http.StatusCreated {
		t.Fatalf("boss row: %d body=%s", bossRow.Code, bossRow.Body.String())
	}
	bossRowID := rowIDFrom(t, bossRow)

	staffRow := postRow(t, handler, id, "staff1", "", `{"data":{"name":"员工的行","code":"S001"}}`)
	if staffRow.Code != http.StatusCreated {
		t.Fatalf("row_writer create: %d body=%s", staffRow.Code, staffRow.Body.String())
	}
	staffRowID := rowIDFrom(t, staffRow)

	own := httptest.NewRecorder()
	ownReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id+"/rows/"+staffRowID, strings.NewReader(`{"data":{"name":"员工改自己的"}}`))
	addResourceWebSession(t, ownReq, "staff1", "")
	handler.ServeHTTP(own, ownReq)
	if own.Code != http.StatusOK {
		t.Fatalf("row_writer edit own row: %d body=%s", own.Code, own.Body.String())
	}

	other := httptest.NewRecorder()
	otherReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id+"/rows/"+bossRowID, strings.NewReader(`{"data":{"name":"越权"}}`))
	addResourceWebSession(t, otherReq, "staff1", "")
	handler.ServeHTTP(other, otherReq)
	if other.Code != http.StatusForbidden {
		t.Fatalf("row_writer edit others' row should be 403: %d body=%s", other.Code, other.Body.String())
	}

	reader := postRow(t, handler, id, "staff2", "", `{"data":{"name":"读者写入","code":"R001"}}`)
	if reader.Code != http.StatusForbidden {
		t.Fatalf("reader create row should be 403: %d body=%s", reader.Code, reader.Body.String())
	}
	readerList := httptest.NewRecorder()
	readerListReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows", nil)
	addResourceWebSession(t, readerListReq, "staff2", "")
	handler.ServeHTTP(readerList, readerListReq)
	if readerList.Code != http.StatusOK || !strings.Contains(readerList.Body.String(), `"total":2`) {
		t.Fatalf("company reader should list rows: %d body=%s", readerList.Code, readerList.Body.String())
	}

	privateID := createRowsDataset(t, handler, "private", nil)
	stranger := httptest.NewRecorder()
	strangerReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+privateID+"/rows", nil)
	addResourceWebSession(t, strangerReq, "staff2", "")
	handler.ServeHTTP(stranger, strangerReq)
	if stranger.Code != http.StatusNotFound {
		t.Fatalf("stranger rows list should be 404: %d body=%s", stranger.Code, stranger.Body.String())
	}
}

func TestDatasetBulkImportAndExport(t *testing.T) {
	_, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "private", nil)

	bulk := httptest.NewRecorder()
	bulkBody := `{"mode":"append","rows":[
		{"name":"田中","area":"北区","budget":"4800","code":"C001"},
		{"name":"","area":"北区","code":"C002"},
		{"name":"佐藤","budget":"abc","code":"C003"},
		{"name":"铃木","area":"中央区","budget":"3200","code":"C001"}
	]}`
	bulkReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/rows/bulk", strings.NewReader(bulkBody))
	addResourceWebSession(t, bulkReq, "boss1", "admin")
	handler.ServeHTTP(bulk, bulkReq)
	var parsed struct {
		Inserted int `json:"inserted"`
		Failed   []struct {
			Row    int    `json:"row"`
			Reason string `json:"reason"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(bulk.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("bulk parse: %v body=%s", err, bulk.Body.String())
	}

	if parsed.Inserted != 1 || len(parsed.Failed) != 3 {
		t.Fatalf("bulk want inserted=1 failed=3, got %d/%d body=%s", parsed.Inserted, len(parsed.Failed), bulk.Body.String())
	}

	export := httptest.NewRecorder()
	exportReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+id+"/rows/export", nil)
	addResourceWebSession(t, exportReq, "boss1", "admin")
	handler.ServeHTTP(export, exportReq)
	csvBody := export.Body.String()
	if export.Code != http.StatusOK || !strings.Contains(csvBody, "客户名") || !strings.Contains(csvBody, "田中") {
		t.Fatalf("export csv: %d body=%s", export.Code, csvBody)
	}
	if !strings.Contains(export.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export content-type: %s", export.Header().Get("Content-Type"))
	}
}

func TestRowsAPIRejectsNonDataset(t *testing.T) {
	_, handler := newRowsTestService(t)
	res := httptest.NewRecorder()
	body := `{"title":"普通表","type":"table","visibility":"private","payload":{"columns":[{"key":"a","label":"A"}],"rows":[{"a":"1"}]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/resources", strings.NewReader(body))
	addResourceWebSession(t, req, "boss1", "admin")
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("plain table create: %d body=%s", res.Code, res.Body.String())
	}
	var parsed struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	_ = json.Unmarshal(res.Body.Bytes(), &parsed)

	rows := httptest.NewRecorder()
	rowsReq := httptest.NewRequest(http.MethodGet, "/api/resources/"+parsed.Resource.ID+"/rows", nil)
	addResourceWebSession(t, rowsReq, "boss1", "admin")
	handler.ServeHTTP(rows, rowsReq)
	if rows.Code != http.StatusBadRequest {
		t.Fatalf("rows API on non-dataset should be 400: %d body=%s", rows.Code, rows.Body.String())
	}
}

func TestDatasetPermissionsProbe(t *testing.T) {
	_, handler := newRowsTestService(t)
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/resources/dataset-permissions", nil)
	addResourceWebSession(t, req, "boss1", "admin")
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"can_company":true`) {
		t.Fatalf("admin probe: %d %s", res.Code, res.Body.String())
	}
	res2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/resources/dataset-permissions", nil)
	addResourceWebSession(t, req2, "staff1", "")
	handler.ServeHTTP(res2, req2)

	if res2.Code != http.StatusOK || !strings.Contains(res2.Body.String(), `"can_company":false`) || !strings.Contains(res2.Body.String(), `"can_create":true`) {
		t.Fatalf("staff probe: %d %s", res2.Code, res2.Body.String())
	}
}

func TestDatasetOpenAPITokens(t *testing.T) {
	_, handler := newRowsTestService(t)

	id := createRowsDataset(t, handler, "company", nil)
	seed := postRow(t, handler, id, "boss1", "admin", `{"data":{"name":"田中","code":"T1"}}`)
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed: %d %s", seed.Code, seed.Body.String())
	}

	forbidden := httptest.NewRecorder()
	forbiddenReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/tokens", strings.NewReader(`{"mode":"read"}`))
	addResourceWebSession(t, forbiddenReq, "staff1", "")
	handler.ServeHTTP(forbidden, forbiddenReq)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("staff token create should be 403, got %d", forbidden.Code)
	}

	mk := func(mode string) (tokenID, plaintext string) {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/tokens", strings.NewReader(`{"mode":"`+mode+`","label":"测试"}`))
		addResourceWebSession(t, req, "boss1", "admin")
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusCreated {
			t.Fatalf("create %s token: %d %s", mode, res.Code, res.Body.String())
		}
		var parsed struct {
			Token struct {
				ID string `json:"id"`
			} `json:"token"`
			Plaintext string `json:"plaintext"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &parsed)
		if parsed.Plaintext == "" || !strings.HasPrefix(parsed.Plaintext, "dst_") {
			t.Fatalf("plaintext missing: %s", res.Body.String())
		}
		return parsed.Token.ID, parsed.Plaintext
	}
	_, readTok := mk("read")
	writeID, writeTok := mk("write")

	openGet := func(tok string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/resources/open/"+id+"/rows", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		handler.ServeHTTP(res, req)
		return res
	}

	if res := openGet(readTok); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "田中") {
		t.Fatalf("open read: %d %s", res.Code, res.Body.String())
	}

	noAuth := httptest.NewRecorder()
	handler.ServeHTTP(noAuth, httptest.NewRequest(http.MethodGet, "/api/resources/open/"+id+"/rows", nil))
	if noAuth.Code != http.StatusUnauthorized {
		t.Fatalf("open no token should be 401, got %d", noAuth.Code)
	}

	roWrite := httptest.NewRecorder()
	roWriteReq := httptest.NewRequest(http.MethodPost, "/api/resources/open/"+id+"/rows", strings.NewReader(`{"data":{"name":"外部","code":"X1"}}`))
	roWriteReq.Header.Set("Authorization", "Bearer "+readTok)
	handler.ServeHTTP(roWrite, roWriteReq)
	if roWrite.Code != http.StatusForbidden {
		t.Fatalf("read token write should be 403, got %d", roWrite.Code)
	}

	okWrite := httptest.NewRecorder()
	okWriteReq := httptest.NewRequest(http.MethodPost, "/api/resources/open/"+id+"/rows", strings.NewReader(`{"data":{"name":"外部系统","code":"X1"}}`))
	okWriteReq.Header.Set("Authorization", "Bearer "+writeTok)
	handler.ServeHTTP(okWrite, okWriteReq)
	if okWrite.Code != http.StatusCreated || !strings.Contains(okWrite.Body.String(), `"source":"api"`) {
		t.Fatalf("write token create: %d %s", okWrite.Code, okWrite.Body.String())
	}
	badWrite := httptest.NewRecorder()
	badWriteReq := httptest.NewRequest(http.MethodPost, "/api/resources/open/"+id+"/rows", strings.NewReader(`{"data":{"code":"X2"}}`))
	badWriteReq.Header.Set("Authorization", "Bearer "+writeTok)
	handler.ServeHTTP(badWrite, badWriteReq)
	if badWrite.Code != http.StatusBadRequest || !strings.Contains(badWrite.Body.String(), "必填") {
		t.Fatalf("schema validation should apply: %d %s", badWrite.Code, badWrite.Body.String())
	}

	revoke := httptest.NewRecorder()
	revokeReq := httptest.NewRequest(http.MethodDelete, "/api/resources/"+id+"/tokens/"+writeID, nil)
	addResourceWebSession(t, revokeReq, "boss1", "admin")
	handler.ServeHTTP(revoke, revokeReq)
	if revoke.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", revoke.Code, revoke.Body.String())
	}
	if res := openGet(writeTok); res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token should be 401, got %d", res.Code)
	}
}

func TestDatasetDeletePurgesRows(t *testing.T) {
	svc, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "private", nil)
	for i := 0; i < 3; i++ {
		res := postRow(t, handler, id, "boss1", "admin", fmt.Sprintf(`{"data":{"name":"r%d","code":"D%d"}}`, i, i))
		if res.Code != http.StatusCreated {
			t.Fatalf("seed %d: %d", i, res.Code)
		}
	}
	del := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/resources/"+id, nil)
	addResourceWebSession(t, delReq, "boss1", "admin")
	handler.ServeHTTP(del, delReq)
	if del.Code != http.StatusOK {
		t.Fatalf("delete dataset: %d %s", del.Code, del.Body.String())
	}

	page, err := svc.rows.List(contextBackground(), id, RowQuery{Limit: 10})
	if err != nil || page.Total != 0 || len(page.Rows) != 0 {
		t.Fatalf("rows should be purged, total=%d err=%v", page.Total, err)
	}
}

func TestDatasetDeleteRevokesTokens(t *testing.T) {
	_, handler := newRowsTestService(t)
	id := createRowsDataset(t, handler, "private", nil)

	mk := httptest.NewRecorder()
	mkReq := httptest.NewRequest(http.MethodPost, "/api/resources/"+id+"/tokens", strings.NewReader(`{"mode":"read","label":"t"}`))
	addResourceWebSession(t, mkReq, "boss1", "admin")
	handler.ServeHTTP(mk, mkReq)
	var parsed struct {
		Plaintext string `json:"plaintext"`
	}
	_ = json.Unmarshal(mk.Body.Bytes(), &parsed)
	if parsed.Plaintext == "" {
		t.Fatalf("token create failed: %s", mk.Body.String())
	}

	del := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/resources/"+id, nil)
	addResourceWebSession(t, delReq, "boss1", "admin")
	handler.ServeHTTP(del, delReq)
	if del.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", del.Code, del.Body.String())
	}

	open := httptest.NewRecorder()
	openReq := httptest.NewRequest(http.MethodGet, "/api/resources/open/"+id+"/rows", nil)
	openReq.Header.Set("Authorization", "Bearer "+parsed.Plaintext)
	handler.ServeHTTP(open, openReq)
	if open.Code != http.StatusUnauthorized {
		t.Fatalf("token must be revoked after dataset delete, got %d %s", open.Code, open.Body.String())
	}
}

func TestDatasetEveryoneWildcardACL(t *testing.T) {
	_, handler := newRowsTestService(t)

	id := createRowsDataset(t, handler, "company", map[string]any{"row_writers": []string{"*"}})
	bossRow := postRow(t, handler, id, "boss1", "admin", `{"data":{"name":"老板的行","code":"W1"}}`)
	if bossRow.Code != http.StatusCreated {
		t.Fatalf("boss row: %d body=%s", bossRow.Code, bossRow.Body.String())
	}
	bossRowID := rowIDFrom(t, bossRow)
	staffRow := postRow(t, handler, id, "staff9", "", `{"data":{"name":"路人录入","code":"W2"}}`)
	if staffRow.Code != http.StatusCreated {
		t.Fatalf("wildcard row_writer create: %d body=%s", staffRow.Code, staffRow.Body.String())
	}
	other := httptest.NewRecorder()
	otherReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id+"/rows/"+bossRowID, strings.NewReader(`{"data":{"name":"越权"}}`))
	addResourceWebSession(t, otherReq, "staff9", "")
	handler.ServeHTTP(other, otherReq)
	if other.Code != http.StatusForbidden {
		t.Fatalf("wildcard row_writer edit others' row should be 403: %d body=%s", other.Code, other.Body.String())
	}

	id2 := createRowsDataset(t, handler, "company", map[string]any{"editors": []string{"*"}})
	bossRow2 := postRow(t, handler, id2, "boss1", "admin", `{"data":{"name":"老板的行","code":"E1"}}`)
	if bossRow2.Code != http.StatusCreated {
		t.Fatalf("boss row2: %d body=%s", bossRow2.Code, bossRow2.Body.String())
	}
	bossRow2ID := rowIDFrom(t, bossRow2)
	edit := httptest.NewRecorder()
	editReq := httptest.NewRequest(http.MethodPatch, "/api/resources/"+id2+"/rows/"+bossRow2ID, strings.NewReader(`{"data":{"name":"全员编辑改的"}}`))
	addResourceWebSession(t, editReq, "staff9", "")
	handler.ServeHTTP(edit, editReq)
	if edit.Code != http.StatusOK {
		t.Fatalf("wildcard editor edit any row: %d body=%s", edit.Code, edit.Body.String())
	}
}
