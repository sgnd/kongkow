package cli

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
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

const igTestToken = "INSTAGRAM-LONG-LIVED-TOKEN"

// instagramHome makes the post n1 (with a JPEG), the file channel f1 and
// an Instagram channel ig with a token, and stubs every call to Meta.
func instagramHome(t *testing.T) string {
	t.Helper()
	outDir := setupJobs(t)
	setCred(t, "ig", igTestToken, store.Instagram)
	stubMediaBase(t)
	stubAccount(t, &store.Account{ID: "17841400000000000", Username: "example_shop"})
	run(t, 0, "channel", "instagram", "add", "ig", "--credential", "ig", "--media-base", "https://media.example.com/k")
	img := filepath.Join(t.TempDir(), "a.jpg")
	if err := os.WriteFile(img, jpegFile(t, 100, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	return outDir
}

func stubAccount(t *testing.T, a *store.Account) {
	t.Helper()
	old := instagramAccount
	instagramAccount = func(context.Context, *store.Channel) (*store.Account, error) { return a, nil }
	t.Cleanup(func() { instagramAccount = old })
}

// jpegFile is a real JPEG of w by h pixels.
func jpegFile(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func stubPublish(t *testing.T, f func(context.Context, *store.Channel, dest.Content) (*dest.Result, error)) {
	t.Helper()
	old := publish
	publish = f
	t.Cleanup(func() { publish = old })
}

// The channel keeps its media base and the account from /me; the
// credential is tied to graph.instagram.com with 60 days; a new credential
// reads the account again.
func TestInstagramChannelAdd(t *testing.T) {
	setupJobs(t)
	setCred(t, "ig", igTestToken, store.Instagram)
	stubMediaBase(t)
	stubAccount(t, &store.Account{ID: "17841400000000000", Username: "example_shop"})
	run(t, 0, "channel", "instagram", "add", "ig", "--credential", "ig", "--media-base", "https://media.example.com/k")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	c := st.Channels["ig"]
	if c.MediaBase != "https://media.example.com/k/" || c.Account == nil || c.Account.ID != "17841400000000000" || c.Account.Username != "example_shop" {
		t.Fatalf("channel %+v", c)
	}
	i, err := vault.Get("ig")
	if err != nil || i.Provider != store.Instagram || i.Host != "graph.instagram.com" {
		t.Fatalf("credential %+v %v", i, err)
	}
	if left := time.Until(i.ExpiresAt); left < 59*24*time.Hour || left > 60*24*time.Hour {
		t.Fatalf("expires in %s", left)
	}
	// every Instagram post has an image: --media-base is required
	if env := runJSON(t, out.ExitUsage, "channel", "instagram", "add", "nobase", "--credential", "ig"); errorCode(env) != "USAGE" {
		t.Fatalf("no media base: %v", env["error"])
	}
	for _, args := range [][]string{
		{"--provider", "instagram", "--exchange"},
		{"--provider", "instagram", "--page", "1"},
		{"--provider", "instagram", "--server", "https://graph.instagram.com"},
	} {
		if env := runJSON(t, out.ExitUsage, append([]string{"credential", "token", "add", "x"}, args...)...); errorCode(env) != "USAGE" {
			t.Errorf("%v: %v", args, env["error"])
		}
	}
	stubAccount(t, &store.Account{ID: "17841400000000099", Username: "second"})
	run(t, 0, "channel", "instagram", "edit", "ig", "--credential", "ig", "--yes")
	st, _ = store.Load()
	if c := st.Channels["ig"]; c.Account == nil || c.Account.ID != "17841400000000099" {
		t.Fatalf("after edit %+v", c.Account)
	}
	data := runJSON(t, 0, "channel", "instagram", "show", "ig")["data"].(map[string]any)
	if a, _ := data["account"].(map[string]any); a["username"] != "second" || strings.Contains(dataOf(t, 0, "channel", "instagram", "show", "ig"), igTestToken) {
		t.Fatalf("show %v", data)
	}
}

// 9. --media-base on add and edit: a host that does not resolve or
// resolves to a private address is USAGE, and the store is unchanged.
func TestInstagramMediaBaseChecked(t *testing.T) {
	instagramHome(t)
	checkMediaBase = func(_ context.Context, raw string) (string, error) {
		return "", out.Usage("--media-base %s: its host resolves to an address that is not public", out.Quote(raw))
	}
	before, _ := store.Load()
	want := before.Channels["ig"].MediaBase
	if env := runJSON(t, out.ExitUsage, "channel", "instagram", "edit", "ig", "--media-base", "https://inside.example/k/", "--yes"); errorCode(env) != "USAGE" {
		t.Fatalf("edit: %v", env["error"])
	}
	if env := runJSON(t, out.ExitUsage, "channel", "instagram", "add", "ig2", "--credential", "ig", "--media-base", "https://nowhere.example/k/"); errorCode(env) != "USAGE" {
		t.Fatalf("add: %v", env["error"])
	}
	st, _ := store.Load()
	if st.Channels["ig"].MediaBase != want || st.Channels["ig2"] != nil {
		t.Fatalf("store changed: %+v", st.Channels)
	}
}

// 10. --at reads the quota and counts the pending items in the window:
// with 99 of 100 used and 1 pending, the next is refused.
func TestInstagramScheduleQuota(t *testing.T) {
	instagramHome(t)
	stubQuota(t, 99, 100)
	stubIGChecks(t)
	run(t, 0, "post", "publish", "n1", "--to", "ig", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "ig", "--at", time.Now().Add(2*time.Hour).Format(time.RFC3339))
	if errorCode(env) != "QUOTA_REACHED" || !strings.Contains(env["error"].(map[string]any)["message"].(string), "instagram publishing quota") {
		t.Fatalf("%v", env["error"])
	}
}

// stubIGChecks takes the stand-in JPEG of n1 through CheckMedia: it has
// no size a decoder reads, so the channel's checks see a real JPEG.
func stubIGChecks(t *testing.T) {
	t.Helper()
	img := filepath.Join(t.TempDir(), "real.jpg")
	if err := os.WriteFile(img, jpegFile(t, 100, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
}

// A post with no image is refused for Instagram before anything is sent.
func TestInstagramNeedsAnImage(t *testing.T) {
	instagramHome(t)
	run(t, 0, "post", "edit", "n1", "--media", "")
	stubPublish(t, func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		t.Fatal("sent")
		return nil, nil
	})
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "ig,f1"); errorCode(env) != "MEDIA_NOT_ALLOWED" ||
		!strings.Contains(env["error"].(map[string]any)["message"].(string), "instagram needs at least one image") {
		t.Fatalf("%v", env["error"])
	}
}

// 18. --thread to an Instagram channel is USAGE from NoChain before any
// request, also when the other channels take chains.
func TestInstagramRefusesThread(t *testing.T) {
	instagramHome(t)
	setCred(t, "m", "MASTODON-TOKEN", store.Mastodon, "https://mastodon.example")
	run(t, 0, "channel", "mastodon", "add", "m", "--credential", "m", "--server", "https://mastodon.example")
	stubPublish(t, func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		t.Fatal("sent")
		return nil, nil
	})
	env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "m,ig", "--thread")
	if errorCode(env) != "USAGE" || !strings.Contains(env["error"].(map[string]any)["message"].(string), "instagram has no reply chain") {
		t.Fatalf("%v", env["error"])
	}
}

// 19. The agent guard: an agent cannot change the media base or reply on
// a protected channel; feed and messages only read.
func TestInstagramAgentGuard(t *testing.T) {
	outDir := instagramHome(t)
	run(t, 0, "channel", "instagram", "edit", "ig", "--protected", "--yes")
	fakeFeed(t, &dest.Feed{Posts: []dest.FeedPost{}})
	n := fakeMessages(t)
	asAgent(t, filepath.Dir(outDir))
	if env := runJSON(t, out.ExitPolicy, "channel", "instagram", "edit", "ig", "--media-base", "https://evil.example/", "--yes"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("media base: %v", env["error"])
	}
	run(t, 0, "channel", "instagram", "feed", "ig")
	run(t, 0, "channel", "instagram", "messages", "ig")
	if env := runJSON(t, out.ExitPolicy, "channel", "instagram", "reply", "ig", "--conversation", "aWdfZAG06", "--text", "hi", "--yes"); errorCode(env) != "NEEDS_PERSON" && errorCode(env) != "PROTECTED_CHANNEL" {
		t.Fatalf("reply: %v", env["error"])
	}
	if env := runJSON(t, out.ExitPolicy, "channel", "instagram", "add", "x", "--credential", "ig", "--media-base", "https://media.example.com/"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("add: %v", env["error"])
	}
	if n.sends != 0 || n.reads != 1 {
		t.Fatalf("sends %d, reads %d", n.sends, n.reads)
	}
	st, _ := store.Load()
	if c := st.Channels["ig"]; c.MediaBase != "https://media.example.com/k/" {
		t.Fatalf("media base changed to %q", c.MediaBase)
	}
}

// 23. An image changed after a person's yes holds the item.
func TestInstagramApprovalCoversImages(t *testing.T) {
	instagramHome(t)
	stubQuota(t, 0, 100)
	img := filepath.Join(t.TempDir(), "b.jpg")
	if err := os.WriteFile(img, jpegFile(t, 100, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "edit", "n1", "--media", img)
	run(t, 0, "channel", "instagram", "edit", "ig", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "ig", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	makeDue(t)
	if err := os.WriteFile(img, jpegFile(t, 100, 101), 0o600); err != nil {
		t.Fatal(err)
	}
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	called := false
	stubPublish(t, func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		called = true
		return nil, nil
	})
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "image files changed") || called {
		t.Fatalf("status %q, result %q, sent %v", it.Status, it.Result, called)
	}
}

// A person's resend reuses the saved container, as on Threads.
func TestInstagramResendReusesTheContainer(t *testing.T) {
	instagramHome(t)
	stubIGChecks(t)
	var resumed []string
	stubPublish(t, func(_ context.Context, _ *store.Channel, content dest.Content) (*dest.Result, error) {
		resumed = append(resumed, content.Resume)
		if content.Prepared != nil {
			content.Prepared("17900000000000001")
		}
		return nil, out.Errorf("instagram: the container failed")
	})
	run(t, out.ExitError, "post", "publish", "n1", "--to", "ig")
	run(t, out.ExitError, "post", "publish", "n1", "--to", "ig")
	if len(resumed) != 2 || resumed[0] != "" || resumed[1] != "17900000000000001" {
		t.Fatalf("resumed %q", resumed)
	}
}

// A dry run shows the Instagram plan; test shows the posts of the day.
func TestInstagramDryRunAndTestOutput(t *testing.T) {
	instagramHome(t)
	stubIGChecks(t)
	old := instagramPlan
	instagramPlan = func(context.Context, *store.Channel, dest.Content) (string, error) {
		return "one image from https://media.example.com/k/; it served the same bytes", nil
	}
	t.Cleanup(func() { instagramPlan = old })
	if got := dataOf(t, 0, "post", "publish", "n1", "--to", "ig", "--dry-run"); !strings.Contains(got, "one image from") || strings.Contains(got, igTestToken) {
		t.Fatalf("dry run %s", got)
	}
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, To: "@example_shop", Detail: "account @example_shop 17841400000000000 (Business)",
			TokenExpiresAt: time.Date(2027, 2, 24, 0, 0, 0, 0, time.UTC), PostsToday: &dest.Quota{Used: 3, Total: 100, Window: "rolling 24 hours"}}, nil
	})
	if got := dataOf(t, 0, "channel", "instagram", "test", "ig"); !strings.Contains(got, `"posts_today":{"total":100,"used":3`) {
		t.Fatalf("test %s", got)
	}
}

// doctor warns 7 days before an Instagram token runs out.
func TestInstagramExpiryWarnings(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	if why := instagramExpiry(now.Add(8*24*time.Hour), now); why != "" {
		t.Fatalf("8 days: %s", why)
	}
	if why := instagramExpiry(now.Add(6*24*time.Hour), now); !strings.Contains(string(why), "credential token edit NAME`") || strings.Contains(string(why), "--exchange") {
		t.Fatalf("6 days: %q", why)
	}
	c, ok := instagramTokensCheck([]vault.Info{
		{Name: "soon", Provider: store.Instagram, ExpiresAt: now.Add(2 * 24 * time.Hour)},
		{Name: "fine", Provider: store.Instagram, ExpiresAt: now.Add(40 * 24 * time.Hour)},
		{Name: "th", Provider: store.Threads, ExpiresAt: now.Add(2 * 24 * time.Hour)},
	}, now)
	if !ok || !strings.Contains(string(c.Detail), "soon") || strings.Contains(string(c.Detail), "fine") || strings.Contains(string(c.Detail), "th") {
		t.Fatalf("%+v %v", c, ok)
	}
}
