package orgboundary

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
)

const HQCompanyID = "00000000-0000-4000-8000-000000000001"

const PermissionViewAll = "org.company.view_all"

const ErrorCode = "cross_company_forbidden"

const snapshotTTL = 30 * time.Second

type Company struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
	Kind string `json:"kind"`

	MMTeamID string `json:"-"`
}

type Viewer struct {
	Username string
	UID      string
	Roles    string
}

type Grant struct {
	Username  string
	CompanyID string
	Level     string
}

type snapshot struct {
	loadedAt  time.Time
	companies map[string]Company
	userComp  map[string]string
	members   map[string][]string

	viewAll map[string]struct{}

	single bool

	rootID   string
	parent   map[string]string
	children map[string][]string

	cover map[string]map[string]struct{}

	rootAdmin map[string]struct{}

	adminCover map[string]map[string]struct{}
}

type Resolver struct {
	db *sql.DB

	mu   sync.Mutex
	snap *snapshot

	hasViewAll func(ctx context.Context, v Viewer) (bool, error)
	now        func() time.Time

	static bool
}

func New(db *sql.DB) *Resolver { return &Resolver{db: db} }

func (r *Resolver) Invalidate() {
	if r == nil || r.static {
		return
	}
	r.mu.Lock()
	r.snap = nil
	r.mu.Unlock()
}

func (r *Resolver) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func norm(username string) string { return strings.ToLower(strings.TrimSpace(username)) }

func (r *Resolver) load(ctx context.Context) (*snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snap != nil && r.clock().Sub(r.snap.loadedAt) < snapshotTTL {
		return r.snap, nil
	}
	if r.db == nil {
		r.snap = &snapshot{loadedAt: r.clock(), single: true}
		return r.snap, nil
	}
	next, err := loadSnapshot(ctx, r.db)
	if err != nil {
		if r.snap != nil {

			return r.snap, nil
		}
		return nil, err
	}
	next.loadedAt = r.clock()
	r.snap = next
	return next, nil
}

func loadSnapshot(ctx context.Context, db *sql.DB) (*snapshot, error) {
	snap := newSnapshot()
	parents, err := loadCompanies(ctx, db, snap)
	if err != nil {
		if isMissingCompaniesTable(err) {
			return &snapshot{single: true}, nil
		}
		return nil, err
	}

	userRows, err := db.QueryContext(ctx, `
WITH RECURSIVE tree AS (
  SELECT d.id, d.company_id AS root_company, 0 AS depth
  FROM departments d
  WHERE d.parent_department_id IS NULL
  UNION ALL
  SELECT c.id, t.root_company, t.depth + 1
  FROM departments c
  JOIN tree t ON c.parent_department_id = t.id
  WHERE t.depth < 32
)
SELECT lower(u.username), COALESCE(t.root_company::text, $1)
FROM users u
LEFT JOIN employee_profiles ep ON ep.user_id = u.id
LEFT JOIN tree t ON t.id = ep.department_id`, HQCompanyID)
	if err != nil {
		return nil, err
	}
	defer userRows.Close()
	for userRows.Next() {
		var username, companyID string
		if err := userRows.Scan(&username, &companyID); err != nil {
			return nil, err
		}
		snap.userComp[username] = companyID
		snap.members[companyID] = append(snap.members[companyID], username)
	}
	if err := userRows.Err(); err != nil {
		return nil, err
	}
	viewAllRows, err := db.QueryContext(ctx, `
SELECT lower(u.username)
FROM users u
WHERE (
    EXISTS (
      SELECT 1 FROM user_roles ur
      JOIN role_permissions rp ON rp.role_id = ur.role_id
      JOIN permissions p ON p.id = rp.permission_id
      WHERE ur.user_id = u.id AND p.key = $1)
    OR EXISTS (
      SELECT 1 FROM user_permission_overrides o
      JOIN permissions p ON p.id = o.permission_id
      WHERE o.user_id = u.id AND p.key = $1 AND o.effect = 'grant'))
  AND NOT EXISTS (
      SELECT 1 FROM user_permission_overrides o
      JOIN permissions p ON p.id = o.permission_id
      WHERE o.user_id = u.id AND p.key = $1 AND o.effect = 'deny')`, PermissionViewAll)
	if err != nil {
		return nil, err
	}
	defer viewAllRows.Close()
	for viewAllRows.Next() {
		var username string
		if err := viewAllRows.Scan(&username); err != nil {
			return nil, err
		}
		snap.viewAll[username] = struct{}{}
	}
	if err := viewAllRows.Err(); err != nil {
		return nil, err
	}
	grants, err := loadGrants(ctx, db)
	if err != nil {
		return nil, err
	}
	if err := snap.buildTree(parents, grants); err != nil {
		return nil, err
	}
	return snap, nil
}

