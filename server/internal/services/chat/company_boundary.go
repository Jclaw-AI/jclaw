package chat

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var errCrossCompany = errors.New(orgboundary.ErrorCode)

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}

func chatViewer(identity requestauth.Identity) orgboundary.Viewer {
	return orgboundary.Viewer{Username: identity.Username, UID: identity.UID, Roles: identity.Roles}
}

func writeCrossCompany(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody(message))
}

func (s *Service) filterContactsForCompany(ctx context.Context, identity requestauth.Identity, contacts []ContactRecord) ([]ContactRecord, error) {
	visible, err := s.companyResolver().ChatVisibleUsernames(ctx, chatViewer(identity))
	if err != nil {
		return nil, err
	}
	if visible == nil {
		return contacts, nil
	}
	out := make([]ContactRecord, 0, len(contacts))
	for _, contact := range contacts {
		if _, ok := visible[normalizeUsername(contact.Username)]; ok {
			out = append(out, contact)
		}
	}
	return out, nil
}

func (s *Service) companyRestricted(ctx context.Context, identity requestauth.Identity) (bool, error) {
	visible, err := s.companyResolver().VisibleCompanyUsernames(ctx, chatViewer(identity))
	if err != nil {
		return false, err
	}
	return visible != nil, nil
}

func (s *Service) ensureSameCompany(ctx context.Context, identity requestauth.Identity, target string) error {
	target = normalizeUsername(target)
	if target == "" {
		return nil
	}

	ok, err := s.companyResolver().ReachableForChat(ctx, chatViewer(identity), target)
	if err != nil {
		return err
	}
	if !ok {
		return errCrossCompany
	}
	return nil
}

func (s *Service) ensureDirectPeerSameCompany(ctx context.Context, identity requestauth.Identity, channel ChannelRecord) error {
	if !isDirectChannelType(channel.Type) {
		return nil
	}
	contacts, err := s.contactsCached(ctx)
	if err != nil {
		return err
	}
	byUsername := make(map[string]ContactRecord, len(contacts))
	byMattermostID := make(map[string]ContactRecord, len(contacts))
	for _, contact := range contacts {
		byUsername[normalizeUsername(contact.Username)] = contact
		if id := strings.TrimSpace(contact.MattermostUserID); id != "" {
			byMattermostID[id] = contact
		}
	}
	peerIDs := directChannelUserIDs(channel.Name)
	peer, found := directChannelContact(channel, peerIDs, byUsername, byMattermostID, normalizeUsername(identity.Username), strings.TrimSpace(identity.UID))
	if !found {

		return nil
	}
	return s.ensureSameCompany(ctx, identity, peer.Username)
}

func (s *Service) ensureGroupMessageSameCompany(ctx context.Context, identity requestauth.Identity, channelType string, members func() ([]string, error)) error {
	if !strings.EqualFold(strings.TrimSpace(channelType), "G") {
		return nil
	}
	restricted, err := s.companyRestricted(ctx, identity)
	if err != nil || !restricted {
		return err
	}
	usernames, err := members()
	if err != nil {
		return err
	}
	resolver := s.companyResolver()
	self := normalizeUsername(identity.Username)
	for _, member := range usernames {
		member = normalizeUsername(member)
		if member == "" || member == self {
			continue
		}
		holds, err := resolver.HoldsViewAll(ctx, member)
		if err != nil {
			return err
		}
		if holds {
			continue
		}
		allowed, err := resolver.Allows(ctx, chatViewer(identity), member)
		if err != nil {
			return err
		}
		if !allowed {
			return errCrossCompany
		}
	}
	return nil
}

func mattermostProfileUsernames(profiles []mattermostUserProfile) []string {
	out := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		out = append(out, profile.Username)
	}
	return out
}

func (s *Service) channelCrossCompanyReadOnly(ctx context.Context, identity requestauth.Identity, channel ChannelRecord, groupMembers func(channelID string) ([]string, error)) bool {
	var err error
	switch {
	case isDirectChannelType(channel.Type):
		if channel.IsBot {
			return false
		}
		if channel.Peer != nil {
			err = s.ensureSameCompany(ctx, identity, channel.Peer.Username)
		} else {
			err = s.ensureDirectPeerSameCompany(ctx, identity, channel)
		}
	case strings.EqualFold(strings.TrimSpace(channel.Type), "G"):
		err = s.ensureGroupMessageSameCompany(ctx, identity, channel.Type, func() ([]string, error) {
			return groupMembers(channel.ID)
		})
	}
	if err != nil && !errors.Is(err, errCrossCompany) {
		etagjson.MarkDegraded(ctx)
	}
	return errors.Is(err, errCrossCompany)
}

