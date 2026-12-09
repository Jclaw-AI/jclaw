package worker

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

type planChainOverrun struct {
	Title      string  `json:"title"`
	Original   float64 `json:"original_hours"`
	Spent      float64 `json:"spent_hours"`
	Ratio      float64 `json:"ratio"`
	RolledOver bool    `json:"rolled_over"`
}

type planUserOverrun struct {
	Username     string             `json:"username"`
	Chains       int                `json:"chains"`
	Rollovers    int                `json:"rollovers"`
	RolloverRate float64            `json:"rollover_rate"`
	EstTotal     float64            `json:"est_total"`
	ActualTotal  float64            `json:"actual_total"`
	OverrunRatio float64            `json:"overrun_ratio"`
	Top          []planChainOverrun `json:"top"`
}

func computePlanOverrun(items []TaskRecord, weekOf string) []planUserOverrun {
	weekOf = normalizeWeekOfKey(weekOf)
	type chainAgg struct {
		title    string
		original float64
		spent    float64
		rolled   bool
		inWeek   bool
	}
	byUser := map[string]map[string]*chainAgg{}
	for _, it := range items {
		owner := planItemOwner(it)
		if owner == "" {
			continue
		}
		sid := planSeriesID(it)
		chains := byUser[owner]
		if chains == nil {
			chains = map[string]*chainAgg{}
			byUser[owner] = chains
		}
		c := chains[sid]
		if c == nil {
			c = &chainAgg{}
			chains[sid] = c
		}
		m := it.Metadata
		isHead := strings.TrimSpace(stringFromAny(m["continues_from"])) == ""
		if isHead || c.title == "" {
			c.title = firstString(it.Title, c.title)
		}
		if isHead {
			c.original = numFromAny(m["estimate_hours"])
			c.inWeek = normalizeWeekOfKey(stringFromAny(m["week_of"])) == weekOf
		} else {
			c.rolled = true
		}
		if strings.EqualFold(it.Status, "done") {
			consumed := numFromAny(m["actual_hours"])
			if consumed <= 0 {
				consumed = numFromAny(m["estimate_hours"])
			}
			c.spent += consumed
		}
	}
	out := []planUserOverrun{}
	for user, chains := range byUser {
		agg := planUserOverrun{Username: user}
		tops := []planChainOverrun{}
		for _, c := range chains {
			if !c.inWeek {
				continue
			}
			agg.Chains++
			agg.EstTotal += c.original
			agg.ActualTotal += c.spent
			ratio := 0.0
			if c.original > 0 {
				ratio = c.spent / c.original
			}
			if c.rolled {
				agg.Rollovers++
			}
			if c.rolled || ratio > 1.001 {
				tops = append(tops, planChainOverrun{Title: c.title, Original: round1(c.original), Spent: round1(c.spent), Ratio: round2(ratio), RolledOver: c.rolled})
			}
		}
		if agg.Chains == 0 {
			continue
		}
		agg.RolloverRate = round2(float64(agg.Rollovers) / float64(agg.Chains))
		if agg.EstTotal > 0 {
			agg.OverrunRatio = round2(agg.ActualTotal / agg.EstTotal)
		}
		agg.EstTotal, agg.ActualTotal = round1(agg.EstTotal), round1(agg.ActualTotal)
		sort.Slice(tops, func(i, j int) bool { return tops[i].Ratio > tops[j].Ratio })
		if len(tops) > 5 {
			tops = tops[:5]
		}
		agg.Top = tops
		out = append(out, agg)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].OverrunRatio != out[j].OverrunRatio {
			return out[i].OverrunRatio > out[j].OverrunRatio
		}
		return out[i].RolloverRate > out[j].RolloverRate
	})
	return out
}

func round2(v float64) float64 { return float64(int(v*100+0.5)) / 100 }

func (s *Service) handlePlanOverrun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	actor := normalizeUsername(identity.Username)
	if !s.isSelfPlanManager(r.Context(), actor, identity.Roles) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "仅部长/社长可查看超支榜"})
		return
	}
	weekOf := normalizeWeekOfKey(firstString(r.URL.Query().Get("week_of"), isoWeekOf(time.Now().In(workerLocation()))))
	users := s.planOverrunForManager(r.Context(), actor, weekOf)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "week_of": weekOf, "users": users})
}

func (s *Service) planOverrunForManager(ctx context.Context, manager, weekOf string) []planUserOverrun {
	visible, _, err := s.teamVisibleUsernames(manager)
	if err != nil || visible == nil {
		visible = map[string]struct{}{}
	}
	visible[normalizeUsername(manager)] = struct{}{}
	owners := make([]string, 0, len(visible))
	for user := range visible {
		owners = append(owners, user)
	}

	items, err := s.planItemsNarrowed(ctx, "plan-overrun", "", "", false, func(q *TaskQuery) { q.Owners = owners })
	if err != nil {
		return nil
	}
	scoped := items[:0:0]
	for _, it := range items {
		if _, ok := visible[normalizeUsername(planItemOwner(it))]; ok {
			scoped = append(scoped, it)
		}
	}
	return computePlanOverrun(scoped, weekOf)
}

func shouldSendWeeklyOverrun(now time.Time) bool {
	local := now.In(workerLocation())
	return local.Weekday() == time.Monday && local.Hour() == 9
}

func (s *Service) dispatchWeeklyOverrunReport(ctx context.Context, now time.Time) {
	if s.feed == nil || !shouldSendWeeklyOverrun(now) {
		return
	}
	lastWeek := isoWeekOf(now.In(workerLocation()).AddDate(0, 0, -7))
	employees, err := orgscope.Directory(ctx, s.db)
	if err != nil || len(employees) == 0 {
		return
	}
	for username, emp := range employees {
		if !emp.Active {
			continue
		}
		role := digestRole(emp, employees)
		if role != "manager" && role != "boss" {
			continue
		}
		manager := normalizeUsername(username)
		users := s.planOverrunForManager(ctx, manager, lastWeek)
		lines := []string{}
		names := s.userDisplayNames(ctx, len(users) > 0)
		for _, u := range users {
			if u.Username == manager {
				continue
			}
			if u.Rollovers == 0 && u.OverrunRatio <= 1.001 {
				continue
			}

			lines = append(lines, fmt.Sprintf("%s 超支%d%%(预估%sH/投入%sH)·续做%d次",
				firstNonEmpty(names[normalizeUsername(u.Username)], "@"+u.Username), int(u.OverrunRatio*100), trimNum(u.EstTotal), trimNum(u.ActualTotal), u.Rollovers))
			if len(lines) >= 5 {
				break
			}
		}
		if len(lines) == 0 {
			continue
		}
		s.recordFeed(ctx, FeedNotification{
			Recipients: []string{manager},
			Kind:       feedPlanOverrunReport,
			Title:      feedTitleKey(feedPlanOverrunReport),
			RefType:    "digest",
			RefID:      "plan_overrun:" + manager + ":" + lastWeek,
			Payload:    map[string]any{"week_of": lastWeek, "lines": lines, "count": len(lines), "url": "/workbench-next/?tab=tasks"},
			DedupeKey:  "plan_overrun:" + manager + ":" + lastWeek,
			Push: &PushPayload{
				Title: "上周工时超支榜(" + lastWeek + ")",
				Body:  strings.Join(lines, "\n"),
				Kind:  "plan-overrun-report",
				Tag:   "plan-overrun-" + lastWeek,
				Sound: "default",
				Data:  map[string]any{"kind": "plan_overrun_report", "week_of": lastWeek},
			},
		})
	}
	log.Printf("worker weekly overrun report dispatched week=%s", lastWeek)
}
