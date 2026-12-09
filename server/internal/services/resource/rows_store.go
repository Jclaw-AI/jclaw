package resource

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type TableRow struct {
	ID         string         `json:"id"`
	ResourceID string         `json:"-"`
	Data       map[string]any `json:"data"`
	Source     string         `json:"source,omitempty"`
	ExternalID string         `json:"external_id,omitempty"`
	CreatedBy  string         `json:"created_by,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

type RowFilter struct {
	Col   string
	Op    string
	Value string
}

type RowQuery struct {
	Cursor  string
	Limit   int
	Sort    string
	Desc    bool
	Query   string
	Filters []RowFilter
}

type RowPage struct {
	Rows       []TableRow
	Total      int
	NextCursor string
}

type TableRowStore interface {
	List(ctx context.Context, resourceID string, q RowQuery) (RowPage, error)
	Get(ctx context.Context, resourceID, rowID string) (TableRow, bool, error)
	Create(ctx context.Context, row TableRow) (TableRow, error)
	Update(ctx context.Context, resourceID, rowID string, data map[string]any) (TableRow, bool, error)
	SoftDelete(ctx context.Context, resourceID, rowID string) (bool, error)
	SoftDeleteAll(ctx context.Context, resourceID string) (int, error)

	HardDeleteAll(ctx context.Context, resourceID string) (int, error)

	ValueExists(ctx context.Context, resourceID, col, value, excludeRowID string) (bool, error)

	UpsertExternal(ctx context.Context, row TableRow) error
}

var rowSeq uint32

func newTableRowID() string {

	return fmt.Sprintf("row-%019d-%04x", time.Now().UTC().UnixNano(), atomic.AddUint32(&rowSeq, 1)&0xffff)
}

type rowCursor struct {
	ID string `json:"id"`
	V  string `json:"v,omitempty"`
}

func encodeRowCursor(c rowCursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeRowCursor(value string) (rowCursor, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return rowCursor{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return rowCursor{}, false
	}
	var c rowCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.ID == "" {
		return rowCursor{}, false
	}
	return c, true
}

func rowSortValue(row TableRow, col string) string {
	if col == "" {
		return ""
	}
	return stringFromAny(row.Data[col])
}

type SQLTableRowStore struct {
	db *sql.DB
}

func NewSQLTableRowStore(db *sql.DB) *SQLTableRowStore {
	return &SQLTableRowStore{db: db}
}

func rowFilterSQL(f RowFilter, args *[]any) string {
	*args = append(*args, f.Col)
	colExpr := fmt.Sprintf("data->>$%d", len(*args))
	switch f.Op {
	case "gte", "lte":
		op := ">="
		if f.Op == "lte" {
			op = "<="
		}
		if _, err := strconv.ParseFloat(f.Value, 64); err == nil {

			*args = append(*args, f.Value)
			return fmt.Sprintf("(CASE WHEN %s ~ '^-?[0-9]+\\.?[0-9]*$' THEN (%s)::numeric ELSE NULL END) %s $%d::numeric",
				colExpr, colExpr, op, len(*args))
		}
		*args = append(*args, f.Value)
		return fmt.Sprintf("%s %s $%d", colExpr, op, len(*args))
	case "contains":
		*args = append(*args, "%"+f.Value+"%")
		return fmt.Sprintf("%s ILIKE $%d", colExpr, len(*args))
	default:
		*args = append(*args, f.Value)
		return fmt.Sprintf("%s = $%d", colExpr, len(*args))
	}
}

func (s *SQLTableRowStore) buildWhere(resourceID string, q RowQuery) (string, []any) {
	args := []any{resourceID}
	where := []string{"resource_id = $1", "deleted_at IS NULL"}
	if strings.TrimSpace(q.Query) != "" {
		args = append(args, "%"+strings.TrimSpace(q.Query)+"%")
		where = append(where, fmt.Sprintf("data::text ILIKE $%d", len(args)))
	}
	for _, f := range q.Filters {
		if strings.TrimSpace(f.Col) == "" {
			continue
		}
		where = append(where, rowFilterSQL(f, &args))
	}
	return strings.Join(where, " AND "), args
}

func (s *SQLTableRowStore) List(ctx context.Context, resourceID string, q RowQuery) (RowPage, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	where, args := s.buildWhere(resourceID, q)

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM resource_table_rows WHERE "+where, args...).Scan(&total); err != nil {
		return RowPage{}, err
	}

	dir, cmp := "ASC", ">"
	if q.Desc {
		dir, cmp = "DESC", "<"
	}
	orderBy := "id " + dir
	sortExpr := ""
	if strings.TrimSpace(q.Sort) != "" {
		args = append(args, q.Sort)

		sortExpr = fmt.Sprintf("data->>$%d", len(args))
		orderBy = fmt.Sprintf("COALESCE(%s,'') %s, id %s", sortExpr, dir, dir)
	}
	if c, ok := decodeRowCursor(q.Cursor); ok {
		if sortExpr != "" {
			args = append(args, c.V, c.ID)
			where += fmt.Sprintf(" AND (COALESCE(%s,''), id) %s ($%d, $%d)", sortExpr, cmp, len(args)-1, len(args))
		} else {
			args = append(args, c.ID)
			where += fmt.Sprintf(" AND id %s $%d", cmp, len(args))
		}
	}
	args = append(args, q.Limit+1)
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(
		`SELECT id, data, source, COALESCE(external_id,''), created_by, created_at, updated_at
		 FROM resource_table_rows WHERE %s ORDER BY %s LIMIT $%d`, where, orderBy, len(args)), args...)
	if err != nil {
		return RowPage{}, err
	}
	defer rows.Close()
	out := []TableRow{}
	for rows.Next() {
		var row TableRow
		var raw []byte
		if err := rows.Scan(&row.ID, &raw, &row.Source, &row.ExternalID, &row.CreatedBy, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return RowPage{}, err
		}
		row.ResourceID = resourceID
		_ = json.Unmarshal(raw, &row.Data)
		out = append(out, row)
	}
	page := RowPage{Total: total}
	if len(out) > q.Limit {
		out = out[:q.Limit]
		last := out[len(out)-1]
		page.NextCursor = encodeRowCursor(rowCursor{ID: last.ID, V: rowSortValue(last, q.Sort)})
	}
	page.Rows = out
	return page, rows.Err()
}

func (s *SQLTableRowStore) Get(ctx context.Context, resourceID, rowID string) (TableRow, bool, error) {
	var row TableRow
	var raw []byte
	err := s.db.QueryRowContext(ctx,
		`SELECT id, data, source, COALESCE(external_id,''), created_by, created_at, updated_at
		 FROM resource_table_rows WHERE resource_id=$1 AND id=$2 AND deleted_at IS NULL`,
		resourceID, rowID).Scan(&row.ID, &raw, &row.Source, &row.ExternalID, &row.CreatedBy, &row.CreatedAt, &row.UpdatedAt)
	if err == sql.ErrNoRows {
		return TableRow{}, false, nil
	}
	if err != nil {
		return TableRow{}, false, err
	}
	row.ResourceID = resourceID
	_ = json.Unmarshal(raw, &row.Data)
	return row, true, nil
}

func (s *SQLTableRowStore) Create(ctx context.Context, row TableRow) (TableRow, error) {
	if row.ID == "" {
		row.ID = newTableRowID()
	}
	if row.Source == "" {
		row.Source = "manual"
	}
	now := time.Now().UTC()
	row.CreatedAt, row.UpdatedAt = now, now
	raw, err := json.Marshal(row.Data)
	if err != nil {
		return TableRow{}, err
	}
	var externalID any
	if strings.TrimSpace(row.ExternalID) != "" {
		externalID = row.ExternalID
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO resource_table_rows (id, resource_id, data, source, external_id, created_by, created_at, updated_at)
		 VALUES ($1,$2,$3::jsonb,$4,$5,$6,$7,$8)`,
		row.ID, row.ResourceID, string(raw), row.Source, externalID, row.CreatedBy, row.CreatedAt, row.UpdatedAt)
	return row, err
}

