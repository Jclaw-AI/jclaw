package resource

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type FolderRecord struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Owner      string         `json:"owner"`
	ParentID   string         `json:"parent_id"`
	Visibility string         `json:"visibility"`
	ACL        map[string]any `json:"acl,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

func newFolderID() string {
	return "fld-" + strings.ReplaceAll(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-")
}

func defaultFolderVisibility(parentID string) string {
	if strings.TrimSpace(parentID) != "" {
		return visibilityInherit
	}
	return "private"
}

func nullableFolderParent(parent string) any {
	if strings.TrimSpace(parent) == "" {
		return nil
	}
	return strings.TrimSpace(parent)
}

func folderAsResource(f FolderRecord) ResourceRecord {
	acl := f.ACL
	if acl == nil {
		acl = map[string]any{}
	}
	return ResourceRecord{Owner: f.Owner, Visibility: f.Visibility, ACL: acl}
}

const folderSelectCols = `id, name, owner, COALESCE(parent_id, ''), visibility, COALESCE(acl, '{}'::jsonb)::text, created_at, updated_at`

func scanFolder(row interface{ Scan(dest ...any) error }) (FolderRecord, error) {
	var f FolderRecord
	var aclStr string
	if err := row.Scan(&f.ID, &f.Name, &f.Owner, &f.ParentID, &f.Visibility, &aclStr, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return FolderRecord{}, err
	}
	_ = json.Unmarshal([]byte(aclStr), &f.ACL)
	return f, nil
}

func (s *Service) listFolders(ctx context.Context) ([]FolderRecord, error) {
	if s.db == nil {
		return []FolderRecord{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+folderSelectCols+` FROM resource_folders ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderRecord{}
	for rows.Next() {
		f, err := scanFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) getFolder(ctx context.Context, id string) (FolderRecord, bool, error) {
	if s.db == nil {
		return FolderRecord{}, false, nil
	}
	f, err := scanFolder(s.db.QueryRowContext(ctx, `SELECT `+folderSelectCols+` FROM resource_folders WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return FolderRecord{}, false, nil
	}
	if err != nil {
		return FolderRecord{}, false, err
	}
	return f, true, nil
}

func (s *Service) createFolder(ctx context.Context, f FolderRecord) (string, error) {
	if strings.TrimSpace(f.ID) == "" {
		f.ID = newFolderID()
	}
	if f.ACL == nil {
		f.ACL = map[string]any{}
	}
	aclBody, _ := json.Marshal(f.ACL)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO resource_folders (id, name, owner, parent_id, visibility, acl)
VALUES ($1, $2, $3, $4, $5, $6::jsonb)`, f.ID, f.Name, f.Owner, nullableFolderParent(f.ParentID), f.Visibility, string(aclBody))
	return f.ID, err
}

func (s *Service) updateFolder(ctx context.Context, f FolderRecord) error {
	if f.ACL == nil {
		f.ACL = map[string]any{}
	}
	aclBody, _ := json.Marshal(f.ACL)
	_, err := s.db.ExecContext(ctx, `
UPDATE resource_folders SET name = $2, parent_id = $3, visibility = $4, acl = $5::jsonb, updated_at = now()
WHERE id = $1`, f.ID, f.Name, nullableFolderParent(f.ParentID), f.Visibility, string(aclBody))
	return err
}

func (s *Service) deleteFolder(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM resource_folders WHERE id = $1`, id)
	return err
}

func (s *Service) folderIsEmpty(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM resource_folders WHERE parent_id = $1)
     + (SELECT count(*) FROM resources WHERE deleted_at IS NULL AND metadata->>'folder_id' = $1)`, id).Scan(&n)
	return n == 0, err
}

func (s *Service) isFolderDescendantOrSelf(ctx context.Context, start, target string) (bool, error) {
	cur := strings.TrimSpace(start)
	seen := map[string]bool{}
	for cur != "" {
		if cur == target {
			return true, nil
		}
		if seen[cur] {
			break
		}
		seen[cur] = true
		f, ok, err := s.getFolder(ctx, cur)
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		cur = f.ParentID
	}
	return false, nil
}

func (s *Service) handleFoldersRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
		principal, _ := s.resourcePrincipalFromRequest(r)
		folders, err := s.listFolders(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		resolver := newACLResolver(folders)
		visible := []FolderRecord{}
		for _, f := range folders {
			if resolver.canReadFolderResolved(f, principal) {
				visible = append(visible, f)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "folders": visible, "count": len(visible)})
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
		if s.db == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "folders unavailable"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		name := strings.TrimSpace(stringFrom(body, "name"))
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "name required"})
			return
		}
		parentID := strings.TrimSpace(stringFromAny(body["parent_id"]))
		if parentID != "" {
			parent, found, err := s.getFolder(r.Context(), parentID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !s.newResolver(r.Context()).canReadFolderResolved(parent, principal) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
				return
			}
		}
		f := FolderRecord{
			Name:  name,
			Owner: principal.Username,

			ParentID:   parentID,
			Visibility: normalizeVisibility(firstString(stringFrom(body, "visibility"), defaultFolderVisibility(parentID))),
			ACL:        aclFromBody(body["acl"]),
		}
		if s.resourceGrantGateFailed(w, r, f.Visibility, f.ACL, nil) {
			return
		}
		id, err := s.createFolder(r.Context(), f)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": id})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleFoldersNested(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/resource-folders/"), "/")
	if id == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	var ok bool
	r, ok = s.webSessionRequest(w, r)
	if !ok {
		return
	}
	principal, _ := s.resourcePrincipalFromRequest(r)
	folder, found, err := s.getFolder(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	resolver := s.newResolver(r.Context())

	switch r.Method {
	case http.MethodGet:
		if !resolver.canReadFolderResolved(folder, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "folder": folder})
	case http.MethodPut, http.MethodPatch:
		if !resolver.canEditFolderResolved(folder, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		if v := strings.TrimSpace(stringFrom(body, "name")); v != "" {
			folder.Name = v
		}
		if _, has := body["visibility"]; has {
			folder.Visibility = normalizeVisibility(stringFrom(body, "visibility"))
		}

		if raw, has := body["acl"]; has {
			acl, ok := raw.(map[string]any)
			if !ok {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "acl_must_be_object"})
				return
			}
			folder.ACL = acl
		}
		if s.resourceGrantGateFailed(w, r, folder.Visibility, folder.ACL, nil) {
			return
		}
		if _, has := body["parent_id"]; has {
			newParent := strings.TrimSpace(stringFromAny(body["parent_id"]))
			if newParent != "" {
				parent, pfound, err := s.getFolder(r.Context(), newParent)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				if !pfound || !resolver.canReadFolderResolved(parent, principal) {
					writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
					return
				}

				cycle, err := s.isFolderDescendantOrSelf(r.Context(), newParent, id)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				if cycle {
					writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "cannot_move_into_descendant"})
					return
				}
			}
			folder.ParentID = newParent
		}
		if err := s.updateFolder(r.Context(), folder); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if !resolver.canEditFolderResolved(folder, principal) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		empty, err := s.folderIsEmpty(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !empty {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "folder_not_empty"})
			return
		}
		if err := s.deleteFolder(r.Context(), id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}
