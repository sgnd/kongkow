package cli

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

const liTestToken = "LINKEDIN-MEMBER-TOKEN-VALUE"

// linkedinHome makes the post n1, the file channel f1 and a LinkedIn
// channel li with a token, and stubs the userinfo call of `add`.
func linkedinHome(t *testing.T) string {
	t.Helper()
	outDir := setupJobs(t)
	stubMember(t, "AbC123xYz")
	setCred(t, "li", liTestToken, store.LinkedIn)
	run(t, 0, "channel", "linkedin", "add", "li", "--credential", "li")
	return outDir
}

func stubMember(t *testing.T, sub string) {
	t.Helper()
	old := linkedinMember
	linkedinMember = func(context.Context, *store.Channel) (string, error) { return sub, nil }
	t.Cleanup(func() { linkedinMember = old })
}

// setCalls sets the calls credential made today.
func setCalls(t *testing.T, credential string, n int) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		s.Calls[credential] = &store.Calls{Credential: credential, Day: dest.LinkedInDay(time.Now()), Calls: n}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The channel keeps the member from userinfo and its visibility; the
// credential is tied to api.linkedin.com and expires 60 days after it was
// added (design tests 13 and 16).
func TestLinkedInChannelAdd(t *testing.T) {
	before := time.Now()
	linkedinHome(t)
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Channels["li"]; c.Member != "AbC123xYz" || c.Visibility != "" || c.Credential != "credential:li" {
		t.Fatalf("channel %+v", c)
	}
	i, err := vault.Get("li")
	if err != nil || i.Provider != store.LinkedIn || i.Host != "api.linkedin.com" {
		t.Fatalf("credential %+v %v", i, err)
	}
	if lo, hi := before.Add(60*24*time.Hour), time.Now().Add(60*24*time.Hour); i.ExpiresAt.Before(lo.Add(-time.Second)) || i.ExpiresAt.After(hi) {
		t.Fatalf("expires %v, want 60 days after %v", i.ExpiresAt, before)
	}
	run(t, 0, "channel", "linkedin", "add", "li2", "--credential", "li", "--visibility", "connections")
	if env := runJSON(t, out.ExitUsage, "channel", "linkedin", "add", "bad", "--credential", "li", "--visibility", "everyone"); errorCode(env) != "USAGE" {
		t.Fatalf("everyone: %v", env["error"])
	}
	if env := runJSON(t, out.ExitUsage, "credential", "token", "add", "x", "--provider", "linkedin", "--server", "https://api.linkedin.com"); errorCode(env) != "USAGE" {
		t.Fatalf("server: %v", env["error"])
	}
	st, _ = store.Load()
	if st.Channels["li2"].Visibility != "connections" || st.Channels["bad"] != nil {
		t.Fatalf("li2 %+v, bad %+v", st.Channels["li2"], st.Channels["bad"])
	}
	// a person changes the visibility with --yes; without it CONFIRM_REQUIRED
	if env := runJSON(t, out.ExitPolicy, "channel", "linkedin", "edit", "li", "--visibility", "connections"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("edit without --yes: %v", env["error"])
	}
	run(t, 0, "channel", "linkedin", "edit", "li", "--visibility", "connections", "--yes")
	if env := runJSON(t, out.ExitUsage, "channel", "linkedin", "edit", "li", "--visibility", "everyone", "--yes"); errorCode(env) != "USAGE" {
		t.Fatalf("edit everyone: %v", env["error"])
	}
	// a new credential clears the member of the old token
	run(t, 0, "channel", "linkedin", "edit", "li", "--credential", "li", "--yes")
	st, _ = store.Load()
	if c := st.Channels["li"]; c.Visibility != "connections" || c.Member != "" {
		t.Fatalf("after edits %+v", c)
	}
}

