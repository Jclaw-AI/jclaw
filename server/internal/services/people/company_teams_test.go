package people

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const teamTestSubX = "11111111-1111-4111-8111-111111111111"
const teamTestSubY = "22222222-2222-4222-8222-222222222222"

var teamTestSamCompany = teamTestSubX

type fakeTeamClient struct {
	mu      sync.Mutex
	teams   map[string][]string
	calls   []string
	joinErr error
}

func (f *fakeTeamClient) UserTeamIDs(_ context.Context, userID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.teams[userID]...), nil
}

func (f *fakeTeamClient) JoinTeamID(_ context.Context, teamID, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "join "+teamID+" "+userID)
	return f.joinErr
}

func (f *fakeTeamClient) LeaveTeam(_ context.Context, teamID, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "leave "+teamID+" "+userID)
	return nil
}

func newTeamTestService(client *fakeTeamClient) *Service {
	return &Service{
		config: Config{MattermostTeamID: "team-hq"},
		boundary: orgboundary.NewStatic(
			map[string]string{"bob": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": teamTestSamCompany, "yuki": teamTestSubY},
			[]orgboundary.Company{
				{ID: teamTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary", MMTeamID: "team-x"},
				{ID: teamTestSubY, Code: "suby", Name: "子公司Y", Kind: "subsidiary"},
			},
			func(v orgboundary.Viewer) bool { return v.Username == "boss" }),
		teamClientOverride: client,
	}
}

func TestCompanyTeamPlan(t *testing.T) {
	client := &fakeTeamClient{teams: map[string][]string{
		"mm-sam":  {"team-hq", "team-other"},
		"mm-bob":  {"team-hq"},
		"mm-boss": {"team-hq"},
		"mm-yuki": {"team-hq"},
	}}
	svc := newTeamTestService(client)
	ctx := context.Background()

	sam := svc.planUserTeams(ctx, client, "sam", "mm-sam")
	if strings.Join(sam.Add, ",") != "team-x" || strings.Join(sam.Remove, ",") != "team-hq" {
		t.Errorf("子公司员工应进本公司 team、离开本部 team(不碰非公司 team): %+v", sam)
	}
	if bob := svc.planUserTeams(ctx, client, "bob", "mm-bob"); bob.changes() {
		t.Errorf("对照:本部员工已在本部 team,无需调整: %+v", bob)
	}
	if boss := svc.planUserTeams(ctx, client, "boss", "mm-boss"); strings.Join(boss.Add, ",") != "team-x" || len(boss.Remove) != 0 {
		t.Errorf("view_all 的人应在全部公司的 team: %+v", boss)
	}
	if yuki := svc.planUserTeams(ctx, client, "yuki", "mm-yuki"); yuki.changes() || yuki.Skipped == "" {
		t.Errorf("公司没配 team 时不动、不把人从本部 team 移走,并给出提示: %+v", yuki)
	}
}

func TestCompanyTeamApplyOrder(t *testing.T) {
	client := &fakeTeamClient{teams: map[string][]string{"mm-sam": {"team-hq"}}}
	svc := newTeamTestService(client)
	plan, warning := svc.reconcileUserTeams(context.Background(), "sam", "mm-sam")
	if warning != "" || strings.Join(client.calls, "|") != "join team-x mm-sam|leave team-hq mm-sam" {
		t.Errorf("应先加本公司 team 再离开本部 team: calls=%v warning=%q plan=%+v", client.calls, warning, plan)
	}
	failing := &fakeTeamClient{teams: map[string][]string{"mm-sam": {"team-hq"}}, joinErr: errors.New("mm down")}
	svc = newTeamTestService(failing)
	_, warning = svc.reconcileUserTeams(context.Background(), "sam", "mm-sam")
	for _, call := range failing.calls {
		if strings.HasPrefix(call, "leave") {
			t.Errorf("加入失败时不许移出: %v", failing.calls)
		}
	}
	if !strings.Contains(warning, "MM team 调整失败") {
		t.Errorf("加入失败应给出提示: %q", warning)
	}
}
