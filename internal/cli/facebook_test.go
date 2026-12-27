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

const fbTestToken = "FACEBOOK-PAGE-TOKEN-VALUE"

// facebookHome makes the post n1, the file channel f1 and a Facebook
// channel fb with a Page token, and stubs the /me call of `add`.
func facebookHome(t *testing.T) string {
	t.Helper()
	outDir := setupJobs(t)
	stubPage(t, &store.Page{ID: "123456789012345", Name: "Example Page"})
	setCred(t, "fb", fbTestToken, store.Facebook)
	run(t, 0, "channel", "facebook", "add", "fb", "--credential", "fb")
	return outDir
}

func stubPage(t *testing.T, p *store.Page) {
	t.Helper()
	old := facebookPage
	facebookPage = func(context.Context, *store.Channel) (*store.Page, error) { return p, nil }
	t.Cleanup(func() { facebookPage = old })
}

// The channel keeps the Page from /me; the credential is tied to
// graph.facebook.com; a facebook token needs --exchange --page.
func TestFacebookChannelAdd(t *testing.T) {
	facebookHome(t)
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Channels["fb"]; c.Page == nil || c.Page.ID != "123456789012345" || c.Page.Name != "Example Page" || c.Credential != "credential:fb" {
		t.Fatalf("channel %+v", c)
	}
	i, err := vault.Get("fb")
	if err != nil || i.Provider != store.Facebook || i.Host != "graph.facebook.com" || !i.ExpiresAt.IsZero() {
		t.Fatalf("credential %+v %v", i, err)
	}
	for _, args := range [][]string{
		{"--provider", "facebook"},
		{"--provider", "facebook", "--exchange"},
		{"--provider", "facebook", "--page", "1"},
		{"--provider", "threads", "--exchange", "--page", "1"},
		{"--provider", "facebook", "--exchange", "--page", "1", "--server", "https://graph.facebook.com"},
	} {
		if env := runJSON(t, out.ExitUsage, append([]string{"credential", "token", "add", "x"}, args...)...); errorCode(env) != "USAGE" {
			t.Errorf("%v: %v", args, env["error"])
		}
	}
	// a new credential reads its Page again
	stubPage(t, &store.Page{ID: "42", Name: "Second Page"})
	run(t, 0, "channel", "facebook", "edit", "fb", "--credential", "fb", "--yes")
	st, _ = store.Load()
	if c := st.Channels["fb"]; c.Page == nil || c.Page.ID != "42" {
		t.Fatalf("after edit %+v", c.Page)
	}
	data := runJSON(t, 0, "channel", "facebook", "show", "fb")["data"].(map[string]any)
	if p, _ := data["page"].(map[string]any); p["id"] != "42" || p["name"] != "Second Page" {
		t.Fatalf("show %v", data)
	}
}

// 6. The exchange reads three lines and stores only the Page token: the
// user token and the app secret are in no file.
func TestFacebookExchangeStoresOnlyThePageToken(t *testing.T) {
	setupJobs(t)
	const secret, short = "APP-SECRET-NEVER-STORED", "SHORT-LIVED-USER-TOKEN"
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(short + "\n1234\n" + secret + "\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	oldIn, oldX := os.Stdin, facebookExchange
	os.Stdin = r
	var got []string
	facebookExchange = func(_ context.Context, s, app, sec, page string) (string, error) {
		got = append(got, s, app, sec, page)
		return "PAGE-TOKEN-FROM-META", nil
	}
	t.Cleanup(func() { os.Stdin, facebookExchange = oldIn, oldX })
	run(t, 0, "credential", "token", "add", "fb", "--provider", "facebook", "--exchange", "--page", "123456789012345")
	if strings.Join(got, ",") != short+",1234,"+secret+",123456789012345" {
		t.Fatalf("exchange got %v", got)
	}
	c, err := vault.ResolveFor("credential:fb", store.Facebook, "graph.facebook.com")
	if err != nil || c.Value != "PAGE-TOKEN-FROM-META" {
		t.Fatalf("stored %+v %v", c, err)
	}
	store.Close()
	_ = filepath.WalkDir(os.Getenv("KONGKOW_HOME"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), secret) || strings.Contains(string(b), short) {
			t.Errorf("%s holds the app secret or the user token", p)
		}
		return nil
	})
	if _, _, _, err := splitFacebookExchange(strings.NewReader("a\nb")); err == nil {
		t.Fatal("two lines")
	}
	if _, _, _, err := splitFacebookExchange(strings.NewReader("a\nb\nc\nd\n")); err == nil {
		t.Fatal("four lines")
	}
}

// 12. An agent reads the feed and the messages, but cannot reply through
// a protected channel or add one.
func TestFacebookAgentGuard(t *testing.T) {
	outDir := facebookHome(t)
	run(t, 0, "channel", "facebook", "edit", "fb", "--protected", "--yes")
	fakeFeed(t, &dest.Feed{Posts: []dest.FeedPost{}})
	n := fakeMessages(t)
	asAgent(t, filepath.Dir(outDir))
	run(t, 0, "channel", "facebook", "feed", "fb")
	run(t, 0, "channel", "facebook", "messages", "fb")
	if env := runJSON(t, out.ExitPolicy, "channel", "facebook", "reply", "fb", "--conversation", "t_123", "--text", "hi", "--yes"); errorCode(env) != "NEEDS_PERSON" && errorCode(env) != "PROTECTED_CHANNEL" {
		t.Fatalf("reply: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "channel", "facebook", "add", "x", "--credential", "fb"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("add: %v", env["error"])
	}
	if n.sends != 0 || n.reads != 1 {
		t.Fatalf("sends %d, reads %d", n.sends, n.reads)
	}
}

// 15. An image changed after a person's yes holds the item.
func TestFacebookApprovalCoversImages(t *testing.T) {
	facebookHome(t)
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, pngFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	run(t, 0, "channel", "facebook", "edit", "fb", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "fb", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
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

// A dry run says what Facebook would get and calls nothing; a WebP image
// is refused before anything is sent.
func TestFacebookDryRun(t *testing.T) {
	facebookHome(t)
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, pngFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img+","+img)
	old := publish
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		t.Fatal("a dry run published")
		return nil, nil
	}
	t.Cleanup(func() { publish = old })
	data := runJSON(t, 0, "post", "publish", "n1", "--to", "fb", "--dry-run")["data"].(map[string]any)
	rows, _ := data["results"].([]any)
	if len(rows) != 1 || !strings.Contains(rows[0].(map[string]any)["detail"].(string), "2 images, uploaded unpublished") {
		t.Fatalf("dry run %v", data)
	}
	webp := filepath.Join(t.TempDir(), "a.webp")
	if err := os.WriteFile(webp, append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 20)...), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", webp)
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "fb"); errorCode(env) != "MEDIA_NOT_ALLOWED" {
		t.Fatalf("webp: %v", env["error"])
	}
}

// doctor warns when Meta's data access for a Page token ends within 7 days.
func TestFacebookExpiryWarning(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	if why := facebookExpiry(now.Add(8*24*time.Hour), now); why != "" {
		t.Fatalf("8 days: %s", why)
	}
	if why := facebookExpiry(now.Add(6*24*time.Hour), now); !strings.Contains(string(why), "--exchange --page PAGE_ID") {
		t.Fatalf("6 days: %q", why)
	}
	if facebookExpiry(time.Time{}, now) != "" {
		t.Fatal("no date")
	}
}
