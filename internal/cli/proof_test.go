package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

func TestApplyResultKeepsTheLiveURL(t *testing.T) {
	j := &store.Item{ID: "j1", Status: store.Running}
	applyResult(j, &dest.Result{Detail: "posted https://m.example/@me/1", URL: "https://m.example/@me/1"}, nil, time.Unix(100, 0))
	if j.Status != store.Done || j.URL != "https://m.example/@me/1" || j.Result != "posted https://m.example/@me/1" {
		t.Errorf("done job: %+v", j)
	}

	f := &store.Item{ID: "j2", Status: store.Running, URL: "stale"}
	applyResult(f, nil, errors.New("mastodon: 401"), time.Unix(100, 0))
	if f.Status != store.Failed || f.URL != "" || f.Result != "mastodon: 401" {
		t.Errorf("failed job: %+v", f)
	}

	p := &store.Item{ID: "j3"}
	applyResult(p, &dest.Result{Path: "/out/a.md", Detail: "wrote file"}, nil, time.Unix(100, 0))
	if p.Result != "/out/a.md" || p.URL != "" {
		t.Errorf("file job: %+v", p)
	}
}

func TestScheduleTextShowsURLAndFailure(t *testing.T) {
	r := itemListResult{Items: []*store.Item{
		{ID: "a", Post: "p", Channel: "m", At: time.Now(), Status: store.Done, URL: "https://m.example/@me/1"},
		{ID: "b", Post: "p", Channel: "m", At: time.Now(), Status: store.Failed, Result: "mastodon: 401"},
		{ID: "c", Post: "p", Channel: "f", At: time.Now(), Status: store.Done, Result: "/out/a.md"},
	}}
	got := textOf(r)
	for _, want := range []string{"https://m.example/@me/1", "mastodon: 401", "/out/a.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("schedule list text lacks %q:\n%s", want, got)
		}
	}
}

func TestScheduleTextDropsControlCharactersFromRemoteText(t *testing.T) {
	r := itemListResult{Items: []*store.Item{{ID: "a", Post: "p", Channel: "m", At: time.Now(), Status: store.Done, URL: "https://x.example/\x1b[2Jhi"}}}
	if strings.Contains(textOf(r), "\x1b") {
		t.Error("a control character from a server reached the terminal")
	}
}

func TestPublishTextShowsTheProof(t *testing.T) {
	got := textOf(publishResult{Post: "p", Results: []publishRow{
		{Channel: "m", Status: store.Done, URL: "https://m.example/@me/1"},
		{Channel: "f", Status: store.Done, Path: "/x/a.md"},
		{Channel: "t", Status: store.Failed, Error: "telegram: chat not found"},
	}})
	for _, want := range []string{"https://m.example/@me/1", "/x/a.md", "chat not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("publish text lacks %q:\n%s", want, got)
		}
	}
}

// Issue #62: a private Telegram chat has no public link, so the message
// number is the proof, in text output as in JSON.
func TestPublishTextShowsTheTelegramMessageNumber(t *testing.T) {
	got := textOf(publishResult{Post: "p", Results: []publishRow{
		{Channel: "private", Provider: "telegram", Status: store.Done, Detail: "sent message 42"},
		{Channel: "public", Provider: "telegram", Status: store.Done, URL: "https://t.me/pub/7", Detail: "sent message 7"},
	}})
	if !strings.Contains(got, "sent message 42") {
		t.Errorf("private chat: the message number is missing:\n%s", got)
	}
	if !strings.Contains(got, "https://t.me/pub/7") || strings.Contains(got, "sent message 7") {
		t.Errorf("public chat: want the link alone:\n%s", got)
	}
}

// Issue #48: info shows the server's limits and says plainly what publish
// checks, which is kongkow's own 500 characters and 4 images.
func TestInfoTextSaysWhatPublishChecks(t *testing.T) {
	got := textOf(infoResult{"m", store.Mastodon, &dest.Info{Account: "@me", TextLimit: 1000, Images: 6, ImageBytes: 2000000,
		PublishTextLimit: 500, PublishImages: 4, PublishImageBytes: 16 << 20}})
	for _, want := range []string{"text: at most 1000 characters", "publish checks: at most 500 characters, 4 images of 16777216 bytes each"} {
		if !strings.Contains(got, want) {
			t.Errorf("info text lacks %q:\n%s", want, got)
		}
	}
	tg := textOf(infoResult{"t", store.Telegram, &dest.Info{Account: "@bot", TextLimit: 4096}})
	if !strings.Contains(tg, "publish checks: no limit; the network refuses what it does not take") {
		t.Errorf("telegram info text:\n%s", tg)
	}
}
