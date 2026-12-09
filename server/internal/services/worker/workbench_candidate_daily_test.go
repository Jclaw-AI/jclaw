package worker

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWorkbenchCandidateDailyIDs(t *testing.T) {
	a := []workbenchFactAssociation{{Kind: "daily_evidence", DailyItemID: "plan-a.2026-10-15"}, {Kind: "workbench_marker", DailyItemID: "plan-b.2026-10-16"}, {Kind: "daily_evidence", DailyItemID: "plan-a.2026-10-15"}, {Kind: "issue", DailyItemID: "plan-other"}, {Kind: "pr_sha", DailyItemID: "plan-other"}, {Kind: "daily_evidence", DailyItemID: " bad"}, {Kind: "workbench_marker", DailyItemID: "<bad>"}}
	if got := workbenchCandidateDailyIDs(a); !reflect.DeepEqual(got, []string{"plan-a.2026-10-15", "plan-b.2026-10-16"}) {
		t.Fatalf("unexpected daily association: %v", got)
	}
}
func TestWorkbenchFactsKeepDailyAssociationWithoutSelectingActivity(t *testing.T) {
	var p workbenchFactsPage
	body := `{"prs":[{"repository":"repo","number":1,"url":"https://github.com/example-org/repo/pull/1","association":[{"kind":"workbench_marker","daily_item_id":"day1"}]}],"commits":[{"repository":"repo","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","url":"https://github.com/example-org/repo/commit/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","association":[{"kind":"daily_evidence","daily_item_id":"day2"}]}],"activity_candidates":[{"kind":"pr","repository":"repo","number":2,"url":"https://github.com/example-org/repo/pull/2","basis":"bound_account_recent_activity","candidate_only":true,"daily_item_ids":["day1"]}]}`
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	got := workbenchFactsCandidates(p)
	if len(got) != 2 || !reflect.DeepEqual(got[0].DailyItemIDs, []string{"day1"}) || !reflect.DeepEqual(got[1].DailyItemIDs, []string{"day2"}) {
		t.Fatalf("facts lost exact day IDs: %#v", got)
	}
	activity := workbenchActivityCandidates(p)
	if len(activity) != 1 || len(activity[0].DailyItemIDs) != 0 {
		t.Fatalf("activity acquired automatic associations: %#v", activity)
	}
}
