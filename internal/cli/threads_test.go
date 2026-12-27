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
	"github.com/sgnd/kongkow/internal/vault"
)

// threadsHome makes the post n1, the file channel f1 and a Threads
// channel th with a long-lived token, and stubs every call to Meta.
func threadsHome(t *testing.T) string {
	t.Helper()
	outDir := setupJobs(t)
	setCred(t, "th", "LONG-LIVED-THREADS-TOKEN", store.Threads)
	stubMediaBase(t)
	run(t, 0, "channel", "threads", "add", "th", "--credential", "th", "--media-base", "https://media.example.com/k")
	return outDir
}

// stubMediaBase lets every https base through, as the real check does for
// a public host, without DNS.
func stubMediaBase(t *testing.T) {
	t.Helper()
	old := checkMediaBase
	checkMediaBase = func(_ context.Context, raw string) (string, error) {
		if !strings.HasPrefix(raw, "https://") {
			return "", out.Usage("--media-base must use https")
		}
		return strings.TrimSuffix(raw, "/") + "/", nil
	}
	t.Cleanup(func() { checkMediaBase = old })
}

func stubQuota(t *testing.T, used, total int) {
	t.Helper()
	old := readQuota
	readQuota = func(context.Context, *store.Channel) (*dest.Quota, error) {
		return &dest.Quota{Used: used, Total: total, Window: "rolling 24 hours"}, nil
	}
	t.Cleanup(func() { readQuota = old })
}

