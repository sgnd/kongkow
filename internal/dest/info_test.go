package dest

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/store"
)

// channel info reads the account and the limits from each network, with
// the credential for the host it goes to, and publishes nothing; an
// instance that says its own limits wins over kongkow's, and one that says
// none keeps them.
func TestAccountInfo(t *testing.T) {
	f := newFakeAPI(t, map[string]string{
		"/botSECRET/getMe":                       `{"ok":true,"result":{"username":"bot"}}`,
		"/api/v1/accounts/verify_credentials":    `{"acct":"me"}`,
		"/api/v2/instance":                       `{"configuration":{"statuses":{"max_characters":1000,"max_media_attachments":6},"media_attachments":{"image_size_limit":2000000}}}`,
		"/xrpc/com.atproto.server.createSession": `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`,
	})
	oldTG, oldBsky := telegramBase, bskyService
	telegramBase, bskyService = f.srv.URL, f.srv.URL
	t.Cleanup(func() { telegramBase, bskyService = oldTG, oldBsky })
	resolve := func(_, _, _ string) (Login, error) { return Login{User: "me.bsky.social", Value: "SECRET"}, nil }
	for _, c := range []struct {
		ch   *store.Channel
		want Info
	}{
		{&store.Channel{Name: "t", Provider: store.Telegram, Chat: "42", Credential: "credential:t"}, Info{Account: "@bot", TextLimit: 4096}},
		// issue #48: publish keeps its own 500 characters and 4 images, whatever the instance says
		{&store.Channel{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}, Info{Account: "@me", TextLimit: 1000, Images: 6, ImageBytes: 2000000, PublishTextLimit: 500, PublishImages: 4, PublishImageBytes: mastodonImageSize}},
		{&store.Channel{Name: "b", Provider: store.Bluesky, Credential: "credential:b"}, Info{Account: "@me.bsky.social", TextLimit: 300, Images: 4, ImageBytes: blueskyImageSize, PublishTextLimit: 300, PublishImages: 4, PublishImageBytes: blueskyImageSize}},
	} {
		got, err := AccountInfo(t.Context(), c.ch, resolve)
		if err != nil || !reflect.DeepEqual(*got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.ch.Provider, got, err, c.want)
		}
	}
	for path := range f.got {
		if strings.Contains(path, "status") || strings.Contains(path, "send") || strings.Contains(path, "createRecord") {
			t.Errorf("info published: %s", path)
		}
	}
	// an instance without its own limits keeps kongkow's
	g := newFakeAPI(t, map[string]string{
		"/api/v1/accounts/verify_credentials": `{"acct":"me"}`,
		"/api/v2/instance":                    `{}`,
	})
	got, err := AccountInfo(t.Context(), &store.Channel{Provider: store.Mastodon, Server: g.srv.URL, Credential: "credential:m"}, resolve)
	if err != nil || got.TextLimit != mastodonLimit || got.Images != maxImages || got.ImageBytes != mastodonImageSize ||
		got.PublishTextLimit != 500 || got.PublishImages != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := AccountInfo(t.Context(), &store.Channel{Provider: store.File, Dir: "/tmp"}, resolve); err == nil {
		t.Error("a folder has no account")
	}
}