func newSnapshot() *snapshot {
	return &snapshot{companies: map[string]Company{}, userComp: map[string]string{}, members: map[string][]string{}, viewAll: map[string]struct{}{}}
}

func loadCompanies(ctx context.Context, db *sql.DB, snap *snapshot) (map[string]string, error) {
	parents := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT CAST(id AS text), code, name, kind, COALESCE(mm_team_id, ''), COALESCE(CAST(parent_id AS text), '') FROM companies`)
	flat := false
	if err != nil && isMissingColumn(err, "parent_id") {
		flat = true
		rows, err = db.QueryContext(ctx, `SELECT CAST(id AS text), code, name, kind, COALESCE(mm_team_id, ''), '' FROM companies`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Company
		var parentID string
		if err := rows.Scan(&c.ID, &c.Code, &c.Name, &c.Kind, &c.MMTeamID, &parentID); err != nil {
			return nil, err
		}
		snap.companies[c.ID] = c
		if flat && c.Kind != "hq" {
			parentID = HQCompanyID
		}
		parents[c.ID] = parentID
	}
	return parents, rows.Err()
}

func loadGrants(ctx context.Context, db *sql.DB) ([]Grant, error) {
	rows, err := db.QueryContext(ctx, `
SELECT lower(u.username), CAST(g.company_id AS text), g.level
FROM company_scope_grants g
JOIN users u ON u.id = g.user_id
WHERE g.subject_type = 'user'
UNION ALL
SELECT lower(u.username), CAST(g.company_id AS text), g.level
FROM company_scope_grants g
JOIN user_roles ur ON ur.role_id = g.role_id
JOIN users u ON u.id = ur.user_id
JOIN companies c ON c.id = g.company_id
WHERE g.subject_type = 'role'
  AND NOT (c.parent_id IS NULL AND EXISTS (
      SELECT 1 FROM user_permission_overrides o
      JOIN permissions p ON p.id = o.permission_id
      WHERE o.user_id = u.id AND p.key = $1 AND o.effect = 'deny'))`, PermissionViewAll)
	if err != nil {
		if isMissingTable(err, "company_scope_grants") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.Username, &g.CompanyID, &g.Level); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *snapshot) buildTree(parents map[string]string, grants []Grant) error {
	s.parent = map[string]string{}
	s.children = map[string][]string{}
	s.cover = map[string]map[string]struct{}{}
	s.adminCover = map[string]map[string]struct{}{}

	s.rootAdmin = make(map[string]struct{}, len(s.viewAll))
	for u := range s.viewAll {
		s.rootAdmin[u] = struct{}{}
	}
	s.rootID = ""
	for id, p := range parents {
		if p == "" {
			if s.rootID != "" {
				return fmt.Errorf("orgboundary: company tree has more than one root (%s, %s)", s.rootID, id)
			}
			s.rootID = id
			continue
		}
		s.parent[id] = p
	}
	if s.rootID == "" {
		s.rootID = HQCompanyID
	}
	for id := range s.parent {
		cur, steps := id, 0
		for cur != s.rootID {
			next, ok := s.parent[cur]
			if !ok {
				return fmt.Errorf("orgboundary: company %s does not reach the root", id)
			}
			if steps++; steps > len(parents) {
				return fmt.Errorf("orgboundary: company tree has a cycle at %s", id)
			}
			cur = next
		}
		s.children[s.parent[id]] = append(s.children[s.parent[id]], id)
	}
	for _, kids := range s.children {
		sort.Strings(kids)
	}
	for _, g := range grants {
		username := norm(g.Username)
		if username == "" || g.CompanyID == "" {
			continue
		}
		admin := g.Level == "admin"
		if g.CompanyID == s.rootID {
			s.viewAll[username] = struct{}{}
			if admin {
				s.rootAdmin[username] = struct{}{}
			}
			continue
		}
		set := s.cover[username]
		if set == nil {
			set = map[string]struct{}{}
			s.cover[username] = set
		}
		var adminSet map[string]struct{}
		if admin {
			if adminSet = s.adminCover[username]; adminSet == nil {
				adminSet = map[string]struct{}{}
				s.adminCover[username] = adminSet
			}
		}
		for _, id := range s.subtree(g.CompanyID) {
			set[id] = struct{}{}
			if adminSet != nil {
				adminSet[id] = struct{}{}
			}
		}
	}
	return nil
}

func (s *snapshot) subtree(id string) []string {
	out := []string{id}
	for i := 0; i < len(out); i++ {
		out = append(out, s.children[out[i]]...)
	}
	return out
}

func (s *snapshot) covers(username, companyID string) bool {
	username = norm(username)
	if _, ok := s.viewAll[username]; ok {
		return true
	}
	_, ok := s.cover[username][companyID]
	return ok
}

func (s *snapshot) coveringUsernames(companyID string) []string {
	seen := map[string]struct{}{}
	for u := range s.viewAll {
		seen[u] = struct{}{}
	}
	for u, set := range s.cover {
		if _, ok := set[companyID]; ok {
			seen[u] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

func isMissingColumn(err error, column string) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, column) && (strings.Contains(text, "does not exist") || strings.Contains(text, "no such column"))
}

func isMissingTable(err error, table string) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, table) && (strings.Contains(text, "does not exist") || strings.Contains(text, "no such table"))
}

func isMissingCompaniesTable(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "companies") &&
		(strings.Contains(text, "does not exist") || strings.Contains(text, "no such table"))
}

func (s *snapshot) companyIDOf(username string) string {
	if id, ok := s.userComp[norm(username)]; ok && id != "" {
		return id
	}
	return HQCompanyID
}

func (r *Resolver) CompanyOf(ctx context.Context, username string) (Company, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return Company{}, err
	}
	if snap.single {
		return Company{ID: HQCompanyID, Code: "hq", Name: "本部", Kind: "hq"}, nil
	}
	id := snap.companyIDOf(username)
	if c, ok := snap.companies[id]; ok {
		return c, nil
	}
	return Company{ID: id}, nil
}

func (r *Resolver) CanSeeAllCompanies(ctx context.Context, v Viewer) (bool, error) {
	if snap, err := r.load(ctx); err == nil && !snap.single {
		if _, ok := snap.viewAll[norm(v.Username)]; ok {
			return true, nil
		}
	}
	if r.hasViewAll != nil {
		return r.hasViewAll(ctx, v)
	}
	ok, _, err := platformauthz.HasPermission(ctx, r.db, v.Username, v.UID, v.Roles, PermissionViewAll)
	return ok, err
}

func (r *Resolver) SameCompany(ctx context.Context, a, b string) (bool, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	if snap.single {
		return true, nil
	}
	return snap.companyIDOf(a) == snap.companyIDOf(b), nil
}

func (r *Resolver) VisibleCompanyUsernames(ctx context.Context, v Viewer) (map[string]struct{}, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return nil, nil
	}
	all, err := r.CanSeeAllCompanies(ctx, v)
	if err != nil {
		return nil, err
	}
	if all {
		return nil, nil
	}
	members := snap.members[snap.companyIDOf(v.Username)]
	out := make(map[string]struct{}, len(members)+1)
	for _, u := range members {
		out[u] = struct{}{}
	}

	for companyID := range snap.cover[norm(v.Username)] {
		for _, u := range snap.members[companyID] {
			out[u] = struct{}{}
		}
	}
	out[norm(v.Username)] = struct{}{}
	return out, nil
}

func (r *Resolver) VisibleCompanyIDs(ctx context.Context, v Viewer) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return nil, nil
	}
	all, err := r.CanSeeAllCompanies(ctx, v)
	if err != nil {
		return nil, err
	}
	if all {
		return nil, nil
	}
	seen := map[string]struct{}{snap.companyIDOf(v.Username): {}}
	for companyID := range snap.cover[norm(v.Username)] {
		seen[companyID] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for companyID := range seen {
		out = append(out, companyID)
	}
	sort.Strings(out)
	return out, nil
}

func (r *Resolver) Allows(ctx context.Context, v Viewer, target string) (bool, error) {
	if norm(v.Username) == norm(target) {
		return true, nil
	}
	snap, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	targetCompany := snap.companyIDOf(target)
	if snap.single || snap.companyIDOf(v.Username) == targetCompany || snap.covers(v.Username, targetCompany) {
		return true, nil
	}
	return r.CanSeeAllCompanies(ctx, v)
}

func (r *Resolver) FilterUsernames(ctx context.Context, v Viewer, usernames []string) ([]string, error) {
	visible, err := r.VisibleCompanyUsernames(ctx, v)
	if err != nil {
		return nil, err
	}
	if visible == nil {
		return usernames, nil
	}
	out := make([]string, 0, len(usernames))
	for _, u := range usernames {
		if _, ok := visible[norm(u)]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (r *Resolver) Companies(ctx context.Context) ([]Company, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return []Company{{ID: HQCompanyID, Code: "hq", Name: "本部", Kind: "hq"}}, nil
	}
	out := make([]Company, 0, len(snap.companies))
	for _, c := range snap.companies {
		out = append(out, c)
	}
	return out, nil
}

func (r *Resolver) HoldsViewAll(ctx context.Context, username string) (bool, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	if snap.single {
		return false, nil
	}
	_, ok := snap.viewAll[norm(username)]
	return ok, nil
}

func (r *Resolver) FilterAudience(ctx context.Context, subject string, recipients []string) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return recipients, nil
	}
	subjectCompany := snap.companyIDOf(subject)
	out := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		if snap.companyIDOf(recipient) == subjectCompany || snap.covers(recipient, subjectCompany) {
			out = append(out, recipient)
		}
	}
	return out, nil
}

func (r *Resolver) ReachableForChat(ctx context.Context, v Viewer, target string) (bool, error) {
	ok, err := r.Allows(ctx, v, target)
	if err != nil || ok {
		return ok, err
	}
	snap, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	if snap.single {
		return false, nil
	}
	return snap.covers(target, snap.companyIDOf(v.Username)), nil
}

func (r *Resolver) ChatVisibleUsernames(ctx context.Context, v Viewer) (map[string]struct{}, error) {
	visible, err := r.VisibleCompanyUsernames(ctx, v)
	if err != nil || visible == nil {
		return visible, err
	}
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	for _, username := range snap.coveringUsernames(snap.companyIDOf(v.Username)) {
		visible[username] = struct{}{}
	}
	return visible, nil
}

func (r *Resolver) FilterAudienceForChat(ctx context.Context, subject string, recipients []string) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return recipients, nil
	}
	subjectCompany := snap.companyIDOf(subject)
	out := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		recipientCompany := snap.companyIDOf(recipient)
		if recipientCompany == subjectCompany || snap.covers(recipient, subjectCompany) || snap.covers(subject, recipientCompany) {
			out = append(out, recipient)
		}
	}
	return out, nil
}

func (r *Resolver) RootID(ctx context.Context) (string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return "", err
	}
	if snap.single || snap.rootID == "" {
		return HQCompanyID, nil
	}
	return snap.rootID, nil
}

func (r *Resolver) Covers(ctx context.Context, username, companyID string) (bool, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	if snap.single {
		return false, nil
	}
	return snap.covers(username, companyID), nil
}

func (r *Resolver) CoveringUsernames(ctx context.Context, companyID string) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return nil, nil
	}
	return snap.coveringUsernames(companyID), nil
}

func (r *Resolver) AncestorsOf(ctx context.Context, companyID string) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return []string{HQCompanyID}, nil
	}
	return snap.ancestors(companyID), nil
}

func (r *Resolver) LegalEntityOf(ctx context.Context, companyID string) (Company, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return Company{}, err
	}
	hq := Company{ID: HQCompanyID, Code: "hq", Name: "本部", Kind: "hq"}
	if snap.single {
		return hq, nil
	}
	for _, id := range snap.ancestors(companyID) {
		if c, ok := snap.companies[id]; ok && (c.Kind == "hq" || c.Kind == "subsidiary") {
			return c, nil
		}
	}
	if c, ok := snap.companies[snap.rootID]; ok {
		return c, nil
	}
	return hq, nil
}

func (s *snapshot) ancestors(companyID string) []string {
	out := []string{companyID}
	cur := companyID
	for cur != s.rootID && len(out) <= len(s.parent)+1 {
		next, ok := s.parent[cur]
		if !ok {
			next = s.rootID
		}
		out = append(out, next)
		cur = next
	}
	return out
}

func (r *Resolver) CompanyAdminScope(ctx context.Context, v Viewer) (bool, []string, error) {
	snap, snapErr := r.load(ctx)
	if snapErr == nil && !snap.single {
		if _, ok := snap.rootAdmin[norm(v.Username)]; ok {
			return true, nil, nil
		}
	}
	var bit bool
	var err error
	if r.hasViewAll != nil {
		bit, err = r.hasViewAll(ctx, v)
	} else {
		bit, _, err = platformauthz.HasPermission(ctx, r.db, v.Username, v.UID, v.Roles, PermissionViewAll)
	}
	if err != nil {
		return false, nil, err
	}
	if bit {
		return true, nil, nil
	}
	if snapErr != nil {
		return false, nil, snapErr
	}
	if snap.single {
		return false, nil, nil
	}
	set := snap.adminCover[norm(v.Username)]
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return false, out, nil
}

func (r *Resolver) AdminCovers(ctx context.Context, v Viewer, companyID string) (bool, error) {
	all, ids, err := r.CompanyAdminScope(ctx, v)
	if err != nil || all {
		return all, err
	}
	for _, id := range ids {
		if id == companyID {
			return true, nil
		}
	}
	return false, nil
}

func (r *Resolver) SubtreeOf(ctx context.Context, companyID string) ([]string, error) {
	snap, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	if snap.single {
		return []string{companyID}, nil
	}
	return snap.subtree(companyID), nil
}

func ForbiddenBody(message string) map[string]any {
	if strings.TrimSpace(message) == "" {
		message = "不在同一家公司,无权访问"
	}
	return map[string]any{"error": ErrorCode, "message": message}
}

func NewStatic(userCompany map[string]string, companies []Company, viewAll func(Viewer) bool) *Resolver {
	r, err := NewStaticTree(userCompany, companies, nil, nil, viewAll)
	if err != nil {
		panic(err)
	}
	return r
}

func NewStaticTree(userCompany map[string]string, companies []Company, parentOf map[string]string, grants []Grant, viewAll func(Viewer) bool) (*Resolver, error) {
	snap := newSnapshot()
	snap.companies[HQCompanyID] = Company{ID: HQCompanyID, Code: "hq", Name: "本部", Kind: "hq"}
	for _, c := range companies {
		snap.companies[c.ID] = c
	}
	for u, id := range userCompany {
		snap.userComp[norm(u)] = id
		snap.members[id] = append(snap.members[id], norm(u))
		if viewAll != nil && viewAll(Viewer{Username: norm(u)}) {
			snap.viewAll[norm(u)] = struct{}{}
		}
	}
	parents := map[string]string{HQCompanyID: ""}
	addNode := func(id string) {
		if _, ok := parents[id]; ok || id == "" {
			return
		}
		parent := HQCompanyID
		if p, ok := parentOf[id]; ok {
			parent = p
		}
		parents[id] = parent
	}
	for id := range snap.companies {
		addNode(id)
	}
	for _, id := range snap.userComp {
		addNode(id)
	}
	for id, p := range parentOf {
		addNode(id)
		addNode(p)
	}
	if err := snap.buildTree(parents, grants); err != nil {
		return nil, err
	}
	fixed := time.Unix(0, 0)
	snap.loadedAt = fixed
	return &Resolver{
		static: true,
		snap:   snap,
		now:    func() time.Time { return fixed },
		hasViewAll: func(_ context.Context, v Viewer) (bool, error) {
			return viewAll != nil && viewAll(v), nil
		},
	}, nil
}
