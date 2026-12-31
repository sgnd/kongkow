package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

// stateWithItems is a state with the file channels m, t and unused, and
// items.
func stateWithItems(items ...*store.Item) *store.State {
	st := &store.State{Posts: map[string]*store.Post{}, Channels: map[string]*store.Channel{}, Items: map[string]*store.Item{}}
	for _, n := range []string{"m", "t", "unused"} {
		st.Channels[n] = &store.Channel{Name: n, Provider: store.File, Dir: "/tmp"}
	}
	for _, it := range items {
		st.Items[it.ID] = it
	}
	return st
}

// stubTest replaces the test of a channel for the length of t.
func stubTest(t *testing.T, test func(context.Context, *store.Channel) (*dest.Result, error)) {
	t.Helper()
	old := testChannel
	testChannel = test
	t.Cleanup(func() { testChannel = old })
}

func TestCredentialChecksCoverEveryChannelWithAPendingItem(t *testing.T) {
	st := stateWithItems(
		&store.Item{ID: "1", Channel: "m", Status: store.Pending},
		&store.Item{ID: "2", Channel: "m", Status: store.Pending}, // same channel: one test
		&store.Item{ID: "3", Channel: "t", Status: store.Pending},
		&store.Item{ID: "4", Channel: "unused", Status: store.Done}, // done: not tested
	)
	var asked []string
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		asked = append(asked, c.Name)
		if c.Name == "t" {
			return nil, errors.New("telegram: Unauthorized")
		}
		return &dest.Result{Detail: "account @me"}, nil
	})
	checks := credentialChecks(context.Background(), st)
	if strings.Join(asked, ",") != "m,t" {
		t.Fatalf("tested %v, want m then t once each", asked)
	}
	if len(checks) != 2 {
		t.Fatalf("checks %+v", checks)
	}
	if checks[0].Name != "channel m" || !checks[0].OK {
		t.Errorf("m: %+v", checks[0])
	}
	if checks[1].Name != "channel t" || checks[1].OK || !strings.Contains(string(checks[1].Detail), "Unauthorized") {
		t.Errorf("t: %+v", checks[1])
	}
}

func TestCredentialChecksSkipWhenNothingIsScheduled(t *testing.T) {
	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) {
		t.Fatal("no item is pending, so nothing should be tested")
		return nil, nil
	})
	checks := credentialChecks(context.Background(), stateWithItems())
	if len(checks) != 1 || checks[0].Name != "credentials of scheduled channels" || !checks[0].OK {
		t.Errorf("checks %+v", checks)
	}
}

func TestCredentialCheckForAMissingChannel(t *testing.T) {
	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) {
		t.Fatal("a missing channel cannot be tested")
		return nil, nil
	})
	st := stateWithItems(&store.Item{ID: "1", Channel: "gone", Status: store.Pending})
	checks := credentialChecks(context.Background(), st)
	if len(checks) != 1 || checks[0].OK || !strings.Contains(string(checks[0].Detail), "gone") {
		t.Errorf("checks %+v", checks)
	}
}

func TestFailedItemsCheckListsRecentFailures(t *testing.T) {
	now := time.Now()
	st := stateWithItems(
		&store.Item{ID: "new", Channel: "m", Status: store.Failed, Result: "401", UpdatedAt: now.Add(-time.Hour)},
		&store.Item{ID: "old", Channel: "m", Status: store.Failed, Result: "401", UpdatedAt: now.Add(-8 * 24 * time.Hour)},
		&store.Item{ID: "ok", Channel: "m", Status: store.Done, UpdatedAt: now},
	)
	c := failedItemsCheck(st, now)
	if c.OK || !strings.Contains(string(c.Detail), "new") || strings.Contains(string(c.Detail), "old") {
		t.Errorf("check %+v", c)
	}
	if c := failedItemsCheck(stateWithItems(), now); !c.OK {
		t.Errorf("no failures should be ok: %+v", c)
	}
}

func TestDoctorFailsWhenAScheduledCredentialIsRejected(t *testing.T) {
	setupJobs(t)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))

	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) { return &dest.Result{Detail: "ok"}, nil })
	run(t, 0, "doctor")

	testChannel = func(context.Context, *store.Channel) (*dest.Result, error) { return nil, errors.New("rejected") }
	run(t, 1, "doctor")
	run(t, 0, "doctor", "--offline") // no network, no credential test
}

