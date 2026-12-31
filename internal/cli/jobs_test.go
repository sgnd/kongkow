package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// setupJobs makes a post "n1" and a file channel "f1" in a fresh home.
func setupJobs(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("KONGKOW_HOME", home)
	store.Close()
	t.Cleanup(store.Close)
	// no test reads a network: a check of a lost answer cannot tell,
	// unless a test says otherwise
	stubCheck(t, &dest.Checked{Outcome: dest.Unclear, Why: "the test stand-in reads nothing"})
	outDir := filepath.Join(home, "out")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "create", "n1", "--body", "hi")
	run(t, 0, "channel", "file", "add", "f1", "--dir", outDir)
	return outDir
}

// unwritableDir is a folder that cannot be made on any system: its
// parent is a regular file.
func unwritableDir(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(f, "kongkow-test")
}

// plantFileChannel stores a file channel whose folder add would refuse,
// as an older kongkow could leave it, or as a folder that went away after
// add.
func plantFileChannel(t *testing.T, name, dir string) {
	t.Helper()
	now := time.Now().UTC()
	err := store.Update(func(s *store.State) error {
		s.Channels[name] = &store.Channel{Name: name, Provider: store.File, Dir: dir, CreatedAt: now, UpdatedAt: now}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, want int, args ...string) {
	t.Helper()
	resetOut()
	if code := executeArgs(append(args, "-o", "json")); code != want {
		t.Fatalf("%v: want exit %d, got %d", args, want, code)
	}
}

func onlyItem(t *testing.T) *store.Item {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Items) != 1 {
		t.Fatalf("want 1 scheduled item, got %d", len(st.Items))
	}
	for _, it := range st.Items {
		return it
	}
	return nil
}

func TestScheduleRunsADueItem(t *testing.T) {
	outDir := setupJobs(t)
	addDue(t, "n1", "f1")
	run(t, 0, "schedule", "start", "--once")
	if j := onlyItem(t); j.Status != store.Done {
		t.Fatalf("status %q, result %q", j.Status, j.Result)
	}
	// A second run must not publish the done item again.
	run(t, 0, "schedule", "start", "--once")
	ents, _ := os.ReadDir(outDir)
	if len(ents) != 1 {
		t.Fatalf("want 1 published file, got %d", len(ents))
	}
}

func TestAFutureItemDoesNotRun(t *testing.T) {
	outDir := setupJobs(t)
	future := time.Now().Add(time.Hour).Format(time.RFC3339)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", future)
	run(t, 0, "schedule", "start", "--once")
	if j := onlyItem(t); j.Status != store.Pending {
		t.Fatalf("status %q", j.Status)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("published early: %d files", len(ents))
	}
}

func TestARunningItemIsNotClaimedTwice(t *testing.T) {
	outDir := setupJobs(t)
	addDue(t, "n1", "f1")
	id := onlyItem(t).ID
	// Another run has claimed it.
	if err := store.Update(func(s *store.State) error {
		s.Items[id].Status = store.Running
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "schedule", "start", "--once")
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("a running item was published again: %d files", len(ents))
	}
}

func TestRemoveCancelsAnItem(t *testing.T) {
	outDir := setupJobs(t)
	addDue(t, "n1", "f1")
	id := onlyItem(t).ID
	run(t, 0, "schedule", "remove", id)
	run(t, out.ExitConflict, "schedule", "remove", id)
	run(t, out.ExitNotFound, "schedule", "remove", "sch_missing")
	run(t, 0, "schedule", "start", "--once")
	if j := onlyItem(t); j.Status != store.Cancelled {
		t.Fatalf("status %q", j.Status)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("a cancelled item was published: %d files", len(ents))
	}
}

// Removing a channel cancels its pending items, and names them.
func TestRemovingAChannelCancelsItsItems(t *testing.T) {
	setupJobs(t)
	id := addDue(t, "n1", "f1")
	env := runJSON(t, 0, "channel", "file", "remove", "f1")
	if got, _ := json.Marshal(env["data"]); !strings.Contains(string(got), id) {
		t.Fatalf("the cancelled item is not named: %s", got)
	}
	run(t, 0, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Cancelled {
		t.Fatalf("status %q", it.Status)
	}
}

// An item whose channel is gone fails at its time; nothing is sent.
func TestAnItemFailsWhenItsChannelIsGone(t *testing.T) {
	setupJobs(t)
	addDue(t, "n1", "f1")
	if err := store.Update(func(s *store.State) error { delete(s.Channels, "f1"); return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed {
		t.Fatalf("status %q", it.Status)
	}
}

func TestAStuckItemInDoctorAndRemove(t *testing.T) {
	setupJobs(t)
	id := addDue(t, "n1", "f1")
	setJob := func(status string, age time.Duration) {
		if err := store.Update(func(s *store.State) error {
			s.Items[id].Status = status
			s.Items[id].UpdatedAt = time.Now().Add(-age).UTC()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// An item that just started running is not stuck and cannot be cancelled.
	setJob(store.Running, time.Minute)
	run(t, out.ExitConflict, "schedule", "remove", id)
	// Doctor warns about a stuck item but still exits 0.
	setJob(store.Running, time.Hour)
	env := runJSON(t, 0, "doctor")
	if !strings.Contains(fmt.Sprint(env["data"]), id) {
		t.Fatalf("doctor misses the stuck item: %v", env["data"])
	}
	run(t, 0, "schedule", "remove", id)
	if j := onlyItem(t); j.Status != store.Cancelled {
		t.Fatalf("status %q", j.Status)
	}
}

func TestTooLongForBluesky(t *testing.T) {
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	setCred(t, "m", "MADE-UP", "mastodon", "https://mastodon.social")
	run(t, 0, "post", "create", "long", "--body", strings.Repeat("a", 301))
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--dry-run")
	run(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--at", "2030-01-01 10:00")
	run(t, out.ExitUsage, "channel", "mastodon", "add", "m", "--server", "http://mastodon.social", "--credential", "m")
}

func TestPublishToMany(t *testing.T) {
	outDir := setupJobs(t)
	other := filepath.Join(t.TempDir(), "other")
	run(t, 0, "channel", "file", "add", "f2", "--dir", other)

	// An unknown name stops everything before anything is sent.
	run(t, out.ExitNotFound, "post", "publish", "n1", "--to", "f1,nope")
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("sent before checking all channels: %d files", len(ents))
	}

	env := runJSON(t, 0, "post", "publish", "n1", "--to", "f1, f2,f1")
	rows, _ := env["data"].(map[string]any)["results"].([]any)
	if len(rows) != 2 {
		t.Fatalf("want 2 results, got %v", env["data"])
	}
	for _, dir := range []string{outDir, other} {
		if ents, _ := os.ReadDir(dir); len(ents) != 1 {
			t.Fatalf("%s: want 1 file, got %d", dir, len(ents))
		}
	}

	// each publish is kept as a done item, so post show says where it went
	env = runJSON(t, 0, "post", "show", "n1")
	if pub, _ := env["data"].(map[string]any)["published"].([]any); len(pub) != 2 {
		t.Fatalf("post show: %v", env["data"])
	}

	run(t, 0, "post", "publish", "n1", "--to", "f1,f2", "--at", "2031-01-01 09:00")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	pending := 0
	for _, it := range st.Items {
		if it.Status == store.Pending {
			pending++
		}
	}
	if pending != 2 {
		t.Fatalf("want 2 pending items, got %d", pending)
	}
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", " , ")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "f1", "--at", "2001-01-01 09:00")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "f1", "--at", "2031-01-01 09:00", "--next-slot")
	// a post with a pending item is not removed
	run(t, out.ExitConflict, "post", "remove", "n1")
}

// One channel that fails while others succeed exits 5 and says which are
// done, so a retry can name only the rest.
func TestAPartialPublishExits5(t *testing.T) {
	setupJobs(t)
	plantFileChannel(t, "bad", unwritableDir(t))
	env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "f1,bad")
	rows, _ := env["data"].(map[string]any)["results"].([]any)
	status := map[string]any{}
	for _, r := range rows {
		status[r.(map[string]any)["channel"].(string)] = r.(map[string]any)["status"]
	}
	if len(rows) != 2 || status["f1"] != "done" || status["bad"] != "failed" {
		t.Fatalf("rows: %v", rows)
	}
}

func TestTheSchedulerRunsDueItems(t *testing.T) {
	outDir := setupJobs(t)
	soon := time.Now().Add(300 * time.Millisecond).Format(time.RFC3339Nano)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", soon)
	oldPoll := stopPoll
	stopPoll = 20 * time.Millisecond
	t.Cleanup(func() { stopPoll = oldPoll })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := runScheduler(ctx, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if j := onlyItem(t); j.Status != store.Done {
		t.Fatalf("status %q", j.Status)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 1 {
		t.Fatalf("want 1 file, got %d", len(ents))
	}
}

func TestSchedulerFlagRules(t *testing.T) {
	setupJobs(t)
	run(t, out.ExitUsage, "schedule", "start", "--every", "1s")
	run(t, out.ExitUsage, "schedule", "start", "--every", "1m", "--dry-run")
	run(t, out.ExitUsage, "schedule", "list", "--status", "lost")
}

// schedule stop asks the running scheduler to finish its round and exit; a
// second scheduler on the same data folder is refused.
func TestScheduleStopAndOneSchedulerPerFolder(t *testing.T) {
	setupJobs(t)
	env := runJSON(t, 0, "schedule", "stop")
	if env["data"].(map[string]any)["action"] != "none_running" {
		t.Fatalf("stop with none running: %v", env["data"])
	}
	unlock, ok, err := store.HoldScheduler()
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	run(t, out.ExitConflict, "schedule", "start", "--once")
	env = runJSON(t, 0, "status")
	if env["data"].(map[string]any)["scheduler"].(map[string]any)["running"] != true {
		t.Fatalf("status: %v", env["data"])
	}
	env = runJSON(t, 0, "schedule", "stop")
	if env["data"].(map[string]any)["action"] != "asked_to_stop" {
		t.Fatalf("stop: %v", env["data"])
	}
	unlock()
	oldPoll := stopPoll
	stopPoll = 10 * time.Millisecond
	t.Cleanup(func() { stopPoll = oldPoll })
	done := make(chan error, 1)
	go func() { done <- runScheduler(t.Context(), time.Hour) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduler did not stop when asked")
	}
}

// schedule edit moves a pending item; a done one is not moved.
func TestScheduleEditMovesAPendingItem(t *testing.T) {
	setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--slots", "09:00")
	env := runJSON(t, 0, "post", "publish", "n1", "--to", "f1", "--at", "2031-01-01 09:00")
	id := env["data"].(map[string]any)["results"].([]any)[0].(map[string]any)["id"].(string)
	run(t, 0, "schedule", "edit", id, "--at", "2031-02-01 10:00")
	if it := onlyItem(t); !it.At.Equal(time.Date(2031, 2, 1, 10, 0, 0, 0, time.Local)) {
		t.Fatalf("at %v", it.At)
	}
	run(t, 0, "schedule", "edit", id, "--next-slot")
	if it := onlyItem(t); it.At.Local().Format("15:04") != "09:00" || !it.At.After(time.Now()) {
		t.Fatalf("at %v", it.At)
	}
	run(t, out.ExitUsage, "schedule", "edit", id)
	run(t, out.ExitUsage, "schedule", "edit", id, "--at", "2001-01-01 10:00")
	if err := store.Update(func(s *store.State) error { s.Items[id].Status = store.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, out.ExitConflict, "schedule", "edit", id, "--at", "2031-03-01 10:00")
	run(t, 0, "schedule", "show", id)
	env = runJSON(t, 0, "schedule", "list", "--status", "done", "--channel", "f1", "--post", "n1")
	if items, _ := env["data"].(map[string]any)["items"].([]any); len(items) != 1 {
		t.Fatalf("list: %v", env["data"])
	}
}

// A post saved with a file that is no image, by a version that did not
// check it, is checked by each network before a send.
func TestMediaCheckedBeforeSend(t *testing.T) {
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	txt := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(txt, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	storeMedia(t, "n1", txt)
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "bs", "--dry-run")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "bs", "--at", "2030-01-01 10:00")
	run(t, 0, "post", "publish", "n1", "--to", "f1") // a file sink lists any path
}

func TestAltText(t *testing.T) {
	setupJobs(t)
	t.Chdir(t.TempDir())
	for _, f := range []string{"x.png", "y.png", "z.png"} {
		if err := os.WriteFile(f, pngFile(t), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, out.ExitUsage, "post", "create", "a", "--media", "x.png", "--alt", "one", "--alt", "two")
	run(t, 0, "post", "create", "a", "--media", "x.png,y.png", "--alt", "one, with a comma", "--alt", "two")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if alt := st.Posts["a"].Alt; len(alt) != 2 || alt[0] != "one, with a comma" {
		t.Fatalf("alt %q", alt)
	}
	// New images drop the old alt texts, so they never describe the wrong file.
	run(t, 0, "post", "edit", "a", "--media", "z.png")
	st, _ = store.Load()
	if len(st.Posts["a"].Alt) != 0 {
		t.Fatalf("alt kept after new media: %q", st.Posts["a"].Alt)
	}
}

// A person's --yes when scheduling to a protected channel is the yes for
// that item: the scheduler, started without --yes as docs/self-host.md
// shows, sends it, also when an AI agent runs the round.
func TestAPersonsItemForAProtectedChannelIsSent(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	asAgent(t, filepath.Dir(outDir))
	run(t, 0, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Done {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 1 {
		t.Fatalf("%d files written", len(ents))
	}
}

// A post changed after the person's yes is not what the person agreed to
// send: its item for a protected channel fails, and nothing is written.
func TestAPostChangedAfterTheYesIsNotSent(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	run(t, 0, "post", "edit", "n1", "--body", "changed later")
	// The post's clock says nothing: an edit stamped before the yes, as a
	// clock set back would stamp it, is still a change.
	if err := store.Update(func(s *store.State) error { s.Posts["n1"].UpdatedAt = time.Unix(0, 0).UTC(); return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "changed") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
}

// An item of a protected channel that no person said yes to (here: made
// before the channel was protected, as an AI agent may) is not sent. The
// scheduler's own --yes does not count, from an agent or from a person.
func TestAnItemWithoutAPersonsYesIsNotSent(t *testing.T) {
	outDir := setupJobs(t)
	id := addDue(t, "n1", "f1")
	if err := store.Update(func(s *store.State) error { s.Channels["f1"].Protected = true; return nil }); err != nil {
		t.Fatal(err)
	}
	asAgent(t, filepath.Dir(outDir))
	run(t, 1, "schedule", "start", "--once", "--yes")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "no person said yes") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}

	agentVars = []string{"KONGKOW_TEST_NO_AGENT"}
	if err := store.Update(func(s *store.State) error { s.Items[id].Status = store.Pending; return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "schedule", "start", "--once", "--yes")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "no person said yes") {
		t.Fatalf("a person's scheduler --yes: status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written to a protected channel", len(ents))
	}

	// A person's yes when moving the item is the yes for it.
	if err := store.Update(func(s *store.State) error { s.Items[id].Status = store.Pending; return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "schedule", "edit", id, "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	if err := store.Update(func(s *store.State) error { s.Items[id].At = time.Now().Add(-time.Minute).UTC(); return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Done {
		t.Fatalf("after the person's move: status %q, result %q", it.Status, it.Result)
	}
}

// makeDue moves every scheduled item to a minute ago.
func makeDue(t *testing.T) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			it.At = time.Now().Add(-time.Minute).UTC()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An image file changed on disk after the person's yes is not what the
// person agreed to send, though the post record is the same: the item
// fails, and nothing is written.
func TestAnImageChangedAfterTheYesIsNotSent(t *testing.T) {
	outDir := setupJobs(t)
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, append(pngFile(t), "the picture the person saw"...), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	if err := os.WriteFile(img, []byte("another picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "image files changed") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
}

// An item an AI agent schedules to a channel that is not protected carries
// no yes: when a person protects the channel later, the item is not sent.
func TestAnAgentsItemIsNotSentAfterTheChannelIsProtected(t *testing.T) {
	outDir := setupJobs(t)
	asAgent(t, filepath.Dir(outDir))
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	agentVars = []string{"KONGKOW_TEST_NO_AGENT"}
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	makeDue(t)
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "no person said yes") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written to a protected channel", len(ents))
	}
}

// The text of a refused item names a command that works on it: run as
// given, with the post, the channel and a time in place of NAME, CHANNEL
// and TIME, it schedules the post again, and the scheduler sends that.
func TestTheHintOfARefusedItemWorks(t *testing.T) {
	outDir := setupJobs(t)
	addDue(t, "n1", "f1")
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 1, "schedule", "start", "--once")
	it := onlyItem(t)
	_, rest, ok := strings.Cut(it.Result, "`kongkow ")
	cmd, _, ok2 := strings.Cut(rest, "`")
	if it.Status != store.Failed || !ok || !ok2 || !strings.Contains(cmd, "NAME") || !strings.Contains(cmd, "CHANNEL") {
		t.Fatalf("status %q, no command with NAME and CHANNEL in %q", it.Status, it.Result)
	}
	args := strings.Fields(strings.NewReplacer("NAME", "n1", "CHANNEL", "f1",
		"TIME", time.Now().Add(time.Hour).Format(time.RFC3339)).Replace(cmd))
	run(t, 0, args...)
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if ents, _ := os.ReadDir(outDir); len(ents) != 1 {
		t.Fatalf("%d files written after the hinted command", len(ents))
	}
}

// Every field a post sends is in the digest of a person's yes: a change to
// any one of them after the yes is a change, so the item is not sent.
func TestTheYesCoversEverySentField(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	img2 := filepath.Join(dir, "b.png")
	// The same bytes in both files: only the media list tells them apart.
	for _, f := range []string{img, img2} {
		if err := os.WriteFile(f, []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := func() *store.Post {
		return &store.Post{Name: "n1", Title: "t", Body: "b", Media: []string{img}, Alt: []string{"alt"}, Tags: []string{"x"}, Notes: "n"}
	}
	yes := approval(base(), nil, false, false)
	sent := map[string]func(p *store.Post){
		"name":  func(p *store.Post) { p.Name = "n2" },
		"title": func(p *store.Post) { p.Title = "t2" },
		"body":  func(p *store.Post) { p.Body = "b2" },
		"media": func(p *store.Post) { p.Media = []string{img2} },
		"alt":   func(p *store.Post) { p.Alt = []string{"alt2"} },
	}
	for field, change := range sent {
		p := base()
		change(p)
		if approval(p, nil, false, false) == yes {
			t.Errorf("a change of the %s keeps the yes", field)
		}
	}
	notSent := map[string]func(p *store.Post){
		"tags":  func(p *store.Post) { p.Tags = nil },
		"notes": func(p *store.Post) { p.Notes = "" },
	}
	for field, change := range notSent {
		p := base()
		change(p)
		if approval(p, nil, false, false) != yes {
			t.Errorf("a change of the %s, which is not sent, drops the yes", field)
		}
	}
}
