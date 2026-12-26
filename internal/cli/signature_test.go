package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// onlyFile is the text of the one file in dir.
func onlyFile(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) != 1 {
		t.Fatalf("%s: want one file, got %d (%v)", dir, len(ents), err)
	}
	b, err := os.ReadFile(filepath.Join(dir, ents[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func signatureOf(t *testing.T, channel string) string {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Channels[channel].Signature
}

// add stores the signature as typed, edit changes it, an empty value
// clears it; a value a post body would refuse is refused.
func TestChannelSignatureAddEditClear(t *testing.T) {
	setupJobs(t)
	dir := t.TempDir()
	run(t, 0, "channel", "file", "add", "s1", "--dir", dir, "--signature", "  sent with Kongkow\n#kk ")
	if got := signatureOf(t, "s1"); got != "  sent with Kongkow\n#kk " {
		t.Fatalf("add: %q", got)
	}
	run(t, 0, "channel", "file", "edit", "s1", "--signature", "-- me")
	if got := signatureOf(t, "s1"); got != "-- me" {
		t.Fatalf("edit: %q", got)
	}
	run(t, 0, "channel", "file", "edit", "s1", "--notes", "x") // other fields leave it
	if got := signatureOf(t, "s1"); got != "-- me" {
		t.Fatalf("edit --notes: %q", got)
	}
	run(t, 0, "channel", "file", "edit", "s1", "--signature", "")
	if got := signatureOf(t, "s1"); got != "" {
		t.Fatalf("clear: %q", got)
	}
	for _, bad := range []string{"a\x1bb", "a\u202eb", "   ", strings.Repeat("a", maxSignature+1)} {
		run(t, out.ExitUsage, "channel", "file", "edit", "s1", "--signature", bad)
		run(t, out.ExitUsage, "channel", "file", "add", "s2", "--dir", dir, "--signature", bad)
	}
	if got := signatureOf(t, "s1"); got != "" {
		t.Fatalf("a refused edit changed it: %q", got)
	}
	run(t, 0, "channel", "file", "edit", "s1", "--signature", strings.Repeat("a", maxSignature))
}

// publish adds the signature after an empty line; --no-signature leaves it
// out.
func TestPublishAddsSignature(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- sent with Kongkow")
	run(t, 0, "post", "publish", "n1", "--to", "f1")
	if got := onlyFile(t, outDir); got != "hi\n\n-- sent with Kongkow\n" {
		t.Fatalf("with signature: %q", got)
	}
	bare := t.TempDir()
	run(t, 0, "channel", "file", "edit", "f1", "--dir", bare, "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--no-signature")
	if got := onlyFile(t, bare); got != "hi\n" {
		t.Fatalf("--no-signature: %q", got)
	}
	if st, _ := store.Load(); len(st.Items) != 2 {
		t.Fatalf("items %d", len(st.Items))
	}
}

// A channel without a signature sends the post as it is.
func TestPublishWithoutSignature(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "post", "publish", "n1", "--to", "f1")
	if got := onlyFile(t, outDir); got != "hi\n" {
		t.Fatalf("%q", got)
	}
}

// The length check counts the signature, and its error names it when the
// post fits without it; --no-signature then passes.
func TestSignaturePushesPostOverLimit(t *testing.T) {
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs", "--signature", "-- sent with Kongkow")
	run(t, 0, "post", "create", "fits", "--body", strings.Repeat("a", 290))
	env := runJSON(t, out.ExitUsage, "post", "publish", "fits", "--to", "bs", "--dry-run")
	e, _ := env["error"].(map[string]any)
	if e["code"] != "POST_TOO_LONG" || !strings.Contains(e["message"].(string), "signature of channel bs") ||
		!strings.Contains(e["hint"].(string), "--no-signature") {
		t.Fatalf("error %v", e)
	}
	run(t, out.ExitUsage, "post", "publish", "fits", "--to", "bs", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	if st, _ := store.Load(); len(st.Items) != 0 {
		t.Fatalf("scheduled past the check: %v", st.Items)
	}
	run(t, 0, "post", "publish", "fits", "--to", "bs", "--dry-run", "--no-signature")

	// a post too long on its own does not blame the signature
	run(t, 0, "post", "create", "long", "--body", strings.Repeat("a", 301))
	env = runJSON(t, out.ExitUsage, "post", "publish", "long", "--to", "bs", "--dry-run")
	if e, _ := env["error"].(map[string]any); e["code"] != "POST_TOO_LONG" || strings.Contains(e["message"].(string), "signature") {
		t.Fatalf("error %v", e)
	}
}

// A dry run prints the text each channel would get, signature included.
func TestDryRunShowsSignature(t *testing.T) {
	setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- sig")
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1", "--dry-run"); !strings.Contains(got, `"text":"hi\n\n-- sig"`) {
		t.Fatalf("now: %s", got)
	}
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--dry-run"); !strings.Contains(got, `"text":"hi\n\n-- sig"`) {
		t.Fatalf("--at: %s", got)
	}
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1", "--dry-run", "--no-signature"); !strings.Contains(got, `"text":"hi"`) {
		t.Fatalf("--no-signature: %s", got)
	}
}