func (s *SQLTableRowStore) Update(ctx context.Context, resourceID, rowID string, data map[string]any) (TableRow, bool, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return TableRow{}, false, err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE resource_table_rows SET data=$3::jsonb, updated_at=now()
		 WHERE resource_id=$1 AND id=$2 AND deleted_at IS NULL`, resourceID, rowID, string(raw))
	if err != nil {
		return TableRow{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return TableRow{}, false, nil
	}
	return s.Get(ctx, resourceID, rowID)
}

func (s *SQLTableRowStore) SoftDelete(ctx context.Context, resourceID, rowID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE resource_table_rows SET deleted_at=now() WHERE resource_id=$1 AND id=$2 AND deleted_at IS NULL`,
		resourceID, rowID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *SQLTableRowStore) SoftDeleteAll(ctx context.Context, resourceID string) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE resource_table_rows SET deleted_at=now() WHERE resource_id=$1 AND deleted_at IS NULL`, resourceID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *SQLTableRowStore) UpsertExternal(ctx context.Context, row TableRow) error {
	if strings.TrimSpace(row.ExternalID) == "" {
		return fmt.Errorf("external_id required for upsert")
	}
	if row.ID == "" {
		row.ID = newTableRowID()
	}
	raw, err := json.Marshal(row.Data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO resource_table_rows (id, resource_id, data, source, external_id, created_by, created_at, updated_at)
VALUES ($1,$2,$3::jsonb,$4,$5,$6,now(),now())
ON CONFLICT (resource_id, external_id) WHERE external_id IS NOT NULL
DO UPDATE SET data = EXCLUDED.data, source = EXCLUDED.source, updated_at = now(), deleted_at = NULL`,
		row.ID, row.ResourceID, string(raw), firstString(row.Source, "external"), row.ExternalID, row.CreatedBy)
	return err
}