func errorCode(env map[string]any) string {
	e, _ := env["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

// The channel keeps its media base as a folder address, and a credential
// added for Threads keeps when Meta says it expires.
func TestThreadsChannelAdd(t *testing.T) {
	threadsHome(t)
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Channels["th"]; c.MediaBase != "https://media.example.com/k/" || c.Credential != "credential:th" {
		t.Fatalf("channel %+v", c)
	}
	i, err := vault.Get("th")
	if err != nil || i.Provider != store.Threads || i.Host != "graph.threads.net" || i.ExpiresAt.IsZero() {
		t.Fatalf("credential %+v %v", i, err)
	}
	// a media base is not needed for a text-only channel
	setCred(t, "th2", "ANOTHER-LONG-TOKEN", store.Threads)
	run(t, 0, "channel", "threads", "add", "plain", "--credential", "th2")
	if env := runJSON(t, out.ExitUsage, "channel", "threads", "add", "bad", "--credential", "th2", "--media-base", "http://media.example.com/"); errorCode(env) != "USAGE" {
		t.Fatalf("http base: %v", env["error"])
	}
	// --exchange is for Threads only, --server is not for Threads
	if env := runJSON(t, out.ExitUsage, "credential", "token", "add", "x", "--provider", "telegram", "--exchange"); errorCode(env) != "USAGE" {
		t.Fatalf("exchange for telegram: %v", env["error"])
	}
	if env := runJSON(t, out.ExitUsage, "credential", "token", "add", "x", "--provider", "threads", "--server", "https://graph.threads.net"); errorCode(env) != "USAGE" {
		t.Fatalf("server for threads: %v", env["error"])
	}
}

// A one-hour token is refused on add, with the hint to exchange it.
func TestThreadsShortLivedTokenRefusedOnAdd(t *testing.T) {
	setupJobs(t)
	oldV, oldF := readValue, threadsFacts
	readValue = func() (string, error) { return "SHORT-LIVED-TOKEN", nil }
	threadsFacts = func(context.Context, string) (dest.TokenFacts, error) {
		return dest.TokenFacts{ExpiresAt: time.Now().Add(time.Hour), ShortLived: true}, nil
	}
	t.Cleanup(func() { readValue, threadsFacts = oldV, oldF })
	env := runJSON(t, out.ExitUsage, "credential", "token", "add", "th", "--provider", "threads")
	if errorCode(env) != "CREDENTIAL_KIND" {
		t.Fatalf("%v", env["error"])
	}
	if _, err := vault.Get("th"); err == nil {
		t.Fatal("a short-lived token was stored")
	}
}

// 13. --exchange reads the short-lived token and the app secret from
// stdin, stores only the long-lived token with its expiry, and the secret
// is in no file of the home.
func TestThreadsExchangeStoresOnlyTheLongToken(t *testing.T) {
	setupJobs(t)
	const secret = "APP-SECRET-NEVER-STORED"
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("SHORT-LIVED-TOKEN\n" + secret + "\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	oldIn, oldX := os.Stdin, exchangeToken
	os.Stdin = r
	exp := time.Now().Add(60 * 24 * time.Hour).UTC().Truncate(time.Second)
	var got []string
	exchangeToken = func(_ context.Context, short, s string) (string, time.Time, error) {
		got = append(got, short, s)
		return "LONG-LIVED-FROM-META", exp, nil
	}
	t.Cleanup(func() { os.Stdin, exchangeToken = oldIn, oldX })
	run(t, 0, "credential", "token", "add", "th", "--provider", "threads", "--exchange")
	if len(got) != 2 || got[0] != "SHORT-LIVED-TOKEN" || got[1] != secret {
		t.Fatalf("exchange got %v", got)
	}
	c, err := vault.ResolveFor("credential:th", store.Threads, "graph.threads.net")
	if err != nil || c.Value != "LONG-LIVED-FROM-META" || !c.ExpiresAt.Equal(exp) {
		t.Fatalf("stored %+v %v", c, err)
	}
	store.Close()
	_ = filepath.WalkDir(os.Getenv("KONGKOW_HOME"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), secret) || strings.Contains(string(b), "SHORT-LIVED-TOKEN") {
			t.Errorf("%s holds the app secret or the short-lived token", p)
		}
		return nil
	})
}

// A refresh writes the new value over the old and leaves an audit line
// without it.
func TestThreadsRefreshIsAudited(t *testing.T) {
	threadsHome(t)
	host, _ := dest.CredentialHost(&store.Channel{Provider: store.Threads})
	exp := time.Now().Add(60 * 24 * time.Hour)
	read, err := vault.ResolveFor("credential:th", store.Threads, host)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRefreshed("credential:th", store.Threads, host, "REFRESHED-TOKEN-VALUE", read.UpdatedAt, exp); err != nil {
		t.Fatal(err)
	}
	c, err := vault.ResolveFor("credential:th", store.Threads, host)
	if err != nil || c.Value != "REFRESHED-TOKEN-VALUE" {
		t.Fatalf("%+v %v", c, err)
	}
	entries := dataOf(t, 0, "audit", "list", "--limit", "5")
	if !strings.Contains(entries, "credential refreshed") || strings.Contains(entries, "REFRESHED-TOKEN-VALUE") {
		t.Fatalf("audit %s", entries)
	}
}

// 7. --at reads the quota and counts the channel's pending items in the
// same 24 hours: with 249 used, one item fits and the next is refused.
func TestThreadsScheduleQuota(t *testing.T) {
	threadsHome(t)
	stubQuota(t, 249, 250)
	soon := time.Now().Add(time.Hour).Format(time.RFC3339)
	later := time.Now().Add(2 * time.Hour).Format(time.RFC3339)
	run(t, 0, "post", "publish", "n1", "--to", "th", "--at", soon)
	env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "th", "--at", later)
	if errorCode(env) != "QUOTA_REACHED" {
		t.Fatalf("%v", env["error"])
	}
	// two days out, today's posts no longer count
	run(t, 0, "post", "publish", "n1", "--to", "th", "--at", time.Now().Add(49*time.Hour).Format(time.RFC3339))
	// another provider reads no quota
	readQuota = func(context.Context, *store.Channel) (*dest.Quota, error) {
		t.Fatal("quota read for a file channel")
		return nil, nil
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", later)
}

func TestCheckQuotaWindow(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	c := &store.Channel{Name: "th"}
	s := &store.State{Items: map[string]*store.Item{
		"a": {Channel: "th", Status: store.Pending, At: now.Add(23 * time.Hour)},
		"b": {Channel: "th", Status: store.Done, At: now.Add(time.Hour)},
		"c": {Channel: "other", Status: store.Pending, At: now.Add(time.Hour)},
		"d": {Channel: "th", Status: store.Pending, At: now.Add(30 * time.Hour)},
	}}
	q := &dest.Quota{Used: 248, Total: 250}
	if err := checkQuota(s, c, now.Add(time.Hour), q, now); err != nil {
		t.Fatalf("248 used + 1 pending + 1: %v", err)
	}
	q.Used = 249
	if err := checkQuota(s, c, now.Add(time.Hour), q, now); err == nil {
		t.Fatal("249 used + 1 pending + 1 passed")
	}
	if err := checkQuota(s, c, now.Add(26*time.Hour), q, now); err != nil {
		t.Fatalf("outside today's window: %v", err)
	}
	if err := checkQuota(s, c, now, nil, now); err != nil {
		t.Fatal("no quota is no limit")
	}
}

// Links are checked before anything is sent or scheduled.
func TestThreadsTooManyLinksStopsPublish(t *testing.T) {
	threadsHome(t)
	stubQuota(t, 0, 250)
	run(t, 0, "post", "edit", "n1", "--body", "https://a.example/1 https://a.example/2 https://a.example/3 https://a.example/4 https://a.example/5 https://a.example/6")
	called := false
	old := publish
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		called = true
		return nil, nil
	}
	t.Cleanup(func() { publish = old })
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "th,f1"); errorCode(env) != "TOO_MANY_LINKS" {
		t.Fatalf("%v", env["error"])
	}
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "th", "--at", time.Now().Add(time.Hour).Format(time.RFC3339)); errorCode(env) != "TOO_MANY_LINKS" {
		t.Fatalf("--at: %v", env["error"])
	}
	if called {
		t.Fatal("something was sent")
	}
}

