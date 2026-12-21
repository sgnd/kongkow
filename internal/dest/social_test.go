package dest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/store"
)

// fakeAPI answers each path with a fixed JSON reply and records the
// requests it got, keyed by path. It speaks https, as every network does;
// trustTestServer lets this package's client accept its certificate.
type fakeAPI struct {
	srv   *httptest.Server
	got   map[string]map[string]any
	auth  map[string]string
	hosts []string
}

func newFakeAPI(t *testing.T, replies map[string]string) *fakeAPI {
	t.Helper()
	f := &fakeAPI{got: map[string]map[string]any{}, auth: map[string]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hosts = append(f.hosts, r.Host)
		reply, ok := replies[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
			return
		}
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.got[r.URL.Path] = body
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		if strings.HasPrefix(reply, "!") { // an error answer
			w.WriteHeader(http.StatusUnauthorized)
			reply = reply[1:]
		}
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(f.srv.Close)
	trustTestServer(t, f.srv)
	return f
}

// trustTestServer lets this package's HTTP client accept srv's
// certificate, and changes nothing else of the client (its timeout and its
// redirect rule stay). Only tests can: a released binary has no way to
// change the client, and its Mastodon addresses must be https.
func trustTestServer(t *testing.T, srv *httptest.Server) {
	t.Helper()
	old := httpClient
	c := *old
	c.Transport = srv.Client().Transport
	httpClient = &c
	t.Cleanup(func() { httpClient = old })
}

func secretResolver(ref, kind, host string) (Login, error) {
	return Login{User: "me.bsky.social", Value: "SECRET"}, nil
}

// Every network asks the resolver for its token with the host the token is
// then sent to, so the vault can refuse a secret set for another host.
func TestTheResolverIsAskedForTheHostTheTokenGoesTo(t *testing.T) {
	f := newFakeAPI(t, map[string]string{
		"/botSECRET/getMe":                       `{"ok":true,"result":{"username":"bot"}}`,
		"/botSECRET/sendMessage":                 `{"ok":true,"result":{}}`,
		"/api/v1/accounts/verify_credentials":    `{"acct":"me"}`,
		"/api/v1/statuses":                       `{"url":""}`,
		"/xrpc/com.atproto.server.createSession": `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`,
		"/xrpc/com.atproto.repo.createRecord":    `{"uri":"at://did:plc:me/app.bsky.feed.post/1"}`,
	})
	oldTG, oldBsky := telegramBase, bskyService
	telegramBase, bskyService = f.srv.URL, f.srv.URL
	t.Cleanup(func() { telegramBase, bskyService = oldTG, oldBsky })
	host := strings.TrimPrefix(f.srv.URL, "https://")

	for _, d := range []*store.Channel{
		{Name: "t", Provider: store.Telegram, Chat: "42", Credential: "credential:t"},
		{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"},
		{Name: "b", Provider: store.Bluesky, Credential: "credential:b"},
	} {
		var asked []string
		resolve := func(ref, provider, h string) (Login, error) {
			asked = append(asked, ref+" "+provider+" "+h)
			return Login{User: "me.bsky.social", Value: "SECRET"}, nil
		}
		f.hosts = nil
		if _, err := Test(t.Context(), d, resolve); err != nil {
			t.Fatalf("%s test: %v", d.Provider, err)
		}
		if _, err := Publish(t.Context(), d, Content{Body: "x"}, resolve); err != nil {
			t.Fatalf("%s publish: %v", d.Provider, err)
		}
		want := d.Credential + " " + d.Provider + " " + host
		if len(asked) != 2 || asked[0] != want || asked[1] != want {
			t.Errorf("%s: resolver asked %q, want %q twice", d.Provider, asked, want)
		}
		for _, h := range f.hosts {
			if h != host {
				t.Errorf("%s: a request went to %s, not %s", d.Provider, h, host)
			}
		}
	}
}

func TestCredentialHost(t *testing.T) {
	cases := []struct {
		d    store.Channel
		want string
	}{
		{store.Channel{Provider: store.Telegram}, "api.telegram.org"},
		{store.Channel{Provider: store.Bluesky}, "bsky.social"},
		{store.Channel{Provider: store.Mastodon, Server: "https://Mastodon.Social/"}, "mastodon.social"},
		{store.Channel{Provider: store.Mastodon, Server: "https://mastodon.social:443/@me"}, "mastodon.social"},
		{store.Channel{Provider: store.Mastodon, Server: "https://m.example:8443"}, "m.example:8443"},
	}
	for _, c := range cases {
		if got, err := CredentialHost(&c.d); err != nil || got != c.want {
			t.Errorf("%s %q: got %q %v, want %q", c.d.Provider, c.d.Server, got, err, c.want)
		}
	}
	for _, d := range []store.Channel{
		{Provider: store.Mastodon, Server: "http://127.0.0.1:8080"},
		{Provider: store.Mastodon, Server: "http://localhost:8080"},
		{Provider: store.Mastodon, Server: "mastodon.social"},
		{Provider: store.File, Dir: "/tmp"},
	} {
		if got, err := CredentialHost(&d); err == nil {
			t.Errorf("%s %q: want an error, got %q", d.Provider, d.Server, got)
		}
	}
}

func TestMastodonPublish(t *testing.T) {
	replies := map[string]string{}
	f := newFakeAPI(t, replies)
	link := f.srv.URL + "/@me/1"
	replies["/api/v1/statuses"] = `{"url":"` + link + `"}`
	d := &store.Channel{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}
	r, err := Publish(t.Context(), d, Content{Title: "Hi", Body: "world"}, secretResolver)
	if err != nil {
		t.Fatal(err)
	}
	if r.Detail != "posted "+link {
		t.Fatalf("detail %q", r.Detail)
	}
	if f.got["/api/v1/statuses"]["status"] != "Hi\n\nworld" || f.auth["/api/v1/statuses"] != "Bearer SECRET" {
		t.Fatalf("request %v %q", f.got, f.auth)
	}
}

func TestMastodonTestAndError(t *testing.T) {
	f := newFakeAPI(t, map[string]string{
		"/api/v1/accounts/verify_credentials": `{"acct":"me"}`,
		"/api/v1/statuses":                    `!{"error":"The access token is invalid"}`,
	})
	d := &store.Channel{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}
	r, err := Test(t.Context(), d, secretResolver)
	if err != nil || r.Detail != "account @me" {
		t.Fatalf("test %v %v", r, err)
	}
	_, err = Publish(t.Context(), d, Content{Body: "x"}, secretResolver)
	if err == nil || !strings.Contains(err.Error(), "access token is invalid") {
		t.Fatalf("err %v", err)
	}
}

func TestMastodonNeedsHTTPS(t *testing.T) {
	for _, target := range []string{"http://mastodon.social", "http://127.0.0.1:8080", "http://localhost:8080", "mastodon.social", ""} {
		if _, err := MastodonBase(target); err == nil {
			t.Fatalf("%q should be refused", target)
		}
	}
	if b, err := MastodonBase("https://mastodon.social/"); err != nil || b != "https://mastodon.social" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestBlueskyPublish(t *testing.T) {
	f := newFakeAPI(t, map[string]string{
		"/xrpc/com.atproto.server.createSession":   `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`,
		"/xrpc/com.atproto.repo.createRecord":      `{"uri":"at://did:plc:me/app.bsky.feed.post/1"}`,
		"/xrpc/com.atproto.identity.resolveHandle": `{"did":"did:plc:friend"}`,
	})
	old := bskyService
	bskyService = f.srv.URL
	t.Cleanup(func() { bskyService = old })

	d := &store.Channel{Name: "b", Provider: store.Bluesky, Credential: "credential:b"}
	r, err := Publish(t.Context(), d, Content{Body: "hello @friend.bsky.social"}, secretResolver)
	if err != nil {
		t.Fatal(err)
	}
	if r.Detail != "posted at://did:plc:me/app.bsky.feed.post/1" {
		t.Fatalf("detail %q", r.Detail)
	}
	login := f.got["/xrpc/com.atproto.server.createSession"]
	if login["identifier"] != "me.bsky.social" || login["password"] != "SECRET" {
		t.Fatalf("login %v", login)
	}
	rec := f.got["/xrpc/com.atproto.repo.createRecord"]
	if rec["repo"] != "did:plc:me" || f.auth["/xrpc/com.atproto.repo.createRecord"] != "Bearer JWT" {
		t.Fatalf("record %v", rec)
	}
	record := rec["record"].(map[string]any)
	if record["text"] != "hello @friend.bsky.social" {
		t.Fatalf("text %v", record["text"])
	}
	if fs, _ := record["facets"].([]any); len(fs) != 1 {
		t.Fatalf("facets %v", record["facets"])
	}
	tr, err := Test(t.Context(), d, secretResolver)
	if err != nil || tr.Detail != "account @me.bsky.social" {
		t.Fatalf("test %v %v", tr, err)
	}
}

func TestLengthLimits(t *testing.T) {
	long := strings.Repeat("é", 301) // runes, not bytes, are counted
	b := &store.Channel{Provider: store.Bluesky}
	if err := CheckLength(b, Content{Body: long}); err == nil {
		t.Fatal("bluesky should refuse 301 characters")
	}
	if err := CheckLength(b, Content{Body: long[:len(long)-2]}); err != nil {
		t.Fatalf("300 characters should pass: %v", err)
	}
	m := &store.Channel{Provider: store.Mastodon}
	if err := CheckLength(m, Content{Body: long}); err != nil {
		t.Fatalf("mastodon allows 500: %v", err)
	}
	// Nothing is sent when the post is too long.
	if _, err := Publish(t.Context(), &store.Channel{Provider: store.Bluesky, Credential: "credential:b"},
		Content{Body: long}, secretResolver); err == nil || !strings.Contains(err.Error(), "allows 300") {
		t.Fatalf("err %v", err)
	}
}

// No call follows a redirect: the token, the password or the session
// would go with it to wherever the answer points.
func TestNoRedirectIsFollowed(t *testing.T) {
	var followed []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = append(followed, r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"ok":true,"result":{"username":"bot"},"acct":"me","accessJwt":"JWT","did":"d","handle":"h"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	trustTestServer(t, srv)
	oldTG, oldBsky := telegramBase, bskyService
	telegramBase, bskyService = srv.URL, srv.URL
	t.Cleanup(func() { telegramBase, bskyService = oldTG, oldBsky })
	for _, d := range []*store.Channel{
		{Name: "t", Provider: store.Telegram, Chat: "42", Credential: "credential:t"},
		{Name: "m", Provider: store.Mastodon, Server: srv.URL, Credential: "credential:m"},
		{Name: "b", Provider: store.Bluesky, Credential: "credential:b"},
	} {
		_, err := Test(t.Context(), d, secretResolver)
		if err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Errorf("%s: want a refused redirect, got %v", d.Provider, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error holds the secret: %v", d.Provider, err)
		}
	}
	if len(followed) > 0 {
		t.Fatalf("a redirect was followed %d times", len(followed))
	}
}
