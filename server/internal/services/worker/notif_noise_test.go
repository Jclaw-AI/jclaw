package worker

import (
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func TestDigestPayloadEmptyForManagerAndBoss(t *testing.T) {
	all := map[string]orgscope.Employee{
		"aki":    {Username: "aki", Department: "本部", Active: true},
		"tanaka": {Username: "tanaka", Department: "AI部", Active: true, ReportsTo: "aki"},
	}
	svc := &Service{}
	for _, role := range []string{"manager", "boss"} {
		for _, phase := range []string{"plan", "summary"} {
			emp := all["tanaka"]
			if role == "boss" {
				emp = all["aki"]
			}
			_, _, has := svc.buildDigestPayload(phase, role, emp, digestScope(emp, all, role), map[string]*digestBucket{}, all, "2026-11-09")
			if has {
				t.Fatalf("%s %s with nothing in scope must have no content", role, phase)
			}
		}
	}
}