// 10. A person's resend of a failed post reuses its container while it is
// younger than 24 hours and the post is the same; an older one, or a
// changed post, makes a new one.
func TestThreadsResendReusesTheContainer(t *testing.T) {
	threadsHome(t)
	var resumed []string
	old := publish
	publish = func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		resumed = append(resumed, content.Resume)
		if content.Prepared != nil {
			content.Prepared("90123")
		}
		return nil, out.Errorf("threads: the container failed")
	}
	t.Cleanup(func() { publish = old })
	run(t, out.ExitError, "post", "publish", "n1", "--to", "th")
	st, _ := store.Load()
	var first *store.Item
	for _, it := range st.Items {
		first = it
	}
	if len(first.Parts) != 1 || first.Parts[0].Ref != "90123" || first.Parts[0].HandleAt.IsZero() || first.Parts[0].SentDigest == "" {
		t.Fatalf("item %+v", first)
	}
	run(t, out.ExitError, "post", "publish", "n1", "--to", "th")
	if len(resumed) != 2 || resumed[0] != "" || resumed[1] != "90123" {
		t.Fatalf("resumed %q", resumed)
	}

	// older than 24 hours: a new container
	if err := store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			if len(it.Parts) == 1 && it.Parts[0].Ref != "" {
				it.Parts[0].HandleAt = time.Now().Add(-25 * time.Hour)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	resumed = nil
	run(t, out.ExitError, "post", "publish", "n1", "--to", "th")
	if len(resumed) != 1 || resumed[0] != "" {
		t.Fatalf("old container reused: %q", resumed)
	}

	// a changed post: a new container
	resumed = nil
	run(t, 0, "post", "edit", "n1", "--body", "changed text")
	run(t, out.ExitError, "post", "publish", "n1", "--to", "th")
	if len(resumed) != 1 || resumed[0] != "" {
		t.Fatalf("container reused for another text: %q", resumed)
	}
}