// 14. An agent cannot change the visibility, and cannot publish to a
// protected LinkedIn channel.
func TestLinkedInAgentGuard(t *testing.T) {
	outDir := linkedinHome(t)
	run(t, 0, "channel", "linkedin", "edit", "li", "--protected", "--yes")
	asAgent(t, filepath.Dir(outDir))
	if env := runJSON(t, out.ExitPolicy, "channel", "linkedin", "edit", "li", "--visibility", "connections", "--yes"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("visibility: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "li", "--yes"); errorCode(env) != "NEEDS_PERSON" && errorCode(env) != "PROTECTED_CHANNEL" {
		t.Fatalf("publish: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "channel", "linkedin", "add", "x", "--credential", "li"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("add: %v", env["error"])
	}
	st, _ := store.Load()
	if c := st.Channels["li"]; c.Visibility != "" {
		t.Fatalf("visibility changed to %q", c.Visibility)
	}
}

// 15. An image changed after a person's yes holds the item.
func TestLinkedInApprovalCoversImages(t *testing.T) {
	linkedinHome(t)
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, pngFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	run(t, 0, "channel", "linkedin", "edit", "li", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "li", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	if err := os.WriteFile(img, append(pngFile(t), 0), 0o600); err != nil {
		t.Fatal(err)
	}
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	called := false
	old := publish
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		called = true
		return nil, nil
	}
	t.Cleanup(func() { publish = old })
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "image files changed") || called {
		t.Fatalf("status %q, result %q, sent %v", it.Status, it.Result, called)
	}
}

// 7. The day's calls of a credential are summed over every channel that
// uses it: now (146 used, a post with 2 images costs 5) and for items
// scheduled on the same UTC day.
func TestLinkedInCallBudgetAcrossChannels(t *testing.T) {
	linkedinHome(t)
	run(t, 0, "channel", "linkedin", "add", "li2", "--credential", "li")
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, pngFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img+","+img)
	called := 0
	old := publish
	publish = func(_ context.Context, c *store.Channel, _ dest.Content) (*dest.Result, error) {
		called++
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "posted"}, nil
	}
	t.Cleanup(func() { publish = old })
	setCalls(t, "credential:li", 146)
	if env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "li"); errorCode(env) != "QUOTA_REACHED" {
		t.Fatalf("146 + 5: %v", env["error"])
	}
	// 140 + 5 + 5 passes for one, the two together pass 150: nothing is sent
	setCalls(t, "credential:li", 141)
	if env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "li,li2"); errorCode(env) != "QUOTA_REACHED" || called != 0 {
		t.Fatalf("two channels: %v, %d sent", env["error"], called)
	}
	setCalls(t, "credential:li", 0)
	// a UTC day far out: 30 posts of 5 calls fill it across both channels
	day := time.Now().UTC().AddDate(0, 0, 3).Truncate(24 * time.Hour).Add(10 * time.Hour)
	for i := range 30 {
		ch := []string{"li", "li2"}[i%2]
		run(t, 0, "post", "publish", "n1", "--to", ch, "--at", day.Add(time.Duration(i)*time.Minute).Format(time.RFC3339))
	}
	if env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "li2", "--at", day.Add(5*time.Hour).Format(time.RFC3339)); errorCode(env) != "QUOTA_REACHED" {
		t.Fatalf("31st on the day: %v", env["error"])
	}
	// the next UTC day is free; today's calls do not count for it
	setCalls(t, "credential:li", 150)
	run(t, 0, "post", "publish", "n1", "--to", "li2", "--at", day.Add(24*time.Hour).Format(time.RFC3339))
	// a file channel counts nothing
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", day.Add(time.Hour).Format(time.RFC3339))
}