func (s *Service) annotateCrossCompanyReadOnly(ctx context.Context, identity requestauth.Identity, summary ChannelSummary, groupMembers func(channelID string) ([]string, error)) ChannelSummary {
	restricted, err := s.companyRestricted(ctx, identity)
	if err != nil {
		etagjson.MarkDegraded(ctx)
	}
	if err != nil || !restricted {
		return summary
	}
	for i := range summary.Channels {
		summary.Channels[i].CrossCompanyReadOnly = s.channelCrossCompanyReadOnly(ctx, identity, summary.Channels[i], groupMembers)
	}
	return summary
}

func (s *Service) contactCompanyFields(ctx context.Context) func(username string) (string, string) {
	resolver := s.companyResolver()
	return func(username string) (string, string) {
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return "", ""
		}
		return company.ID, company.Name
	}
}

func (s *Service) companyTeamOf(ctx context.Context, username string) (string, error) {
	company, err := s.companyResolver().CompanyOf(ctx, username)
	if err != nil {
		return "", err
	}
	team := strings.TrimSpace(company.MMTeamID)
	if team == "" && (company.ID == orgboundary.HQCompanyID || company.ID == "") {
		team = strings.TrimSpace(s.config.MattermostTeamID)
	}
	return team, nil
}

func publicChannelViewer(ctx context.Context, username string) requestauth.Identity {
	if identity, ok := companyViewerFrom(ctx); ok && normalizeUsername(identity.Username) == normalizeUsername(username) {
		return identity
	}
	return requestauth.Identity{Username: username}
}

func (s *Service) publicChannelBlockedForCompany(ctx context.Context, username, channelType, teamID string) (bool, error) {
	if !strings.EqualFold(strings.TrimSpace(channelType), "O") {
		return false, nil
	}
	restricted, err := s.companyRestricted(ctx, publicChannelViewer(ctx, username))
	if err != nil || !restricted {
		return false, err
	}
	team, err := s.companyTeamOf(ctx, username)
	if err != nil {
		return false, err
	}
	teamID = strings.TrimSpace(teamID)
	return team == "" || teamID == "" || teamID != team, nil
}

func (s *Service) filterPublicChannelsForCompany(ctx context.Context, username string, summary ChannelSummary) (ChannelSummary, error) {
	channels := make([]ChannelRecord, 0, len(summary.Channels))
	totalUnread, totalMentions := 0, 0
	for _, channel := range summary.Channels {
		blocked, err := s.publicChannelBlockedForCompany(ctx, username, channel.Type, channel.TeamID)
		if err != nil {
			return summary, err
		}
		if blocked {
			continue
		}
		channels = append(channels, channel)
		totalUnread += channel.Unread
		totalMentions += channel.MentionCount
	}
	summary.Channels = channels
	summary.Count = len(channels)
	summary.TotalUnread = totalUnread
	summary.TotalMentions = totalMentions
	return summary, nil
}

func (s *Service) companiesSplit(ctx context.Context) (bool, error) {
	companies, err := s.companyResolver().Companies(ctx)
	if err != nil {
		return false, err
	}
	return len(companies) > 1, nil
}

func (s *Service) chatSearchPublicScope(ctx context.Context, identity requestauth.Identity) (bool, string, error) {
	restricted, err := s.companyRestricted(ctx, identity)
	if err != nil || !restricted {
		return false, "", err
	}
	team, err := s.companyTeamOf(ctx, identity.Username)
	if err != nil {
		return false, "", err
	}
	return true, team, nil
}

const chatSearchChannelACL = `SELECT cm.channelid FROM channelmembers cm
JOIN users au ON au.id = cm.userid
JOIN channels ch ON ch.id = cm.channelid
WHERE lower(au.username) = $1
  AND ($2::boolean = false OR ch.type <> 'O' OR (ch.teamid = $3::text AND $3::text <> ''))`

func (s *Service) fanoutRecipientsForCompany(ctx context.Context, members []string, channelType, teamID string) []string {
	if !strings.EqualFold(strings.TrimSpace(channelType), "O") {
		return members
	}
	out := make([]string, 0, len(members))
	dropped := 0
	for _, member := range members {
		blocked, err := s.publicChannelBlockedForCompany(ctx, member, channelType, teamID)
		if err != nil || blocked {
			dropped++
			continue
		}
		out = append(out, member)
	}
	if dropped > 0 {
		log.Printf("[company-boundary] fanout dropped=%d public channel team=%s", dropped, teamID)
	}
	return out
}

