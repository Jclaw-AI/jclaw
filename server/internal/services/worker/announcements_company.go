package worker

import (
	"context"
	"encoding/json"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const announcementTargetAll = "*"

type announcementAudienceViewer struct {
	unlimited bool
	companyID string
}

var announcementAudienceSQL = `($5::boolean
  OR '*' = ANY(target_company_ids)
  OR $6::text = ANY(target_company_ids)
  OR (target_company_ids IS NULL AND ` + sqlref.UUIDEq("company_id", "$6") + `))`

func (s *Service) announcementViewer(r *http.Request) (announcementAudienceViewer, error) {
	resolver := s.companyResolver()
	viewer := announcementAudienceViewer{unlimited: true}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		return viewer, nil
	}
	visible, err := s.companyVisible(r.Context(), workerViewer(identity))
	if err != nil {
		return viewer, err
	}
	if visible == nil {
		return viewer, nil
	}
	company, err := resolver.CompanyOf(r.Context(), identity.Username)
	if err != nil {
		return viewer, err
	}
	viewer.unlimited = false
	viewer.companyID = company.ID
	return viewer, nil
}

func announcementTargetCompanies(ctx context.Context, resolver *orgboundary.Resolver, item Announcement) (bool, map[string]bool, error) {
	if item.TargetCompanyIDs == nil {
		company, err := resolver.CompanyOf(ctx, item.CreatedBy)
		if err != nil {
			return false, nil, err
		}
		return false, map[string]bool{company.ID: true}, nil
	}
	out := map[string]bool{}
	for _, id := range item.TargetCompanyIDs {
		id = strings.TrimSpace(id)
		if id == announcementTargetAll {
			return true, nil, nil
		}
		out[id] = true
	}
	return false, out, nil
}

func (s *Service) announcementRecipients(ctx context.Context, item Announcement, recipients []string) ([]string, error) {
	resolver := s.companyResolver()
	all, companies, err := announcementTargetCompanies(ctx, resolver, item)
	if err != nil {
		return nil, err
	}
	if all {
		return recipients, nil
	}
	out := make([]string, 0, len(recipients))
	for _, username := range recipients {
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return nil, err
		}
		if companies[company.ID] {
			out = append(out, username)
		}
	}
	return out, nil
}

func (s *Service) announcementAuthorInCompany(ctx context.Context, identity requestauth.Identity, author string) bool {
	if normalizeUsername(author) == normalizeUsername(identity.Username) || strings.TrimSpace(author) == "" {
		return true
	}
	allowed, err := s.companyAllows(ctx, workerViewer(identity), author)
	return err == nil && allowed
}

type announcementTargetError struct {
	status  int
	payload map[string]any
}

func (e *announcementTargetError) write(w http.ResponseWriter) {
	writeJSON(w, e.status, e.payload)
}

func (s *Service) parseAnnouncementTargets(ctx context.Context, identity requestauth.Identity, body map[string]any) (any, *announcementTargetError) {
	raw, present := body["target_company_ids"]
	if !present || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, &announcementTargetError{http.StatusBadRequest, map[string]any{"error": "target_company_ids 必须是数组或 null"}}
	}
	targets := []string{}
	seen := map[string]bool{}
	for _, value := range list {
		id := strings.TrimSpace(stringFromAny(value))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		targets = append(targets, id)
	}
	if len(targets) == 0 {
		return nil, &announcementTargetError{http.StatusBadRequest, map[string]any{"error": "target_company_ids 不能为空数组;发本公司请传 null"}}
	}
	resolver := s.companyResolver()
	viewAll, err := resolver.CanSeeAllCompanies(ctx, workerViewer(identity))
	if err != nil {
		return nil, &announcementTargetError{http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"}}
	}
	if seen[announcementTargetAll] {
		if len(targets) != 1 {
			return nil, &announcementTargetError{http.StatusBadRequest, map[string]any{"error": `全集团请只传 ["*"]`}}
		}
		if !viewAll {
			return nil, &announcementTargetError{http.StatusForbidden, orgboundary.ForbiddenBody("只有能查看全部公司的人才能发全集团公告")}
		}
		encoded, _ := json.Marshal(targets)
		return string(encoded), nil
	}
	companies, err := resolver.Companies(ctx)
	if err != nil {
		return nil, &announcementTargetError{http.StatusInternalServerError, map[string]any{"error": "could not list companies"}}
	}
	known := map[string]bool{}
	for _, company := range companies {
		known[company.ID] = true
	}
	for _, id := range targets {
		if !known[id] {
			return nil, &announcementTargetError{http.StatusBadRequest, map[string]any{"error": "未知的公司:" + id}}
		}
	}
	if !viewAll {
		own, err := resolver.CompanyOf(ctx, identity.Username)
		if err != nil {
			return nil, &announcementTargetError{http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"}}
		}
		if len(targets) != 1 || targets[0] != own.ID {
			return nil, &announcementTargetError{http.StatusForbidden, orgboundary.ForbiddenBody("只能给本公司发公告")}
		}
	}
	encoded, _ := json.Marshal(targets)
	return string(encoded), nil
}
