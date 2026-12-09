package worker

import (
	"context"
	"strings"
)

func planChainStats(blocks []TaskRecord, seriesID string) (original float64, spent float64, rollovers int) {
	for _, b := range blocks {
		m := b.Metadata
		if strings.TrimSpace(stringFromAny(m["continues_from"])) != "" {
			rollovers++
		}
		if strings.EqualFold(b.Status, "done") {
			consumed := numFromAny(m["actual_hours"])
			if consumed <= 0 {
				consumed = numFromAny(m["estimate_hours"])
			}
			spent += consumed
		}
	}
	for _, b := range blocks {
		if b.ID == seriesID {
			return numFromAny(b.Metadata["estimate_hours"]), spent, rollovers
		}
	}

	for _, b := range blocks {
		if strings.TrimSpace(stringFromAny(b.Metadata["continues_from"])) == "" {
			return numFromAny(b.Metadata["estimate_hours"]), spent, rollovers
		}
	}
	return 0, spent, rollovers
}

func (s *Service) planSeriesBlocks(ctx context.Context, owner, seriesID string) ([]TaskRecord, error) {
	items, err := s.planItemsForUserWeek(ctx, owner, "")
	if err != nil {
		return nil, err
	}
	out := []TaskRecord{}
	for _, it := range items {
		if planSeriesID(it) == seriesID {
			out = append(out, it)
		}
	}
	return out, nil
}

func settleContinueLimitError(blocks []TaskRecord, rec TaskRecord, seriesID string,
	thisActual, continueHours float64, maxRollovers int, capRatio float64) (string, float64) {
	original, spent, rollovers := planChainStats(blocks, seriesID)

	isContinuation := strings.TrimSpace(stringFromAny(rec.Metadata["continues_from"])) != ""
	if isContinuation || rollovers >= maxRollovers {
		return "该任务已续做过一次，不能再续：请选择「已全部完成」，或走改期申请（需主管审批）说明原因", 0
	}

	if original <= 0 {
		original = numFromAny(rec.Metadata["estimate_hours"])
	}
	if original <= 0 {
		return "", 0
	}
	thisConsumption := thisActual
	if thisConsumption <= 0 {
		thisConsumption = numFromAny(rec.Metadata["estimate_hours"])
	}
	const epsilon = 0.01
	remaining := original*capRatio - spent - thisConsumption
	if remaining <= epsilon {
		return "该任务原定 " + trimNum(original) + "H 已用完，不能续做：请选择「已全部完成」，或走改期申请（需主管审批）说明原因", 0
	}
	if continueHours > remaining+epsilon {
		return "续做工时超出上限：原定 " + trimNum(original) + "H，已投入 " + trimNum(spent+thisConsumption) +
			"H，最多可续 " + trimNum(remaining) + "H", remaining
	}
	return "", remaining
}