func TestDoctorDoesNotBlameTheCredentialWhenTheServiceGaveNoAnswer(t *testing.T) {
	st := stateWithItems(&store.Item{ID: "j", Channel: "t", Status: store.Pending})
	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) {
		return nil, fmt.Errorf("telegram: %w", dest.ErrUnreachable)
	})
	c := credentialChecks(context.Background(), st)
	if len(c) != 1 || c[0].OK || strings.Contains(string(c[0].Detail), "credential KIND edit") || !strings.Contains(string(c[0].Detail), "--offline") {
		t.Errorf("no answer: %+v", c)
	}
	testChannel = func(context.Context, *store.Channel) (*dest.Result, error) {
		return nil, errors.New("telegram: Unauthorized")
	}
	c = credentialChecks(context.Background(), st)
	if len(c) != 1 || c[0].OK || !strings.Contains(string(c[0].Detail), "credential KIND edit") {
		t.Errorf("refused: %+v", c)
	}
}

func TestNoticeForAFailedScheduledItem(t *testing.T) {
	got := stderrOf(t, func() {
		printNotices([]*store.Item{
			{ID: "j1", Post: "launch", Channel: "m", Status: store.Done},
			{ID: "j2", Post: "launch", Channel: "t", Status: store.Failed, Result: "telegram: chat not found\x1b[2J"},
		})
	})
	for _, want := range []string{"NOTICE", "j2", "launch", "t", "chat not found", "kongkow schedule show ID"} {
		if !strings.Contains(got, want) {
			t.Errorf("notice lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "j1") || strings.Contains(got, "\x1b") {
		t.Errorf("a done item or a control character is in the notice: %q", got)
	}
	if stderrOf(t, func() { printNotices(nil) }) != "" {
		t.Error("nothing failed, so nothing is written")
	}
}

// Issue #70: doctor names the missing folder of a file channel with a
// scheduled item, as a warning (a publish makes it), and does not make it.
func TestDoctorNamesAMissingFolder(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	if err := os.Remove(outDir); err != nil {
		t.Fatal(err)
	}
	got := dataOf(t, 0, "doctor")
	if !strings.Contains(got, `"name":"channel f1","ok":false`) || !strings.Contains(got, "does not exist") {
		t.Errorf("doctor does not name the folder:\n%s", got)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("doctor made %s: %v", outDir, err)
	}
}

// A file channel has no credential: when its folder cannot be made,
// doctor names the folder and how to give another.
func TestDoctorPointsAtTheFolderOfAFileChannel(t *testing.T) {
	st := stateWithItems(&store.Item{ID: "1", Channel: "m", Status: store.Pending})
	st.Channels["m"].Dir = unwritableDir(t)
	c := credentialChecks(context.Background(), st)
	if len(c) != 1 || c[0].OK {
		t.Fatalf("checks %+v", c)
	}
	d := string(c[0].Detail)
	if strings.Contains(d, "credential KIND") || !strings.Contains(d, "cannot be made") || !strings.Contains(d, "kongkow-test") ||
		!strings.Contains(d, "kongkow channel file edit NAME --dir DIR") {
		t.Errorf("detail %s", d)
	}
}

// A notice keeps a reason up to the limit of an error, and says how much of
// a longer one it left out; a token is hidden before the cut.
func TestANoticeLimitsAHugeReason(t *testing.T) {
	edge := strings.Repeat("a", maxErrText)
	huge := leaky + " " + strings.Repeat("b", 1<<20)
	for _, status := range []string{store.Failed, store.Waiting} {
		notice := func(result string) string {
			return stderrOf(t, func() {
				printNotices([]*store.Item{{ID: "j", Post: "p", Channel: "t", Status: status, Result: result}})
			})
		}
		if got := notice(edge); !strings.Contains(got, edge) || strings.Contains(got, "[cut: ") {
			t.Errorf("%s: a reason of %d bytes is not whole", status, len(edge))
		}
		got := notice(huge)
		if len(got) > maxErrText+500 || !strings.Contains(got, " more bytes]") {
			t.Errorf("%s: the notice has %d bytes, cut note %v", status, len(got), strings.Contains(got, " more bytes]"))
		}
		if !strings.Contains(got, "sendMessage") || !strings.Contains(got, "kongkow schedule ") {
			t.Errorf("%s: the start of the reason or the next step is gone", status)
		}
		noToken(t, "NOTICE", got)
	}
	if got := noticeText(huge); len(got) > maxErrText+50 {
		t.Errorf("noticeText has %d bytes", len(got))
	}
}
