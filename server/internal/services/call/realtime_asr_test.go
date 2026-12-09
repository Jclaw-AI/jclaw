package call

import (
	"regexp"
	"testing"
)

func TestRandomRealtimeTaskIDIsUUIDV4(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := make(map[string]struct{}, 100)
	for range 100 {
		id := randomRealtimeTaskID()
		if !pattern.MatchString(id) {
			t.Fatalf("randomRealtimeTaskID() = %q, want RFC 4122 UUID v4", id)
		}
		if _, exists := seen[id]; exists {
			t.Fatalf("randomRealtimeTaskID() generated duplicate %q", id)
		}
		seen[id] = struct{}{}
	}
}
