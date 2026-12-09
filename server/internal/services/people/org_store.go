package people

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

type OrgStore interface {
	ListDepartments(ctx context.Context) ([]DepartmentRecord, error)
	GetDepartment(ctx context.Context, ref string) (DepartmentRecord, bool, error)
	CreateDepartment(ctx context.Context, input DepartmentCreateInput) (DepartmentRecord, error)
	UpdateDepartment(ctx context.Context, ref string, patch DepartmentPatchInput) (DepartmentRecord, bool, error)
	ListPositions(ctx context.Context) ([]PositionRecord, error)
	GetPosition(ctx context.Context, ref string) (PositionRecord, bool, error)
	CreatePosition(ctx context.Context, input PositionCreateInput) (PositionRecord, error)
	UpdatePosition(ctx context.Context, ref string, patch PositionPatchInput) (PositionRecord, bool, error)
}

type DepartmentRecord struct {
	ID           string
	Key          string
	Name         string
	ParentID     string
	ParentName   string
	LeadUsername string
	SortOrder    int
	Active       bool
	MemberCount  int

	CompanyID   string
	CompanyName string
}

type DepartmentCompanyGuard struct {
	ViewAll         bool
	ViewerCompanyID string

	CoveredCompanyIDs map[string]bool
}

func (g DepartmentCompanyGuard) allows(companyID string) bool {
	companyID = strings.ToLower(strings.TrimSpace(companyID))
	return g.ViewAll || companyID == strings.ToLower(strings.TrimSpace(g.ViewerCompanyID)) || g.CoveredCompanyIDs[companyID]
}

type PositionRecord struct {
	ID             string
	Key            string
	Name           string
	DepartmentID   string
	DepartmentKey  string
	DepartmentName string
	SortOrder      int
	Active         bool
	MemberCount    int
}

type DepartmentCreateInput struct {
	Key          string
	Name         string
	ParentRef    string
	LeadUsername string
	SortOrder    int
	Active       *bool

	CompanyRef string
	Guard      DepartmentCompanyGuard
}

type DepartmentPatchInput struct {
	Key          *string
	Name         *string
	ParentRef    *string
	LeadUsername *string
	SortOrder    *int
	Active       *bool
	CompanyRef   *string
	Guard        DepartmentCompanyGuard
}

type PositionCreateInput struct {
	Key           string
	Name          string
	DepartmentRef string
	SortOrder     int
	Active        *bool
}

type PositionPatchInput struct {
	Key           *string
	Name          *string
	DepartmentRef *string
	SortOrder     *int
	Active        *bool
}

type SQLOrgStore struct {
	db *sql.DB
}

func NewSQLOrgStore(db *sql.DB) *SQLOrgStore {
	return &SQLOrgStore{db: db}
}

func (s *SQLOrgStore) ListDepartments(ctx context.Context) ([]DepartmentRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  d.id::text,
  d.key,
  d.name,
  COALESCE(parent.id::text, ''),
  COALESCE(parent.name, ''),
  COALESCE(lead.username, ''),
  d.sort_order,
  d.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int,
  d.company_id::text,
  COALESCE(co.name, '')
FROM departments d
LEFT JOIN companies co ON co.id = d.company_id
LEFT JOIN departments parent ON parent.id = d.parent_department_id
LEFT JOIN users lead ON lead.id = d.lead_user_id
LEFT JOIN employee_profiles ep ON ep.department_id = d.id
LEFT JOIN users u ON u.id = ep.user_id
GROUP BY d.id, d.key, d.name, parent.id, parent.name, lead.username, d.sort_order, d.active, d.company_id, co.name
ORDER BY d.sort_order, lower(d.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []DepartmentRecord{}
	for rows.Next() {
		record, err := scanDepartmentRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, record)
	}
	return items, rows.Err()
}

