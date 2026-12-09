package people

import (
	"context"
	"sort"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	mmsync "github.com/Jclaw-AI/jclaw/server/internal/services/mattermost"
)

type groupMembershipClient interface {
	UserGroupChannels(ctx context.Context, userID string) ([]mmsync.GroupChannel, error)
	ChannelMemberIDs(ctx context.Context, channelID string) ([]string, error)
	RemoveChannelMember(ctx context.Context, channelID string, userID string) error
}

type companyGroupPlan struct {
	ChannelID   string   `json:"channel_id"`
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Type        string   `json:"type"`
	Remove      []string `json:"remove"`
	Remaining   int      `json:"remaining"`
	Removable   bool     `json:"removable"`

	ReadOnly bool   `json:"read_only"`
	Error    string `json:"error,omitempty"`
}

func (s *Service) groupClient() groupMembershipClient {
	if s.groupClientOverride != nil {
		return s.groupClientOverride
	}
	if client := s.mattermostTeamClient(); client != nil {
		return client
	}
	return nil
}

func (s *Service) planCompanyGroupRemovals(ctx context.Context, client groupMembershipClient, moved []string, companyOf func(string) (string, error)) ([]companyGroupPlan, error) {
	if client == nil || len(moved) == 0 {
		return []companyGroupPlan{}, nil
	}
	resolver := s.companyResolver()
	viewAllCache := map[string]bool{}
	isViewAll := func(username string) (bool, error) {
		if cached, ok := viewAllCache[username]; ok {
			return cached, nil
		}
		allowed, err := resolver.CanSeeAllCompanies(ctx, orgboundary.Viewer{Username: username})
		if err != nil {
			return false, err
		}
		viewAllCache[username] = allowed
		return allowed, nil
	}
	mmIDs, err := s.mattermostUserIDs(ctx, moved)
	if err != nil {
		return nil, err
	}
	plans := map[string]*companyGroupPlan{}
	members := map[string][]string{}
	order := []string{}
	for _, raw := range moved {
		username := normalizeUsername(raw)
		if viewAll, err := isViewAll(username); err != nil {
			return nil, err
		} else if viewAll {
			continue
		}
		mmID := mmIDs[username]
		if mmID == "" {
			continue
		}
		newCompany, err := companyOf(username)
		if err != nil {
			return nil, err
		}
		channels, err := client.UserGroupChannels(ctx, mmID)
		if err != nil {
			return nil, err
		}
		for _, channel := range channels {
			names, ok := members[channel.ID]
			if !ok {
				ids, err := client.ChannelMemberIDs(ctx, channel.ID)
				if err != nil {
					return nil, err
				}
				names, err = s.usernamesForMattermostIDs(ctx, ids)
				if err != nil {
					return nil, err
				}
				members[channel.ID] = names
			}
			foreign := false
			for _, member := range names {
				if member == username {
					continue
				}
				if viewAll, err := isViewAll(member); err != nil {
					return nil, err
				} else if viewAll {
					continue
				}
				company, err := companyOf(member)
				if err != nil {
					return nil, err
				}
				if company != newCompany {
					foreign = true
					break
				}
			}
			if !foreign {
				continue
			}
			plan, ok := plans[channel.ID]
			if !ok {
				plan = &companyGroupPlan{ChannelID: channel.ID, Name: channel.Name, DisplayName: channel.DisplayName, Type: channel.Type, Remove: []string{}, Removable: channel.Type == "P", ReadOnly: channel.Type == "G"}
				plans[channel.ID] = plan
				order = append(order, channel.ID)
			}
			plan.Remove = append(plan.Remove, username)
		}
	}
	out := make([]companyGroupPlan, 0, len(order))
	for _, id := range order {
		plan := plans[id]
		sort.Strings(plan.Remove)
		plan.Remaining = len(members[id]) - len(plan.Remove)
		out = append(out, *plan)
	}
	return out, nil
}

func (s *Service) applyCompanyGroupRemovals(ctx context.Context, client groupMembershipClient, plans []companyGroupPlan) []companyGroupPlan {
	if client == nil || len(plans) == 0 {
		return plans
	}
	usernames := []string{}
	for _, plan := range plans {
		usernames = append(usernames, plan.Remove...)
	}
	mmIDs, err := s.mattermostUserIDs(ctx, usernames)
	if err != nil {
		for i := range plans {
			plans[i].Error = err.Error()
		}
		return plans
	}
	for i := range plans {
		if !plans[i].Removable {
			continue
		}
		for _, username := range plans[i].Remove {
			if err := client.RemoveChannelMember(ctx, plans[i].ChannelID, mmIDs[normalizeUsername(username)]); err != nil {
				plans[i].Error = err.Error()
				break
			}
		}
	}
	return plans
}

func (s *Service) usernamesForMattermostIDs(ctx context.Context, ids []string) ([]string, error) {
	if s.db == nil || len(ids) == 0 {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lower(username) FROM users WHERE mattermost_user_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		out = append(out, username)
	}
	return out, rows.Err()
}

func (s *Service) companiesOf(ctx context.Context, usernames []string) (map[string]string, error) {
	out := map[string]string{}
	for _, username := range usernames {
		company, err := s.companyResolver().CompanyOf(ctx, username)
		if err != nil {
			return nil, err
		}
		out[normalizeUsername(username)] = company.ID
	}
	return out, nil
}

func (s *Service) handleCompanyMoves(ctx context.Context, before map[string]string, reconcileTeams bool) ([]companyTeamPlan, []companyGroupPlan) {
	s.companyResolver().Invalidate()
	usernames := make([]string, 0, len(before))
	for username := range before {
		usernames = append(usernames, username)
	}
	sort.Strings(usernames)
	after, err := s.companiesOf(ctx, usernames)
	if err != nil {
		return nil, []companyGroupPlan{{Error: err.Error()}}
	}
	moved := []string{}
	for _, username := range usernames {
		if after[username] != before[username] {
			moved = append(moved, username)
		}
	}
	teamPlans := []companyTeamPlan{}
	if reconcileTeams {
		teamPlans, _ = s.reconcileUsernamesTeams(ctx, usernames, false)
	}
	if len(moved) == 0 {
		return teamPlans, []companyGroupPlan{}
	}
	client := s.groupClient()
	companyOf := func(username string) (string, error) {
		company, err := s.companyResolver().CompanyOf(ctx, username)
		return company.ID, err
	}
	plans, err := s.planCompanyGroupRemovals(ctx, client, moved, companyOf)
	if err != nil {
		return teamPlans, []companyGroupPlan{{Error: err.Error()}}
	}
	return teamPlans, s.applyCompanyGroupRemovals(ctx, client, plans)
}
