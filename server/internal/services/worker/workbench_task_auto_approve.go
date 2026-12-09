package worker

import (
	"context"
	"time"
)

const (
	workbenchTaskAutoApproved     = "workbench_task"
	workbenchTaskAutoApproveNote  = "选了工作台任务，免主管审批"
	workbenchTaskAutoApproveLabel = "auto_approve"
)

func workbenchTaskAutoApprovedMeta(meta map[string]any) bool {
	return stringFromAny(meta["auto_approved"]) == workbenchTaskAutoApproved
}

func workbenchTaskAutoApprovable(planStatus string, wbTask any, wbTaskPresent bool) bool {
	if !wbTaskPresent || wbTask == nil {
		return false
	}
	switch planStatus {
	case "", "draft", "returned", "plan_pending":
		return true
	}
	return false
}

func applyWorkbenchTaskAutoApprove(meta, existing map[string]any, owner string, now time.Time) {
	meta["plan_status"] = "approved"
	meta["auto_approved"] = workbenchTaskAutoApproved
	planAutoStartMeta(meta, existing, owner, now)
}

func (s *Service) afterWorkbenchTaskAutoApprove(ctx context.Context, rec TaskRecord) {
	s.settleFeedRef(ctx, "task", rec.ID, []string{feedPlanSubmitted}, nil)
	_ = s.syncPlanRecurringTemplate(ctx, rec)
	if owner := planItemOwner(rec); owner != "" {
		s.recomputePlanTimeline(ctx, owner, time.Now().UTC(), nil)
	}
}
