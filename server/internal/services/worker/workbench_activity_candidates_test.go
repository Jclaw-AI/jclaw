package worker

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestWorkbenchActivityCandidatesSeparatedFromFacts(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	page := func(raw string) workbenchFactsPage {
		t.Helper()
		var p workbenchFactsPage
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := page(`{"schema_version":1,"task_id":"wt-1","employee_id":"e-1","snapshot_id":"s1",
	  "repository_sources":[{"repository":"web-app","stale":false}],
	  "prs":[{"repository":"web-app","number":972,"url":"https://github.com/example-org/web-app/pull/972","title":"任务事实 PR","merged_at":"2026-10-10T12:00:00Z"}],
	  "commits":[],"deployments":[],"unresolved_refs":[],
	  "activity_candidates":[
	    {"kind":"pr","repository":"web-app","number":968,"title":"近期 PR","url":"https://github.com/example-org/web-app/pull/968","at":"2026-10-09T14:00:00Z","author":"example-user","candidate_only":true,"basis":"bound_account_recent_activity"},
	    {"kind":"commit","repository":"web-app","sha":"` + sha + `","title":"近期 commit","url":"https://github.com/example-org/web-app/commit/` + sha + `","at":"2026-10-10T01:00:00+09:00","candidate_only":true,"basis":"bound_account_recent_activity"},
	    {"kind":"pr","repository":"web-app","number":1,"title":"没标候选","url":"https://github.com/example-org/web-app/pull/1","candidate_only":false,"basis":"bound_account_recent_activity"},
	    {"kind":"pr","repository":"web-app","number":2,"title":"没有依据","url":"https://github.com/example-org/web-app/pull/2","candidate_only":true},
	    {"kind":"commit","repository":"web-app","sha":"abc","title":"短 sha","url":"https://github.com/example-org/web-app/commit/abc","candidate_only":true,"basis":"bound_account_recent_activity"},
	    {"kind":"pr","repository":"https://evil/x","number":3,"title":"外仓","url":"https://github.com/x/y/pull/3","candidate_only":true,"basis":"bound_account_recent_activity"}
	  ],
	  "candidate_notice":"仅为本人近 7 日活动候选,不代表任务成果","next_cursor":"c2"}`)
	second := page(`{"schema_version":1,"task_id":"wt-1","employee_id":"e-1","snapshot_id":"s1",
	  "repository_sources":[{"repository":"web-app","stale":true}],
	  "prs":[],"commits":[],"deployments":[],"unresolved_refs":[],
	  "activity_candidates":[{"kind":"deployment","repository":"web-app","number":55,"title":"production","url":"https://github.com/example-org/web-app/deployments","at":"2026-10-10T03:00:00Z","candidate_only":true,"basis":"bound_account_recent_activity"}],
	  "next_cursor":null}`)

	result := workbenchFactsResult{Candidates: []workbenchCandidate{}, Activity: []workbenchActivityCandidate{}}
	result.addPage(first)
	result.addPage(second)

	if len(result.Candidates) != 1 || result.Candidates[0].Number != 972 {
		t.Fatalf("明确事实应只含任务事实 PR 972: %+v", result.Candidates)
	}

	if !result.ActivitySupported || len(result.Activity) != 3 {
		t.Fatalf("近期候选应有 3 条合规记录: %+v", result.Activity)
	}
	pr := result.Activity[0]
	if pr.Number != 968 || pr.Author != "example-user" || pr.Basis != "bound_account_recent_activity" || !pr.CandidateOnly || pr.At != "2026-10-09T23:00:00+09:00" {
		t.Fatalf("候选字段应保留依据/标记/作者/JST 时间: %+v", pr)
	}
	if result.Activity[1].SHA != sha || result.Activity[2].Kind != "deployment" || result.Activity[2].Number != 55 {
		t.Fatalf("commit / deployment 候选: %+v", result.Activity)
	}
	if result.CandidateNotice == "" || !result.Stale {
		t.Fatalf("候选说明与源新鲜度应带上: notice=%q stale=%v", result.CandidateNotice, result.Stale)
	}

	b, _ := json.Marshal(result.Activity[0])
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["candidate_only"] != true || m["basis"] != "bound_account_recent_activity" || m["number"] != float64(968) {
		t.Fatalf("前端形状: %s", b)
	}

	old := workbenchFactsResult{Candidates: []workbenchCandidate{}, Activity: []workbenchActivityCandidate{}}
	old.addPage(page(`{"schema_version":1,"prs":[],"commits":[],"deployments":[]}`))
	if old.ActivitySupported {
		t.Fatal("没给 activity_candidates 字段时应标未接通")
	}
	empty := workbenchFactsResult{Candidates: []workbenchCandidate{}, Activity: []workbenchActivityCandidate{}}
	empty.addPage(page(`{"schema_version":1,"prs":[],"commits":[],"deployments":[],"activity_candidates":[]}`))
	if !empty.ActivitySupported || len(empty.Activity) != 0 {
		t.Fatal("给了空数组 = 已接通、确实没有候选")
	}

	many := `{"schema_version":1,"prs":[],"commits":[],"deployments":[],"activity_candidates":[`
	for i := 1; i <= 205; i++ {
		if i > 1 {
			many += ","
		}
		many += fmt.Sprintf(`{"kind":"pr","repository":"r","number":%d,"title":"t","url":"https://github.com/example-org/r/pull/%d","candidate_only":true,"basis":"b"}`, i, i)
	}
	many += `]}`
	capped := workbenchFactsResult{Candidates: []workbenchCandidate{}, Activity: []workbenchActivityCandidate{}}
	capped.addPage(page(many))
	if len(capped.Activity) != 200 || !capped.ActivityTruncated || capped.Truncated {
		t.Fatalf("近期候选封顶 200 且单独记截断: n=%d at=%v t=%v", len(capped.Activity), capped.ActivityTruncated, capped.Truncated)
	}
}
