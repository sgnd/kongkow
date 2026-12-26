package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func variantsOf(t *testing.T, post string) map[string]string {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Posts[post].Variants
}

// --for stores the text as typed, a second --for replaces it, an empty
// --body clears it; the body and other channels are left alone.
func TestVariantSetReplaceClear(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", outDir)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", " one\nline two ")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--body", "other")
	if v := variantsOf(t, "n1"); v["f1"] != " one\nline two " || v["f2"] != "other" {
		t.Fatalf("set: %q", v)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "two")
	if v := variantsOf(t, "n1"); v["f1"] != "two" {
		t.Fatalf("replace: %q", v)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "")
	v := variantsOf(t, "n1")
	if _, ok := v["f1"]; ok || v["f2"] != "other" {
		t.Fatalf("clear: %q", v)
	}
	st, _ := store.Load()
	if st.Posts["n1"].Body != "hi" {
		t.Fatalf("body changed: %q", st.Posts["n1"].Body)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--body", "")
	if v := variantsOf(t, "n1"); v != nil {
		t.Fatalf("last clear left %q", v)
	}
}

// A variant gets the checks of a body, refuses only spaces, needs a text
// flag and stands alone.
func TestVariantRefused(t *testing.T) {
	setupJobs(t)
	for _, args := range [][]string{
		{"--for", "f1", "--body", "a\x1bb"},
		{"--for", "f1", "--body", "a\u202eb"},
		{"--for", "f1", "--body", "   "},
		{"--for", "f1"},
		{"--for", "f1", "--body", "x", "--title", "t"},
		{"--for", "f1", "--body", "x", "--tags", "a"},
	} {
		run(t, out.ExitUsage, append([]string{"post", "edit", "n1"}, args...)...)
	}
	if v := variantsOf(t, "n1"); v != nil {
		t.Fatalf("a refused edit stored %q", v)
	}
	env := runJSON(t, out.ExitUsage, "post", "edit", "n1", "--for", "f1", "--body", "a\x1bb")
	if e, _ := env["error"].(map[string]any); !strings.Contains(e["message"].(string), "text for channel f1") {
		t.Fatalf("error %v", e)
	}
}

// A protected channel with its own text, scheduled with a person's yes and
// then renamed, still gets that text from the scheduler: the rename moves
// the text and keeps the yes.
func TestRenamedProtectedChannelSendsItsText(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "own text")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	run(t, 0, "channel", "file", "rename", "f1", "g1", "--yes")
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if got := onlyFile(t, outDir); got != "own text\n" {
		t.Fatalf("%q", got)
	}
}

// --for a channel that is not there is refused; removing a channel drops
// its variants, renaming one moves them.
func TestVariantUnknownChannel(t *testing.T) {
	outDir := setupJobs(t)
	env := runJSON(t, out.ExitNotFound, "post", "edit", "n1", "--for", "nope", "--body", "x")
	if e, _ := env["error"].(map[string]any); e["code"] != "CHANNEL_NOT_FOUND" {
		t.Fatalf("error %v", e)
	}
	run(t, 0, "channel", "file", "add", "f2", "--dir", outDir)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "for f1")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--body", "for f2")
	run(t, 0, "channel", "file", "rename", "f1", "g1")
	run(t, 0, "channel", "file", "remove", "f2")
	if v := variantsOf(t, "n1"); len(v) != 1 || v["g1"] != "for f1" {
		t.Fatalf("after rename and remove: %q", v)
	}
}

// Publish sends the variant where one exists, the body elsewhere, and the
// signature after either.
func TestPublishSendsVariant(t *testing.T) {
	outDir := setupJobs(t)
	other := t.TempDir()
	run(t, 0, "channel", "file", "add", "f2", "--dir", other)
	run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- sig")
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "only f1")
	run(t, 0, "post", "publish", "n1", "--to", "f1,f2")
	if got := onlyFile(t, outDir); got != "only f1\n\n-- sig\n" {
		t.Fatalf("f1: %q", got)
	}
	if got := onlyFile(t, other); got != "hi\n" {
		t.Fatalf("f2: %q", got)
	}
}

// A dry run shows the text per channel.
func TestDryRunShowsVariant(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", outDir)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "only f1")
	got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1,f2", "--dry-run")
	if !strings.Contains(got, `"channel":"f1"`) || !strings.Contains(got, `"text":"only f1"`) || !strings.Contains(got, `"text":"hi"`) {
		t.Fatalf("now: %s", got)
	}
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--dry-run"); !strings.Contains(got, `"text":"only f1"`) {
		t.Fatalf("--at: %s", got)
	}
}

// The length check runs on each channel's own text and names the channel.
func TestVariantLengthPerChannel(t *testing.T) {
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, 0, "post", "create", "long", "--body", strings.Repeat("a", 400))
	run(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--dry-run")
	run(t, 0, "post", "edit", "long", "--for", "bs", "--body", "short")
	run(t, 0, "post", "publish", "long", "--to", "bs", "--dry-run")
	run(t, 0, "post", "edit", "long", "--for", "bs", "--body", strings.Repeat("b", 301))
	env := runJSON(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--dry-run")
	if e, _ := env["error"].(map[string]any); e["code"] != "POST_TOO_LONG" || !strings.Contains(e["message"].(string), "channel bs") {
		t.Fatalf("error %v", e)
	}
	run(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--next-slot")
	if st, _ := store.Load(); len(st.Items) != 0 {
		t.Fatalf("scheduled past the check: %v", st.Items)
	}
}

// The scheduler sends the variant as it is when the item runs.
func TestSchedulerSendsVariant(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "first")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "later")
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if got := onlyFile(t, outDir); got != "later\n" {
		t.Fatalf("%q", got)
	}
}

// A person's yes covers the text sent to the protected channel: a variant
// changed after the yes holds the item and nothing is written; a variant
// for another channel does not; a new yes sends the new text.
func TestVariantChangedAfterTheYesIsHeld(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", t.TempDir())
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "approved")
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--body", "not for f1")
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "changed")
	makeDue(t)
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "text for channel f1") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if got := onlyFile(t, outDir); got != "changed\n" {
		t.Fatalf("after the new yes: %q", got)
	}
}

// The digest changes with the variant of its own channel only; without a
// variant it is the digest of the body.
func TestApprovalCoversVariant(t *testing.T) {
	c := &store.Channel{Name: "f1"}
	p := &store.Post{Name: "n1", Body: "b"}
	bare := approval(p, nil, false, false)
	if approval(p, c, false, false) != bare {
		t.Fatal("no variant: digest differs from the body's")
	}
	p.Variants = map[string]string{"f2": "x"}
	if approval(p, c, false, false) != bare {
		t.Fatal("another channel's variant changed the digest")
	}
	p.Variants["f1"] = "y"
	if approval(p, c, false, false) == bare {
		t.Fatal("the channel's variant left the digest")
	}
}

// post show lists the variants: in JSON as the field variants, in text
// each under its channel.
func TestPostShowListsVariants(t *testing.T) {
	setupJobs(t)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "for f1")
	if got := dataOf(t, 0, "post", "show", "n1"); !strings.Contains(got, `"variants":{"f1":"for f1"}`) {
		t.Fatalf("json: %s", got)
	}
	st, _ := store.Load()
	text := textOf(postView{Post: st.Posts["n1"]})
	if !strings.Contains(text, "text for f1:") || !strings.Contains(text, "for f1") {
		t.Fatalf("text: %s", text)
	}
}