// The record counts each call in its UTC day and refuses past the limit.
func TestStoreCalls(t *testing.T) {
	setupJobs(t)
	b := storeCalls{}
	for range 3 {
		if err := b.Take("credential:li", "2026-12-27", 3); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Take("credential:li", "2026-12-27", 3); err != dest.ErrCallBudget {
		t.Fatalf("4th call: %v", err)
	}
	if n, _ := b.Used("credential:li", "2026-12-27"); n != 3 {
		t.Fatalf("used %d", n)
	}
	if n, _ := b.Used("credential:li", "2026-12-28"); n != 0 {
		t.Fatalf("next day used %d", n)
	}
	if err := b.Take("credential:li", "2026-12-28", 3); err != nil {
		t.Fatal(err)
	}
	if n, _ := b.Used("credential:li", "2026-12-28"); n != 1 {
		t.Fatalf("after the day change %d", n)
	}
}

// 9. A TIMEOUT on the post call fails the item, and the scheduler does
// not send it again.
func TestLinkedInTimeoutIsNotResent(t *testing.T) {
	linkedinHome(t)
	run(t, 0, "post", "publish", "n1", "--to", "li", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	makeDue(t)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	calls := 0
	old := publish
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		calls++
		return nil, out.Errf(out.ExitTimeout, "TIMEOUT", "the post may be on LinkedIn; look at your profile before you publish again", "linkedin: no answer to the post")
	}
	t.Cleanup(func() { publish = old })
	run(t, 1, "schedule", "start", "--once")
	run(t, 0, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || calls != 1 {
		t.Fatalf("status %q, %d sends", it.Status, calls)
	}
}

// A member read by a send is kept on a channel that had none.
func TestLinkedInMemberIsKept(t *testing.T) {
	linkedinHome(t)
	run(t, 0, "channel", "linkedin", "edit", "li", "--credential", "li", "--yes")
	old := publish
	publish = func(_ context.Context, c *store.Channel, _ dest.Content) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "posted", Member: "NewSub42"}, nil
	}
	t.Cleanup(func() { publish = old })
	run(t, 0, "post", "publish", "n1", "--to", "li")
	st, _ := store.Load()
	if m := st.Channels["li"].Member; m != "NewSub42" {
		t.Fatalf("member %q", m)
	}
}

// 3. A dry run names the plan, makes no call, counts none, and shows no
// token; nor does the audit log.
func TestLinkedInDryRun(t *testing.T) {
	linkedinHome(t)
	setCalls(t, "credential:li", 3)
	got := dataOf(t, 0, "post", "publish", "n1", "--to", "li", "--dry-run")
	if !strings.Contains(got, "a text post, visibility public; costs 1 of the 147 calls left today; LinkedIn makes no link card") ||
		strings.Contains(got, liTestToken) {
		t.Fatalf("dry run %s", got)
	}
	st, _ := store.Load()
	if n := callsOn(st, "credential:li", dest.LinkedInDay(time.Now())); n != 3 {
		t.Fatalf("dry run counted calls: %d", n)
	}
	// the audit log and every other file of the home
	err := filepath.WalkDir(store.Home(), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), liTestToken) {
			t.Errorf("the token is in plain text in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pngFile is a small real PNG.
func pngFile(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// 13. doctor warns when a LinkedIn token has fewer than 7 days left.
func TestLinkedInExpiryWarnings(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	if why := linkedinExpiry(now.Add(8*24*time.Hour), now); why != "" {
		t.Fatalf("8 days: %s", why)
	}
	if why := linkedinExpiry(now.Add(6*24*time.Hour), now); !strings.Contains(string(why), "Token Generator") {
		t.Fatalf("6 days: %q", why)
	}
	list := []vault.Info{
		{Name: "soon", Provider: store.LinkedIn, ExpiresAt: now.Add(6 * 24 * time.Hour)},
		{Name: "fine", Provider: store.LinkedIn, ExpiresAt: now.Add(8 * 24 * time.Hour)},
		{Name: "th", Provider: store.Threads, ExpiresAt: now.Add(2 * 24 * time.Hour)},
	}
	c, ok := linkedinTokensCheck(list, now)
	if !ok || !c.warn || !strings.Contains(string(c.Detail), "soon") || strings.Contains(string(c.Detail), "fine") || strings.Contains(string(c.Detail), "th,") {
		t.Fatalf("%+v %v", c, ok)
	}
}

// test prints the member, the token's bound and the day's calls.
func TestLinkedInTestOutput(t *testing.T) {
	linkedinHome(t)
	exp := time.Date(2027, 2, 25, 0, 0, 0, 0, time.UTC)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, To: "Example Name", Detail: "account Example Name",
			Member: "urn:li:person:AbC123xYz", TokenExpiresAt: exp, CallsToday: &dest.Quota{Used: 3, Total: 150, Window: "UTC day, counted by Kongkow"}}, nil
	})
	got := dataOf(t, 0, "channel", "linkedin", "test", "li")
	if !strings.Contains(got, `"member":"urn:li:person:AbC123xYz"`) || !strings.Contains(got, `"calls_today":{"total":150,"used":3`) ||
		!strings.Contains(got, `"token_expires_at":"2027-02-25T00:00:00Z"`) {
		t.Fatalf("test %s", got)
	}
}