func (s *SQLOrgStore) GetDepartment(ctx context.Context, ref string) (DepartmentRecord, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return DepartmentRecord{}, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT
  d.id::text,
  d.key,
  d.name,
  COALESCE(parent.id::text, ''),
  COALESCE(parent.name, ''),
  COALESCE(lead.username, ''),
  d.sort_order,
  d.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int,
  d.company_id::text,
  COALESCE(co.name, '')
FROM departments d
LEFT JOIN companies co ON co.id = d.company_id
LEFT JOIN departments parent ON parent.id = d.parent_department_id
LEFT JOIN users lead ON lead.id = d.lead_user_id
LEFT JOIN employee_profiles ep ON ep.department_id = d.id
LEFT JOIN users u ON u.id = ep.user_id
WHERE `+sqlref.UUIDEq("d.id", "$1")+` OR lower(d.key) = lower($1)
GROUP BY d.id, d.key, d.name, parent.id, parent.name, lead.username, d.sort_order, d.active, d.company_id, co.name
LIMIT 1`, ref)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return DepartmentRecord{}, false, rows.Err()
	}
	record, err := scanDepartmentRecord(rows)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	return record, true, rows.Err()
}

func (s *SQLOrgStore) CreateDepartment(ctx context.Context, input DepartmentCreateInput) (DepartmentRecord, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return DepartmentRecord{}, errors.New("name required")
	}
	key := firstString(input.Key, stableOrgKey("dept", name))
	active := true
	if input.Active != nil {
		active = *input.Active
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DepartmentRecord{}, err
	}
	defer tx.Rollback()
	if err := ensureDepartmentCatalogAvailableTx(ctx, tx, "", key, name); err != nil {
		return DepartmentRecord{}, err
	}
	parentID, err := resolveDepartmentRefTx(ctx, tx, input.ParentRef)
	if err != nil {
		return DepartmentRecord{}, err
	}
	leadUserID, err := resolveOrgUserRefTx(ctx, tx, input.LeadUsername)
	if err != nil {
		return DepartmentRecord{}, err
	}
	companyID, err := departmentCompanyTx(ctx, tx, parentID, strings.TrimSpace(input.CompanyRef) != "", input.CompanyRef, orgboundary.HQCompanyID)
	if err != nil {
		return DepartmentRecord{}, err
	}
	if !input.Guard.allows(companyID) {
		return DepartmentRecord{}, ErrCrossCompanyDepartment
	}
	var id string
	err = tx.QueryRowContext(ctx, `
INSERT INTO departments (key, name, parent_department_id, lead_user_id, sort_order, active, company_id)
VALUES ($1, $2, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5, $6, $7::uuid)
RETURNING id::text`,
		key,
		name,
		parentID,
		leadUserID,
		input.SortOrder,
		active,
		companyID,
	).Scan(&id)
	if err != nil {
		return DepartmentRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return DepartmentRecord{}, err
	}
	record, _, err := s.GetDepartment(ctx, id)
	return record, err
}

func (s *SQLOrgStore) UpdateDepartment(ctx context.Context, ref string, patch DepartmentPatchInput) (DepartmentRecord, bool, error) {
	current, ok, err := s.GetDepartment(ctx, ref)
	if err != nil || !ok {
		return DepartmentRecord{}, ok, err
	}
	if !patch.Guard.allows(current.CompanyID) {
		return DepartmentRecord{}, false, ErrCrossCompanyDepartment
	}
	nextKey := current.Key
	if patch.Key != nil {
		nextKey = strings.TrimSpace(*patch.Key)
		if nextKey == "" {
			return DepartmentRecord{}, false, errors.New("key required")
		}
	}
	nextName := current.Name
	if patch.Name != nil {
		nextName = strings.TrimSpace(*patch.Name)
		if nextName == "" {
			return DepartmentRecord{}, false, errors.New("name required")
		}
	}
	nextParentRef := current.ParentID
	if patch.ParentRef != nil {
		nextParentRef = strings.TrimSpace(*patch.ParentRef)
	}
	nextLeadUsername := current.LeadUsername
	if patch.LeadUsername != nil {
		nextLeadUsername = normalizeUsername(*patch.LeadUsername)
	}
	nextSortOrder := current.SortOrder
	if patch.SortOrder != nil {
		nextSortOrder = *patch.SortOrder
	}
	nextActive := current.Active
	if patch.Active != nil {
		nextActive = *patch.Active
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	defer tx.Rollback()
	if err := ensureDepartmentCatalogAvailableTx(ctx, tx, current.ID, nextKey, nextName); err != nil {
		return DepartmentRecord{}, false, err
	}
	parentID, err := resolveDepartmentRefTx(ctx, tx, nextParentRef)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	if parentID != "" {
		if parentID == current.ID {
			return DepartmentRecord{}, false, errors.New("department cannot be its own parent")
		}
		cycle, err := departmentCreatesCycleTx(ctx, tx, current.ID, parentID)
		if err != nil {
			return DepartmentRecord{}, false, err
		}
		if cycle {
			return DepartmentRecord{}, false, errors.New("department parent would create a cycle")
		}
	}
	leadUserID, err := resolveOrgUserRefTx(ctx, tx, nextLeadUsername)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	companyRef := ""
	if patch.CompanyRef != nil {
		companyRef = *patch.CompanyRef
	}
	nextCompanyID, err := departmentCompanyTx(ctx, tx, parentID, patch.CompanyRef != nil, companyRef, current.CompanyID)
	if err != nil {
		return DepartmentRecord{}, false, err
	}
	if !patch.Guard.allows(nextCompanyID) {
		return DepartmentRecord{}, false, ErrCrossCompanyDepartment
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE departments
SET key = $2,
    name = $3,
    parent_department_id = NULLIF($4, '')::uuid,
    lead_user_id = NULLIF($5, '')::uuid,
    sort_order = $6,
    active = $7,
    updated_at = now()
WHERE id = $1::uuid`,
		current.ID,
		nextKey,
		nextName,
		parentID,
		leadUserID,
		nextSortOrder,
		nextActive,
	); err != nil {
		return DepartmentRecord{}, false, err
	}

	if nextName != current.Name {
		if _, err := tx.ExecContext(ctx, `
UPDATE employee_profiles
SET department = $2, updated_at = now()
WHERE department_id = $1::uuid AND department IS DISTINCT FROM $2`, current.ID, nextName); err != nil {
			return DepartmentRecord{}, false, err
		}

		if _, err := tx.ExecContext(ctx, `
UPDATE tasks
SET metadata = jsonb_set(metadata, '{department}', to_jsonb($2::text))
WHERE metadata->>'department' = $1`, current.Name, nextName); err != nil {
			return DepartmentRecord{}, false, err
		}
	}

	if _, err := tx.ExecContext(ctx, `
WITH RECURSIVE subtree AS (
  SELECT id, 0 AS depth FROM departments WHERE id = $1::uuid
  UNION ALL
  SELECT child.id, subtree.depth + 1
  FROM departments child
  JOIN subtree ON child.parent_department_id = subtree.id
  WHERE subtree.depth < 32
)
UPDATE departments d
SET company_id = $2::uuid, updated_at = now()
FROM subtree
WHERE d.id = subtree.id AND d.company_id IS DISTINCT FROM $2::uuid`, current.ID, nextCompanyID); err != nil {
		return DepartmentRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return DepartmentRecord{}, false, err
	}
	record, _, err := s.GetDepartment(ctx, current.ID)
	return record, true, err
}

