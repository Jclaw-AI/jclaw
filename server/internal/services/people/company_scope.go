package people

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type peopleCompanyScope struct {
	identity requestauth.Identity
	visible  map[string]struct{}
	guard    DepartmentCompanyGuard
}

func (s *Service) companyScopeFor(ctx context.Context, identity requestauth.Identity) (peopleCompanyScope, error) {
	resolver := s.companyResolver()
	viewer := viewerOf(identity)
	visible, err := resolver.VisibleCompanyUsernames(ctx, viewer)
	if err != nil {
		return peopleCompanyScope{}, err
	}
	guard, err := departmentGuardFor(ctx, resolver, viewer, visible == nil)
	if err != nil {
		return peopleCompanyScope{}, err
	}
	return peopleCompanyScope{identity: identity, visible: visible, guard: guard}, nil
}

func departmentGuardFor(ctx context.Context, resolver *orgboundary.Resolver, viewer orgboundary.Viewer, viewAll bool) (DepartmentCompanyGuard, error) {
	company, err := resolver.CompanyOf(ctx, viewer.Username)
	if err != nil {
		return DepartmentCompanyGuard{}, err
	}
	guard := DepartmentCompanyGuard{ViewAll: viewAll, ViewerCompanyID: company.ID}
	if viewAll {
		return guard, nil
	}
	ids, err := resolver.VisibleCompanyIDs(ctx, viewer)
	if err != nil {
		return DepartmentCompanyGuard{}, err
	}
	if ids != nil {
		guard.CoveredCompanyIDs = make(map[string]bool, len(ids))
		for _, id := range ids {
			guard.CoveredCompanyIDs[strings.ToLower(id)] = true
		}
	}
	return guard, nil
}

func (s *Service) requestCompanyScope(r *http.Request) (peopleCompanyScope, error) {
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		return peopleCompanyScope{guard: DepartmentCompanyGuard{ViewAll: true}}, nil
	}
	return s.companyScopeFor(r.Context(), identity)
}

func (p peopleCompanyScope) allows(username string) bool {
	if p.visible == nil {
		return true
	}
	_, ok := p.visible[normalizeUsername(username)]
	return ok
}

func (p peopleCompanyScope) filterEmployees(employees map[string]EmployeeRecord) map[string]EmployeeRecord {
	if p.visible == nil {
		return employees
	}
	out := make(map[string]EmployeeRecord, len(employees))
	for username, record := range employees {
		if strings.HasPrefix(username, "_") || p.allows(username) {
			out[username] = record
		}
	}
	return out
}

func (s *Service) decorateCompanies(ctx context.Context, employees map[string]EmployeeRecord) {
	resolver := s.companyResolver()
	for username, record := range employees {
		if strings.HasPrefix(username, "_") || record == nil {
			continue
		}
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return
		}
		record["company_id"] = company.ID
		record["company_name"] = company.Name
	}
}

func (s *Service) targetDepartmentCompany(ctx context.Context, body EmployeeRecord) (string, bool, error) {
	if s.org == nil {
		return "", false, nil
	}
	for _, key := range []string{"department_id", "department_key", "department_ref"} {
		if ref := strings.TrimSpace(body.stringValue(key)); ref != "" {
			dept, found, err := s.org.GetDepartment(ctx, ref)
			if err != nil {
				return "", true, err
			}
			if !found {
				return "", false, nil
			}
			return dept.CompanyID, true, nil
		}
	}
	name := strings.TrimSpace(body.stringValue("department"))
	if name == "" {
		return "", false, nil
	}
	departments, err := s.org.ListDepartments(ctx)
	if err != nil {
		return "", true, err
	}
	for _, dept := range departments {
		if strings.EqualFold(strings.TrimSpace(dept.Name), name) {
			return dept.CompanyID, true, nil
		}
	}

	return orgboundary.HQCompanyID, true, nil
}

func (s *Service) ensureEmployeeWriteAllowed(ctx context.Context, scope peopleCompanyScope, target string, body EmployeeRecord) error {
	if target != "" && !scope.allows(target) {
		return ErrCrossCompanyDepartment
	}
	if scope.guard.ViewAll {
		return nil
	}
	companyID, specified, err := s.targetDepartmentCompany(ctx, body)
	if err != nil {
		return err
	}
	if specified && !scope.guard.allows(companyID) {
		return ErrCrossCompanyDepartment
	}

	if !specified && target == "" && s.org != nil && !scope.guard.allows(orgboundary.HQCompanyID) {
		return ErrDepartmentRequired
	}
	return nil
}

func writePeopleCompanyError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrDepartmentRequired) {
		message := "请选择本公司的部门(不选部门会落在本部)"
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "department_required", "error": message, "message": message})
		return true
	}
	if errors.Is(err, ErrCrossCompanyDepartment) {
		writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody("不在同一家公司,无权查看或修改此员工"))
		return true
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
	return true
}

func filterDepartmentItemsForGuard(items []map[string]any, names []string, guard DepartmentCompanyGuard) ([]map[string]any, []string) {
	if guard.ViewAll {
		return items, names
	}
	keptItems := make([]map[string]any, 0, len(items))
	dropped := map[string]struct{}{}
	for _, item := range items {
		companyID, has := item["company_id"].(string)
		if has && companyID != "" && !guard.allows(companyID) {
			if name, _ := item["name"].(string); name != "" {
				dropped[strings.TrimSpace(name)] = struct{}{}
			}
			continue
		}
		keptItems = append(keptItems, item)
	}
	keptNames := make([]string, 0, len(names))
	for _, name := range names {
		if _, gone := dropped[strings.TrimSpace(name)]; !gone {
			keptNames = append(keptNames, name)
		}
	}
	return keptItems, keptNames
}