func (s *SQLTableRowStore) HardDeleteAll(ctx context.Context, resourceID string) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM resource_table_rows WHERE resource_id = $1`, resourceID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *SQLTableRowStore) ValueExists(ctx context.Context, resourceID, col, value, excludeRowID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM resource_table_rows
		 WHERE resource_id=$1 AND deleted_at IS NULL AND data->>$2 = $3 AND id <> $4 LIMIT 1`,
		resourceID, col, value, excludeRowID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

type MemoryTableRowStore struct {
	mu   sync.Mutex
	rows map[string][]TableRow
	dead map[string]bool
}

func NewMemoryTableRowStore() *MemoryTableRowStore {
	return &MemoryTableRowStore{rows: map[string][]TableRow{}, dead: map[string]bool{}}
}

func rowMatches(row TableRow, q RowQuery) bool {
	if s := strings.TrimSpace(q.Query); s != "" {
		raw, _ := json.Marshal(row.Data)
		if !strings.Contains(strings.ToLower(string(raw)), strings.ToLower(s)) {
			return false
		}
	}
	for _, f := range q.Filters {
		v := stringFromAny(row.Data[f.Col])
		switch f.Op {
		case "gte", "lte":
			fv, ferr := strconv.ParseFloat(f.Value, 64)
			rv, rerr := strconv.ParseFloat(strings.ReplaceAll(v, ",", ""), 64)
			if ferr == nil {
				if rerr != nil {
					return false
				}
				if (f.Op == "gte" && rv < fv) || (f.Op == "lte" && rv > fv) {
					return false
				}
			} else if (f.Op == "gte" && v < f.Value) || (f.Op == "lte" && v > f.Value) {
				return false
			}
		case "contains":
			if !strings.Contains(strings.ToLower(v), strings.ToLower(f.Value)) {
				return false
			}
		default:
			if v != f.Value {
				return false
			}
		}
	}
	return true
}