func (s *SQLOrgStore) ListPositions(ctx context.Context) ([]PositionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
  p.id::text,
  p.key,
  p.name,
  COALESCE(d.id::text, ''),
  COALESCE(d.key, ''),
  COALESCE(d.name, ''),
  p.sort_order,
  p.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int
FROM positions p
LEFT JOIN departments d ON d.id = p.department_id
LEFT JOIN employee_profiles ep ON ep.position_id = p.id
LEFT JOIN users u ON u.id = ep.user_id
GROUP BY p.id, p.key, p.name, d.id, d.key, d.name, p.sort_order, p.active
ORDER BY p.sort_order, lower(p.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PositionRecord{}
	for rows.Next() {
		record, err := scanPositionRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, record)
	}
	return items, rows.Err()
}

func (s *SQLOrgStore) GetPosition(ctx context.Context, ref string) (PositionRecord, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return PositionRecord{}, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT
  p.id::text,
  p.key,
  p.name,
  COALESCE(d.id::text, ''),
  COALESCE(d.key, ''),
  COALESCE(d.name, ''),
  p.sort_order,
  p.active,
  COUNT(ep.user_id) FILTER (
    WHERE COALESCE(ep.active, true)
      AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
  )::int
FROM positions p
LEFT JOIN departments d ON d.id = p.department_id
LEFT JOIN employee_profiles ep ON ep.position_id = p.id
LEFT JOIN users u ON u.id = ep.user_id
WHERE `+sqlref.UUIDEq("p.id", "$1")+` OR lower(p.key) = lower($1)
GROUP BY p.id, p.key, p.name, d.id, d.key, d.name, p.sort_order, p.active
LIMIT 1`, ref)
	if err != nil {
		return PositionRecord{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return PositionRecord{}, false, rows.Err()
	}
	record, err := scanPositionRecord(rows)
	if err != nil {
		return PositionRecord{}, false, err
	}
	return record, true, rows.Err()
}

func (s *SQLOrgStore) CreatePosition(ctx context.Context, input PositionCreateInput) (PositionRecord, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return PositionRecord{}, errors.New("name required")
	}
	active := true
	if input.Active != nil {
		active = *input.Active
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PositionRecord{}, err
	}
	defer tx.Rollback()
	departmentID, err := resolveDepartmentRefTx(ctx, tx, input.DepartmentRef)
	if err != nil {
		return PositionRecord{}, err
	}
	key := firstString(input.Key, stableOrgKey("pos", departmentID+"|"+name))
	if err := ensurePositionCatalogAvailableTx(ctx, tx, "", key, name, departmentID); err != nil {
		return PositionRecord{}, err
	}
	var id string
	err = tx.QueryRowContext(ctx, `
INSERT INTO positions (key, name, department_id, sort_order, active)
VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5)
RETURNING id::text`,
		key,
		name,
		departmentID,
		input.SortOrder,
		active,
	).Scan(&id)
	if err != nil {
		return PositionRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return PositionRecord{}, err
	}
	record, _, err := s.GetPosition(ctx, id)
	return record, err
}

func (s *SQLOrgStore) UpdatePosition(ctx context.Context, ref string, patch PositionPatchInput) (PositionRecord, bool, error) {
	current, ok, err := s.GetPosition(ctx, ref)
	if err != nil || !ok {
		return PositionRecord{}, ok, err
	}
	nextKey := current.Key
	if patch.Key != nil {
		nextKey = strings.TrimSpace(*patch.Key)
		if nextKey == "" {
			return PositionRecord{}, false, errors.New("key required")
		}
	}
	nextName := current.Name
	if patch.Name != nil {
		nextName = strings.TrimSpace(*patch.Name)
		if nextName == "" {
			return PositionRecord{}, false, errors.New("name required")
		}
	}
	nextDepartmentRef := current.DepartmentID
	if patch.DepartmentRef != nil {
		nextDepartmentRef = strings.TrimSpace(*patch.DepartmentRef)
	}
	nextSortOrder := current.SortOrder
	if patch.SortOrder != nil {
		nextSortOrder = *patch.SortOrder
	}
	nextActive := current.Active
	if patch.Active != nil {
		nextActive = *patch.Active
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PositionRecord{}, false, err
	}
	defer tx.Rollback()
	departmentID, err := resolveDepartmentRefTx(ctx, tx, nextDepartmentRef)
	if err != nil {
		return PositionRecord{}, false, err
	}
	if err := ensurePositionCatalogAvailableTx(ctx, tx, current.ID, nextKey, nextName, departmentID); err != nil {
		return PositionRecord{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE positions
SET key = $2,
    name = $3,
    department_id = NULLIF($4, '')::uuid,
    sort_order = $5,
    active = $6,
    updated_at = now()
WHERE id = $1::uuid`,
		current.ID,
		nextKey,
		nextName,
		departmentID,
		nextSortOrder,
		nextActive,
	); err != nil {
		return PositionRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return PositionRecord{}, false, err
	}
	record, _, err := s.GetPosition(ctx, current.ID)
	return record, true, err
}