func (s *Service) channelCreateTeam(ctx context.Context, identity requestauth.Identity, companyID string) (string, error) {
	resolver := s.companyResolver()
	own, err := resolver.CompanyOf(ctx, identity.Username)
	if err != nil {
		return "", err
	}
	target := own
	if companyID = strings.TrimSpace(companyID); companyID != "" && companyID != own.ID {
		all, err := resolver.CanSeeAllCompanies(ctx, chatViewer(identity))
		if err != nil {
			return "", err
		}
		if !all {
			return "", errCrossCompany
		}
		companies, err := resolver.Companies(ctx)
		if err != nil {
			return "", err
		}
		found := false
		for _, company := range companies {
			if company.ID == companyID || strings.EqualFold(company.Code, companyID) {
				target, found = company, true
				break
			}
		}
		if !found {
			return "", errors.New("company not found")
		}
	}
	team := strings.TrimSpace(target.MMTeamID)
	if team == "" && (target.ID == orgboundary.HQCompanyID || target.ID == "") {
		team = strings.TrimSpace(s.config.MattermostTeamID)
	}
	if team == "" {
		if target.ID == orgboundary.HQCompanyID || target.ID == "" {
			return "", errors.New("JCLAW_MM_TEAM_ID not set")
		}
		return "", errors.New("该公司还没有 Mattermost team，请先在公司管理里创建")
	}
	return team, nil
}

func companyGateFailed(w http.ResponseWriter, err error, message string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errCrossCompany) {
		writeCrossCompany(w, message)
		return true
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
	return true
}

type companyViewerKey struct{}

func withCompanyViewer(ctx context.Context, identity requestauth.Identity) context.Context {
	if strings.TrimSpace(identity.Username) == "" {
		return ctx
	}
	return context.WithValue(ctx, companyViewerKey{}, identity)
}

func companyViewerFrom(ctx context.Context) (requestauth.Identity, bool) {
	identity, ok := ctx.Value(companyViewerKey{}).(requestauth.Identity)
	return identity, ok
}

func (s *Service) withCompanyViewerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if identity, ok := s.sessionIdentity(r); ok {
			r = r.WithContext(withCompanyViewer(r.Context(), identity))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) assistantContacts(ctx context.Context) ([]ContactRecord, error) {
	contacts, err := s.contactsCached(ctx)
	if err != nil {
		return nil, err
	}
	identity, ok := companyViewerFrom(ctx)
	if !ok {
		companies, err := s.companyResolver().Companies(ctx)
		if err != nil {
			return nil, err
		}
		if len(companies) <= 1 {
			return contacts, nil
		}
		log.Printf("[company-boundary] assistant directory requested without a viewer; returning empty list")
		return []ContactRecord{}, nil
	}
	return s.filterContactsForCompany(ctx, identity, contacts)
}

func (s *Service) bossCompanyGateFailed(w http.ResponseWriter, r *http.Request, from string, to string, message string) bool {
	err := s.ensureSameCompany(r.Context(), requestauth.Identity{Username: from}, to)
	if err == nil {
		return false
	}
	if errors.Is(err, errCrossCompany) {
		body := orgboundary.ForbiddenBody(message)
		body["ok"] = false
		writeJSON(w, http.StatusForbidden, body)
		return true
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not verify company boundary"})
	return true
}

func (s *Service) localChannelRecord(ctx context.Context, username string, channelID string) (ChannelRecord, bool, error) {
	summary, err := s.store.ListChannels(ctx, username)
	if err != nil {
		return ChannelRecord{}, false, err
	}
	for _, channel := range summary.Channels {
		if channel.ID == channelID {
			return channel, true, nil
		}
	}
	return ChannelRecord{}, false, nil
}

func (s *Service) mattermostTeamFor(ctx context.Context, username string) string {
	fallback := strings.TrimSpace(s.config.MattermostTeamID)
	company, err := s.companyResolver().CompanyOf(ctx, username)
	if err != nil || strings.TrimSpace(company.MMTeamID) == "" {
		return fallback
	}
	return strings.TrimSpace(company.MMTeamID)
}

func (s *Service) chatFilterUsernames(ctx context.Context, identity requestauth.Identity, usernames []string) ([]string, error) {
	visible, err := s.companyResolver().ChatVisibleUsernames(ctx, chatViewer(identity))
	if err != nil || visible == nil {
		return usernames, err
	}
	out := make([]string, 0, len(usernames))
	for _, username := range usernames {
		if _, ok := visible[normalizeUsername(username)]; ok {
			out = append(out, username)
		}
	}
	return out, nil
}