// 16. The agent guard holds as for other providers.
func TestThreadsAgentGuard(t *testing.T) {
	outDir := threadsHome(t)
	run(t, 0, "channel", "threads", "edit", "th", "--protected", "--yes")
	asAgent(t, filepath.Dir(outDir))
	if env := runJSON(t, out.ExitPolicy, "channel", "threads", "edit", "th", "--media-base", "https://evil.example/", "--yes"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("media base: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "th", "--yes"); errorCode(env) != "PROTECTED_CHANNEL" && errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("publish: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "credential", "token", "edit", "th", "--exchange"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("exchange: %v", env["error"])
	}
	st, _ := store.Load()
	if c := st.Channels["th"]; c.MediaBase != "https://media.example.com/k/" {
		t.Fatalf("media base changed to %q", c.MediaBase)
	}
}

// 17. An image changed after a person's yes holds the item, as on the
// other networks.
func TestThreadsApprovalCoversImages(t *testing.T) {
	threadsHome(t)
	stubQuota(t, 0, 250)
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nthe picture the person saw"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	run(t, 0, "channel", "threads", "edit", "th", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "th", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nanother picture"), 0o600); err != nil {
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

// A dry run shows the Threads plan, and the test row the token facts.
func TestThreadsDryRunAndTestOutput(t *testing.T) {
	threadsHome(t)
	old := threadsPlan
	threadsPlan = func(context.Context, *store.Channel, dest.Content) (string, error) { return "a text post", nil }
	t.Cleanup(func() { threadsPlan = old })
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "th", "--dry-run"); !strings.Contains(got, `"detail":"a text post"`) ||
		strings.Contains(got, "LONG-LIVED-THREADS-TOKEN") {
		t.Fatalf("dry run %s", got)
	}
	exp := time.Date(2027, 2, 24, 0, 0, 0, 0, time.UTC)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, To: "@example_handle", Detail: "account @example_handle",
			TokenExpiresAt: exp, Scopes: []string{"threads_basic", "threads_content_publish"}}, nil
	})
	got := dataOf(t, 0, "channel", "threads", "test", "th")
	if !strings.Contains(got, `"token_expires_at":"2027-02-24T00:00:00Z"`) || !strings.Contains(got, `"scopes":["threads_basic","threads_content_publish"]`) {
		t.Fatalf("test %s", got)
	}
}

// doctor warns 7 days before a token or its grant runs out.
func TestThreadsExpiryWarnings(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	if why := threadsExpiry(now.Add(8*24*time.Hour), now.Add(80*24*time.Hour), now); why != "" {
		t.Fatalf("8 days left: %s", why)
	}
	if why := threadsExpiry(now.Add(6*24*time.Hour), time.Time{}, now); !strings.Contains(string(why), "token expires") {
		t.Fatalf("token: %q", why)
	}
	if why := threadsExpiry(now.Add(50*24*time.Hour), now.Add(3*24*time.Hour), now); !strings.Contains(string(why), "permission grant") {
		t.Fatalf("grant: %q", why)
	}
	list := []vault.Info{
		{Name: "soon", Provider: store.Threads, ExpiresAt: now.Add(2 * 24 * time.Hour)},
		{Name: "fine", Provider: store.Threads, ExpiresAt: now.Add(40 * 24 * time.Hour)},
		{Name: "tg", Provider: store.Telegram},
	}
	c, ok := threadsTokensCheck(list, now)
	if !ok || !c.warn || !strings.Contains(string(c.Detail), "soon") || strings.Contains(string(c.Detail), "fine") {
		t.Fatalf("%+v %v", c, ok)
	}
}

func TestSplitExchange(t *testing.T) {
	tok, sec, err := splitExchange(strings.NewReader("T1\r\nS1\r\n"))
	if err != nil || tok != "T1" || sec != "S1" {
		t.Fatalf("%q %q %v", tok, sec, err)
	}
	if _, _, err := splitExchange(strings.NewReader("only one line")); err == nil {
		t.Fatal("one line passed")
	}
	if _, _, err := splitExchange(strings.NewReader("a\nb\nc\n")); err == nil {
		t.Fatal("three lines passed")
	}
}

// edit checks a new media base, before the state lock, and keeps it as a
// folder address; a refused one changes nothing.
func TestThreadsEditMediaBase(t *testing.T) {
	threadsHome(t)
	run(t, 0, "channel", "threads", "edit", "th", "--media-base", "https://img.example.com/new", "--yes")
	run(t, out.ExitUsage, "channel", "threads", "edit", "th", "--media-base", "http://img.example.com/x", "--yes")
	st, _ := store.Load()
	if c := st.Channels["th"]; c.MediaBase != "https://img.example.com/new/" {
		t.Fatalf("media base %q", c.MediaBase)
	}
}