func scanDepartmentRecord(rows interface{ Scan(dest ...any) error }) (DepartmentRecord, error) {
	var record DepartmentRecord
	if err := rows.Scan(
		&record.ID,
		&record.Key,
		&record.Name,
		&record.ParentID,
		&record.ParentName,
		&record.LeadUsername,
		&record.SortOrder,
		&record.Active,
		&record.MemberCount,
		&record.CompanyID,
		&record.CompanyName,
	); err != nil {
		return DepartmentRecord{}, err
	}
	record.Key = strings.TrimSpace(record.Key)
	record.Name = strings.TrimSpace(record.Name)
	record.ParentID = strings.TrimSpace(record.ParentID)
	record.ParentName = strings.TrimSpace(record.ParentName)
	record.LeadUsername = normalizeUsername(record.LeadUsername)
	return record, nil
}

func scanPositionRecord(rows interface{ Scan(dest ...any) error }) (PositionRecord, error) {
	var record PositionRecord
	if err := rows.Scan(
		&record.ID,
		&record.Key,
		&record.Name,
		&record.DepartmentID,
		&record.DepartmentKey,
		&record.DepartmentName,
		&record.SortOrder,
		&record.Active,
		&record.MemberCount,
	); err != nil {
		return PositionRecord{}, err
	}
	record.Key = strings.TrimSpace(record.Key)
	record.Name = strings.TrimSpace(record.Name)
	record.DepartmentID = strings.TrimSpace(record.DepartmentID)
	record.DepartmentKey = strings.TrimSpace(record.DepartmentKey)
	record.DepartmentName = strings.TrimSpace(record.DepartmentName)
	return record, nil
}