func (s *MemoryTableRowStore) List(_ context.Context, resourceID string, q RowQuery) (RowPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	matched := []TableRow{}
	for _, row := range s.rows[resourceID] {
		if s.dead[row.ID] || !rowMatches(row, q) {
			continue
		}
		matched = append(matched, row)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		less := a.ID < b.ID
		if q.Sort != "" {
			va, vb := rowSortValue(a, q.Sort), rowSortValue(b, q.Sort)
			if va != vb {
				less = va < vb
			}
		}
		if q.Desc {
			return !less
		}
		return less
	})
	total := len(matched)
	if c, ok := decodeRowCursor(q.Cursor); ok {
		idx := 0
		for i, row := range matched {
			if row.ID == c.ID {
				idx = i + 1
				break
			}
		}
		matched = matched[idx:]
	}
	page := RowPage{Total: total}
	if len(matched) > q.Limit {
		matched = matched[:q.Limit]
		last := matched[len(matched)-1]
		page.NextCursor = encodeRowCursor(rowCursor{ID: last.ID, V: rowSortValue(last, q.Sort)})
	}
	page.Rows = matched
	return page, nil
}

func (s *MemoryTableRowStore) Get(_ context.Context, resourceID, rowID string) (TableRow, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.rows[resourceID] {
		if row.ID == rowID && !s.dead[rowID] {
			return row, true, nil
		}
	}
	return TableRow{}, false, nil
}

func (s *MemoryTableRowStore) Create(_ context.Context, row TableRow) (TableRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row.ID == "" {
		row.ID = newTableRowID()
	}
	if row.Source == "" {
		row.Source = "manual"
	}
	now := time.Now().UTC()
	row.CreatedAt, row.UpdatedAt = now, now
	s.rows[row.ResourceID] = append(s.rows[row.ResourceID], row)
	return row, nil
}

func (s *MemoryTableRowStore) Update(_ context.Context, resourceID, rowID string, data map[string]any) (TableRow, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.rows[resourceID]
	for i, row := range list {
		if row.ID == rowID && !s.dead[rowID] {
			row.Data = data
			row.UpdatedAt = time.Now().UTC()
			list[i] = row
			return row, true, nil
		}
	}
	return TableRow{}, false, nil
}

func (s *MemoryTableRowStore) SoftDelete(_ context.Context, resourceID, rowID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.rows[resourceID] {
		if row.ID == rowID && !s.dead[rowID] {
			s.dead[rowID] = true
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryTableRowStore) SoftDeleteAll(_ context.Context, resourceID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, row := range s.rows[resourceID] {
		if !s.dead[row.ID] {
			s.dead[row.ID] = true
			n++
		}
	}
	return n, nil
}

func (s *MemoryTableRowStore) UpsertExternal(_ context.Context, row TableRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(row.ExternalID) == "" {
		return fmt.Errorf("external_id required for upsert")
	}
	list := s.rows[row.ResourceID]
	for i, existing := range list {
		if existing.ExternalID == row.ExternalID {
			existing.Data = row.Data
			existing.Source = firstString(row.Source, "external")
			existing.UpdatedAt = time.Now().UTC()
			list[i] = existing
			delete(s.dead, existing.ID)
			return nil
		}
	}
	if row.ID == "" {
		row.ID = newTableRowID()
	}
	now := time.Now().UTC()
	row.CreatedAt, row.UpdatedAt = now, now
	s.rows[row.ResourceID] = append(s.rows[row.ResourceID], row)
	return nil
}

func (s *MemoryTableRowStore) HardDeleteAll(_ context.Context, resourceID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.rows[resourceID])
	for _, row := range s.rows[resourceID] {
		delete(s.dead, row.ID)
	}
	delete(s.rows, resourceID)
	return n, nil
}

func (s *MemoryTableRowStore) ValueExists(_ context.Context, resourceID, col, value, excludeRowID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.rows[resourceID] {
		if s.dead[row.ID] || row.ID == excludeRowID {
			continue
		}
		if stringFromAny(row.Data[col]) == value {
			return true, nil
		}
	}
	return false, nil
}
