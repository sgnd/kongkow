package cli

import (
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

// A reply whose answer was lost stays saved however old it is: a rerun
// days later must still check before it sends, not send blind.
func TestALostReplyAttemptIsKeptPastADay(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	old := store.ReplySend{Target: "111", Digest: "d1", Part: store.Part{N: 1, Status: store.PartUnknown, TriedAt: now.Add(-72 * time.Hour)}}
	got := keepAttempt([]store.ReplySend{old}, "222", "d2", store.Part{N: 1, Status: store.PartSent, TriedAt: now})
	if len(got) != 1 || got[0].Target != "111" {
		t.Fatalf("attempts %+v, want the lost reply to 111 kept", got)
	}
}