func ensureDepartmentCatalogAvailableTx(ctx context.Context, tx *sql.Tx, excludeID string, key string, name string) error {
	key = strings.TrimSpace(key)
	name = strings.TrimSpace(name)
	if key == "" {
		return errors.New("key required")
	}
	if name == "" {
		return errors.New("name required")
	}
	var existingID string
	err := tx.QueryRowContext(ctx, `
SELECT id::text
FROM departments
WHERE lower(key) = lower($1)
  AND ($2 = '' OR `+sqlref.UUIDNe("id", "$2")+`)
LIMIT 1`, key, strings.TrimSpace(excludeID)).Scan(&existingID)
	if err == nil {
		return fmt.Errorf("department key already exists: %s", key)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = tx.QueryRowContext(ctx, `
SELECT id::text
FROM departments
WHERE lower(name) = lower($1)
  AND ($2 = '' OR `+sqlref.UUIDNe("id", "$2")+`)
LIMIT 1`, name, strings.TrimSpace(excludeID)).Scan(&existingID)
	if err == nil {
		return fmt.Errorf("department name already exists: %s", name)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func ensurePositionCatalogAvailableTx(ctx context.Context, tx *sql.Tx, excludeID string, key string, name string, departmentID string) error {
	key = strings.TrimSpace(key)
	name = strings.TrimSpace(name)
	if key == "" {
		return errors.New("key required")
	}
	if name == "" {
		return errors.New("name required")
	}
	var existingID string
	err := tx.QueryRowContext(ctx, `
SELECT id::text
FROM positions
WHERE lower(key) = lower($1)
  AND ($2 = '' OR `+sqlref.UUIDNe("id", "$2")+`)
LIMIT 1`, key, strings.TrimSpace(excludeID)).Scan(&existingID)
	if err == nil {
		return fmt.Errorf("position key already exists: %s", key)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = tx.QueryRowContext(ctx, `
SELECT id::text
FROM positions
WHERE lower(name) = lower($1)
  AND COALESCE(department_id::text, '') = COALESCE($2, '')
  AND ($3 = '' OR `+sqlref.UUIDNe("id", "$3")+`)
LIMIT 1`, name, strings.TrimSpace(departmentID), strings.TrimSpace(excludeID)).Scan(&existingID)
	if err == nil {
		return fmt.Errorf("position name already exists in department: %s", name)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func resolveDepartmentRefTx(ctx context.Context, tx *sql.Tx, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `
SELECT id::text
FROM departments
WHERE `+sqlref.UUIDEq("id", "$1")+` OR lower(key) = lower($1)
LIMIT 1`, ref).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("department not found: %s", ref)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func resolveOrgUserRefTx(ctx context.Context, tx *sql.Tx, username string) (string, error) {
	username = normalizeUsername(username)
	if username == "" {
		return "", nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `
SELECT id::text
FROM users
WHERE lower(username) = lower($1)
  AND COALESCE(status, 'active') NOT IN ('disabled', 'deleted')
LIMIT 1`, username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("user not found: %s", username)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func departmentCreatesCycleTx(ctx context.Context, tx *sql.Tx, currentID string, parentID string) (bool, error) {
	currentID = strings.TrimSpace(currentID)
	parentID = strings.TrimSpace(parentID)
	if currentID == "" || parentID == "" {
		return false, nil
	}
	var exists int
	err := tx.QueryRowContext(ctx, `
WITH RECURSIVE subtree AS (
  SELECT id
  FROM departments
  WHERE id = $1::uuid
  UNION ALL
  SELECT child.id
  FROM departments child
  JOIN subtree parent ON child.parent_department_id = parent.id
)
SELECT 1
FROM subtree
WHERE id = $2::uuid
LIMIT 1`, currentID, parentID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}
