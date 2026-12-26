package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

func cardSetup(t *testing.T) {
	t.Helper()
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, 0, "post", "create", "lk", "--body", "read https://example.com/a")
}

// A dry run names the link a card would be fetched for, and fetches
// nothing; --no-card says nothing about a card.
func TestDryRunNamesLinkCard(t *testing.T) {
	cardSetup(t)
	want := `"detail":"a link card would be attached for https://example.com/a"`
	if got := dataOf(t, 0, "post", "publish", "lk", "--to", "bs", "--dry-run"); !strings.Contains(got, want) {
		t.Fatalf("now: %s", got)
	}
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	if got := dataOf(t, 0, "post", "publish", "lk", "--to", "bs", "--at", at, "--dry-run"); !strings.Contains(got, want) {
		t.Fatalf("--at: %s", got)
	}
	if got := dataOf(t, 0, "post", "publish", "lk", "--to", "bs", "--dry-run", "--no-card"); strings.Contains(got, "card") {
		t.Fatalf("--no-card: %s", got)
	}
}

// publish now passes --no-card on, keeps it on the item, and shows the
// warning of a post sent without its card.
func TestPublishNoCardAndWarning(t *testing.T) {
	cardSetup(t)
	var got []bool
	old := publish
	publish = func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		got = append(got, content.NoCard)
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "posted", Warning: "posted without a link card: the page answered 500"}, nil
	}
	t.Cleanup(func() { publish = old })
	if out := dataOf(t, 0, "post", "publish", "lk", "--to", "bs", "--no-card"); !strings.Contains(out, `"warning":"posted without a link card: the page answered 500"`) {
		t.Fatalf("result %s", out)
	}
	if it := onlyItem(t); !it.NoCard || !strings.Contains(it.Result, "without a link card") {
		t.Fatalf("item %+v", it)
	}
	if len(got) != 1 || !got[0] {
		t.Fatalf("no_card sent %v", got)
	}
}

// A scheduled item keeps --no-card, and the scheduler sends it so.
func TestSchedulerKeepsNoCard(t *testing.T) {
	cardSetup(t)
	run(t, 0, "post", "publish", "lk", "--to", "bs", "--no-card", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	if it := onlyItem(t); !it.NoCard {
		t.Fatalf("item %+v", it)
	}
	makeDue(t)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	var got []bool
	old := publish
	publish = func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		got = append(got, content.NoCard)
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "posted"}, nil
	}
	t.Cleanup(func() { publish = old })
	run(t, 0, "schedule", "start", "--once")
	if len(got) != 1 || !got[0] {
		t.Fatalf("no_card sent %v", got)
	}
}

// The approval of a protected channel covers --no-card, and leaves the
// digest of items without it as it was.
func TestApprovalCoversNoCard(t *testing.T) {
	p := &store.Post{Name: "lk", Body: "read https://example.com/a"}
	if approval(p, nil, false, true) == approval(p, nil, false, false) {
		t.Fatal("no_card is not in the digest")
	}
}
