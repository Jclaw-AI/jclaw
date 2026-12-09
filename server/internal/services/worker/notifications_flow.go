package worker

type NotifFlowStep struct {
	Label     string   `json:"label"`
	Approvers []string `json:"approvers"`
	Status    string   `json:"status"`
	By        string   `json:"by,omitempty"`
	At        string   `json:"at,omitempty"`
	Note      string   `json:"note,omitempty"`
}

type NotifFlow struct {
	Steps   []NotifFlowStep `json:"steps"`
	Current int             `json:"current"`
	Status  string          `json:"status"`
	Summary string          `json:"summary"`
}

func (dc *feedDecorationContext) managerChainFlow(locale string, actionable bool, done, by string) *NotifFlow {
	label := mustNotifText(locale, "notif.flow.step.manager_chain")
	step := NotifFlowStep{Label: label, Approvers: []string{dc.displayName(dc.viewer)}, Status: "pending"}
	flow := &NotifFlow{Current: 0, Status: "pending", Summary: label}
	switch {
	case done != "":
		step.Status, flow.Status, flow.Current = done, done, -1
		if by != "" {
			step.By = dc.displayName(by)
		}
	case actionable:
		step.Status = "current"
	}
	flow.Steps = []NotifFlowStep{step}
	return flow
}

func (dc *feedDecorationContext) attachNotifFlow(locale string, item *NotificationFeedItem) {
	switch item.Category {
	case notifCatPlan:
		if item.Kind == feedPlanSubmitted {
			done := ""
			taskID := firstNonEmpty(stringFromAny(item.Payload["task_id"]), item.RefID)
			switch dc.planning[taskID] {
			case "approved":
				done = "approved"
			case "returned":
				done = "returned"
			}
			item.Flow = dc.managerChainFlow(locale, item.Actionable, done, "")
		}
	}
}
