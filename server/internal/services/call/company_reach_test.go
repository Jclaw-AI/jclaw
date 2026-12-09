package call

import (
	"context"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var callReachViewAllHolder = "boss"

func TestCallCompanyBoundaryViewAllHolderReachable(t *testing.T) {
	const subX = "11111111-1111-4111-8111-111111111111"
	svc := &Service{boundary: orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": subX},
		[]orgboundary.Company{{ID: subX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == callReachViewAllHolder })}
	ctx := context.Background()
	for _, c := range []struct {
		caller, target string
		want           bool
	}{
		{"sam", "boss", true},
		{"boss", "sam", true},
		{"sam", "alice", false},
		{"alice", "sam", false},
	} {
		got, err := svc.callCompanyAllows(ctx, c.caller, c.target)
		if err != nil || got != c.want {
			t.Errorf("%s → %s 可呼 = %v (err=%v),应为 %v", c.caller, c.target, got, err, c.want)
		}
	}
}