// The scheduler adds the channel's signature, and keeps --no-signature of
// the publish that scheduled the item.
func TestSchedulerSignature(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag []string
		want string
	}{
		{"with", nil, "hi\n\n-- sig\n"},
		{"without", []string{"--no-signature"}, "hi\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := setupJobs(t)
			run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- sig")
			at := time.Now().Add(time.Hour).Format(time.RFC3339)
			run(t, 0, append([]string{"post", "publish", "n1", "--to", "f1", "--at", at}, tc.flag...)...)
			id := onlyItem(t).ID
			if err := store.Update(func(s *store.State) error {
				s.Items[id].At = time.Now().Add(-time.Minute).UTC()
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			run(t, 0, "schedule", "start", "--once")
			if got := onlyFile(t, outDir); got != tc.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

// A direct message reply never gets the signature.
func TestReplyHasNoSignature(t *testing.T) {
	dmChannels(t)
	fakeMessages(t)
	run(t, 0, "channel", "mastodon", "edit", "m", "--signature", "-- sig")
	var sent string
	old := sendReply
	sendReply = func(_ context.Context, _ *store.Channel, conv, text string) (*dest.Reply, error) {
		sent = text
		return &dest.Reply{Conversation: conv, ID: "105", To: []string{"@a"}}, nil
	}
	t.Cleanup(func() { sendReply = old })
	run(t, 0, "channel", "mastodon", "reply", "m", "--conversation", "103", "--text", "thanks")
	if sent != "thanks" {
		t.Fatalf("sent %q", sent)
	}
}

// On a protected channel the signature is an edit that needs a person: an
// agent is refused, a person without --yes gets PROTECTED_CHANNEL, a person
// with --yes changes it.
func TestProtectedChannelSignatureNeedsPerson(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	env := runJSON(t, out.ExitPolicy, "channel", "file", "edit", "f1", "--signature", "-- sig")
	if e, _ := env["error"].(map[string]any); e["code"] != "PROTECTED_CHANNEL" {
		t.Fatalf("error %v", e)
	}
	run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- sig", "--yes")
	if got := signatureOf(t, "f1"); got != "-- sig" {
		t.Fatalf("with --yes: %q", got)
	}
	asAgent(t, filepath.Dir(outDir))
	needsPersonRun(t, "channel", "file", "edit", "f1", "--signature", "-- other", "--yes")
	if got := signatureOf(t, "f1"); got != "-- sig" {
		t.Fatalf("an agent changed it: %q", got)
	}
}

// A person's yes covers the text sent, signature included: a signature
// changed after the yes holds the item and nothing is written; a new yes
// sends the new text.
func TestSignatureChangedAfterTheYesIsHeld(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--signature", "-- one", "--yes")
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	makeDue(t)
	run(t, 0, "channel", "file", "edit", "f1", "--signature", "-- two", "--yes")
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "signature of channel f1") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if got := onlyFile(t, outDir); got != "hi\n\n-- two\n" {
		t.Fatalf("after the new yes: %q", got)
	}
}

// A signature made longer after scheduling fails the item with
// POST_TOO_LONG's text before anything reaches the network.
func TestSchedulerChecksLengthWithSignature(t *testing.T) {
	setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, 0, "post", "create", "fits", "--body", strings.Repeat("a", 290))
	run(t, 0, "post", "publish", "fits", "--to", "bs", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	makeDue(t)
	run(t, 0, "channel", "bluesky", "edit", "bs", "--signature", "-- sent with Kongkow")
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	sent := 0
	old := publish
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		sent++
		return &dest.Result{}, nil
	}
	t.Cleanup(func() { publish = old })
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "signature of channel bs") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if sent != 0 {
		t.Fatalf("sent %d times", sent)
	}
}
