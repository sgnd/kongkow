package cli

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// 10. The approval digest of a post with no image set per channel is the
// one items approved before such sets existed carry, byte for byte; a set
// for another channel leaves it so.
func TestApprovalDigestWithoutMediaSetsIsUnchanged(t *testing.T) {
	p := &store.Post{Name: "n1", Title: "T", Body: "b", Media: []string{"/fixed/a.png"}, Alt: []string{"A"}}
	c := &store.Channel{Name: "f1", Signature: "-- sig"}
	// the media path is fixed so the digest is too; a missing file hashes
	// as "missing", as before
	const want = "sha256:758160d2f927c72d4d3650b508db0db2f4bb28c729eda7e1479ce47f99ae493f"
	if got := approval(p, c, false, true); got != want {
		t.Fatalf("digest %s", got)
	}
	p.MediaVariants = map[string]store.MediaSet{"f2": {Media: []string{"/fixed/b.png"}}}
	if got := approval(p, c, false, true); got != want {
		t.Fatalf("another channel's set changed the digest: %s", got)
	}
}

// writeImage writes data to a new file name and returns its full path.
func writeImage(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// gifOf is a GIF of n one-pixel frames.
func gifOf(t *testing.T, n int) []byte {
	t.Helper()
	g := &gif.GIF{}
	for range n {
		g.Image = append(g.Image, image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White}))
		g.Delay = append(g.Delay, 0)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pngHeadOf is the head of a PNG of w by h pixels: enough for a size read.
func pngHeadOf(w, h uint32) []byte {
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 0, 0, 0, 0)
	chunk := append([]byte("IHDR"), ihdr...)
	b := append([]byte("\x89PNG\r\n\x1a\n"), binary.BigEndian.AppendUint32(nil, 13)...)
	b = append(b, chunk...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(chunk))
}

// storeMedia gives post the images paths as the store holds them, with no
// check: as a version that did not look at the type kept them.
func storeMedia(t *testing.T, post string, paths ...string) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		s.Posts[post].Media = paths
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// --media takes an image by its content, whatever its name, on create and
// edit and for one channel; any other file is refused with its name, its
// type and the types that go, and nothing is stored.
func TestMediaMustBeAnImage(t *testing.T) {
	setupJobs(t)
	data := writeImage(t, "data.json", []byte(`{"a":1}`))
	faked := writeImage(t, "faked.png", []byte("not an image"))
	empty := writeImage(t, "empty.png", nil)
	for _, file := range []string{data, faked, empty} {
		for _, args := range [][]string{
			{"post", "create", "img", "--body", "x", "--media", file},
			{"post", "edit", "n1", "--media", file},
			{"post", "edit", "n1", "--for", "f1", "--media", file},
		} {
			e := errOf(runJSON(t, out.ExitUsage, args...))
			msg, _ := e["message"].(string)
			hint, _ := e["hint"].(string)
			if e["code"] != "USAGE" || !strings.Contains(msg, filepath.Base(file)) || !strings.Contains(msg, "JPEG, PNG, GIF or WebP") || !strings.Contains(hint, "give an image file") {
				t.Errorf("%v: %v", args, e)
			}
		}
	}
	run(t, out.ExitNotFound, "post", "show", "img")
	if p := mustLoad(t).Posts["n1"]; len(p.Media) != 0 || p.MediaVariants != nil {
		t.Fatalf("a refused file was stored: %+v", p)
	}
	for i, img := range [][]byte{pngFile(t), jpegFile(t, 10, 10), gifOf(t, 1), []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")} {
		run(t, 0, "post", "create", fmt.Sprintf("ok%d", i), "--media", writeImage(t, "image.dat", img))
	}
}

// A post saved with another file, before the type was checked, still shows
// and can be edited; --media replaces or removes the file.
func TestAStoredFileThatIsNoImageCanBeChanged(t *testing.T) {
	setupJobs(t)
	txt := writeImage(t, "notes.txt", []byte("not an image"))
	storeMedia(t, "n1", txt)
	if got := dataOf(t, 0, "post", "show", "n1"); !strings.Contains(got, "notes.txt") {
		t.Fatalf("show: %s", got)
	}
	run(t, 0, "post", "edit", "n1", "--title", "T")
	run(t, 0, "post", "edit", "n1", "--alt", "words")
	if p := mustLoad(t).Posts["n1"]; !slices.Equal(p.Media, []string{txt}) || p.Title != "T" {
		t.Fatalf("after an edit: %+v", p)
	}
	img := writeImage(t, "a.png", pngFile(t))
	run(t, 0, "post", "edit", "n1", "--media", img)
	if p := mustLoad(t).Posts["n1"]; !slices.Equal(p.Media, []string{img}) {
		t.Fatalf("not replaced: %+v", p)
	}
	storeMedia(t, "n1", txt)
	run(t, 0, "post", "edit", "n1", "--media", "")
	if p := mustLoad(t).Posts["n1"]; len(p.Media) != 0 {
		t.Fatalf("not removed: %+v", p)
	}
}

func setsOf(t *testing.T, post string) map[string]store.MediaSet {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Posts[post].MediaVariants
}

// 1 and 3. --for --media stores the channel's set with its alt texts,
// post show prints it, --alt alone changes its alt texts, --media ”
// clears it, and a clear with no set is unchanged. Text and images go in
// one write.
func TestMediaSetEditShowClear(t *testing.T) {
	setupJobs(t)
	img := writeImage(t, "a.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", img, "--alt", "A")
	if s := setsOf(t, "n1"); !slices.Equal(s["f1"].Media, []string{img}) || !slices.Equal(s["f1"].Alt, []string{"A"}) {
		t.Fatalf("stored %+v", s)
	}
	if got := dataOf(t, 0, "post", "show", "n1"); !strings.Contains(got, `"media_variants":{"f1":{"alt":["A"],"media":["`) {
		t.Fatalf("json: %s", got)
	}
	st, _ := store.Load()
	text := textOf(postView{Post: st.Posts["n1"]})
	if !strings.Contains(text, "images for f1:") || !strings.Contains(text, "a.jpg") {
		t.Fatalf("text: %s", text)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--alt", "B")
	if s := setsOf(t, "n1"); !slices.Equal(s["f1"].Alt, []string{"B"}) || !slices.Equal(s["f1"].Media, []string{img}) {
		t.Fatalf("alt only: %+v", s)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", "")
	if s := setsOf(t, "n1"); s != nil {
		t.Fatalf("clear left %+v", s)
	}
	env := runJSON(t, 0, "post", "edit", "n1", "--for", "f1", "--media", "")
	if d, _ := env["data"].(map[string]any); d["action"] != "unchanged" {
		t.Fatalf("second clear: %v", env)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--body", "T", "--media", img)
	st, _ = store.Load()
	if p := st.Posts["n1"]; p.Variants["f1"] != "T" || !slices.Equal(p.MediaVariants["f1"].Media, []string{img}) || p.Body != "hi" || len(p.Media) != 0 {
		t.Fatalf("one write: %+v", p)
	}
}

// 2 and 17. The refusals of --for with images: each is USAGE (an unknown
// channel CHANNEL_NOT_FOUND), and nothing is stored.
func TestMediaSetRefused(t *testing.T) {
	setupJobs(t)
	img := writeImage(t, "a.jpg", jpegFile(t, 10, 10))
	for _, args := range [][]string{
		{"--for", "f1", "--alt", "A"},
		{"--for", "f1", "--media", img, "--title", "t"},
		{"--for", "f1", "--media", img, "--tags", "a"},
		{"--for", "f1", "--media", img, "--group", "g"},
		{"--for", "f1", "--media", img, "--alt", "A", "--alt", "B"},
		{"--for", "f1", "--media", filepath.Join(t.TempDir(), "missing.jpg")},
		{"--for", "f1", "--media", img, "--alt", "a\x1bb"},
		{"--for", "f1", "--no-media", "--media", img},
		{"--for", "f1", "--no-media", "--alt", "A"},
		{"--no-media"},
	} {
		run(t, out.ExitUsage, append([]string{"post", "edit", "n1"}, args...)...)
	}
	if s := setsOf(t, "n1"); s != nil {
		t.Fatalf("a refused edit stored %+v", s)
	}
	env := runJSON(t, out.ExitNotFound, "post", "edit", "n1", "--for", "nope", "--media", img)
	if errorCode(env) != "CHANNEL_NOT_FOUND" {
		t.Fatalf("%v", env["error"])
	}
}

// 4 and 14. A channel with its own set gets only that set and its alt
// texts; one without gets the post's; a folder lists the paths it gets in
// the text.
func TestMediaSetFallbackPerChannel(t *testing.T) {
	outDir := setupJobs(t)
	other := t.TempDir()
	run(t, 0, "channel", "file", "add", "f2", "--dir", other)
	postImg := writeImage(t, "post.jpg", jpegFile(t, 10, 10))
	ownImg := writeImage(t, "own.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--media", postImg, "--alt", "post alt")
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", ownImg, "--alt", "own alt")
	st, _ := store.Load()
	p := st.Posts["n1"]
	if c := contentFor(p, st.Channels["f1"], false); !slices.Equal(c.Media, []string{ownImg}) || !slices.Equal(c.Alt, []string{"own alt"}) {
		t.Fatalf("f1 gets %v %v", c.Media, c.Alt)
	}
	if c := contentFor(p, st.Channels["f2"], false); !slices.Equal(c.Media, []string{postImg}) || !slices.Equal(c.Alt, []string{"post alt"}) {
		t.Fatalf("f2 gets %v %v", c.Media, c.Alt)
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1,f2")
	if got := onlyFile(t, outDir); !strings.Contains(got, ownImg) || strings.Contains(got, postImg) {
		t.Fatalf("f1 wrote %q", got)
	}
	if got := onlyFile(t, other); !strings.Contains(got, postImg) || strings.Contains(got, ownImg) {
		t.Fatalf("f2 wrote %q", got)
	}
}

// 5. Per network, the channel's own set breaks one limit while the post's
// set fits: MEDIA_NOT_ALLOWED that names the channel, with the hint for
// the channel's set.
func TestMediaSetLimitsPerNetwork(t *testing.T) {
	fits := writeImage(t, "fits.jpg", jpegFile(t, 100, 100))
	five := []string{fits, fits, fits, fits, fits}
	big := writeImage(t, "big.png", append(pngFile(t), make([]byte, 1_000_001)...))
	gifImg := writeImage(t, "a.gif", gifOf(t, 1))
	pngImg := writeImage(t, "a.png", pngFile(t))
	wide := writeImage(t, "wide.jpg", jpegFile(t, 2000, 800))
	webp := writeImage(t, "a.webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "))
	pixels := writeImage(t, "many.png", pngHeadOf(36_152_320/2, 2))
	frames := writeImage(t, "many.gif", gifOf(t, 251))
	for _, tc := range []struct {
		provider string
		set      store.MediaSet
	}{
		{store.Mastodon, store.MediaSet{Media: five}},
		{store.Bluesky, store.MediaSet{Media: []string{big}}},
		{store.Threads, store.MediaSet{Media: []string{gifImg}}},
		{store.Instagram, store.MediaSet{Media: []string{pngImg}}},
		{store.Instagram, store.MediaSet{Media: []string{wide}}},
		{store.Instagram, store.MediaSet{Media: []string{fits}, Alt: []string{strings.Repeat("a", 1001)}}},
		{store.Instagram, store.MediaSet{}},
		{store.Facebook, store.MediaSet{Media: []string{webp}}},
		{store.LinkedIn, store.MediaSet{Media: []string{pixels}}},
		{store.LinkedIn, store.MediaSet{Media: []string{frames}}},
	} {
		c := &store.Channel{Name: "ch", Provider: tc.provider}
		p := &store.Post{Name: "n1", Body: "hi", Media: []string{fits}}
		if err := checkMedia(c, p, contentFor(p, c, false)); err != nil {
			t.Fatalf("%s: the post's set: %v", tc.provider, err)
		}
		p.MediaVariants = map[string]store.MediaSet{"ch": tc.set}
		err := checkMedia(c, p, contentFor(p, c, false))
		e, ok := err.(*out.Error)
		if !ok || e.Code != "MEDIA_NOT_ALLOWED" || !strings.Contains(e.Error(), "channel ch ("+tc.provider+")") ||
			!strings.Contains(e.Hint, "--for CHANNEL --media") {
			t.Fatalf("%s %v: %v", tc.provider, tc.set, err)
		}
	}
}

// 5, through the command: one failing channel stops the command, it is
// named, and nothing goes out to any channel.
func TestMediaSetFailingChannelStopsAll(t *testing.T) {
	outDir := setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	big := writeImage(t, "big.png", append(pngFile(t), make([]byte, 1_000_001)...))
	run(t, 0, "post", "edit", "n1", "--for", "bs", "--media", big)
	stubPublish(t, func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) {
		t.Fatal("sent")
		return nil, nil
	})
	env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "f1,bs")
	if errorCode(env) != "MEDIA_NOT_ALLOWED" || !strings.Contains(errOf(env)["message"].(string), "channel bs (bluesky)") {
		t.Fatalf("%v", env["error"])
	}
	if errOf(env)["hint"] != "change the images for this channel with `kongkow post edit NAME --for CHANNEL --media a.jpg,b.jpg`" {
		t.Fatalf("hint %v", errOf(env)["hint"])
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
}

// 6, 7 and 17. Instagram: the post's set breaks its ratio but the
// channel's own set fits, so the publish goes to both channels; an own set
// with no post set sends; neither is MEDIA_NOT_ALLOWED, and so is a
// --no-media set.
func TestMediaSetInstagram(t *testing.T) {
	instagramHome(t)
	stubQuota(t, 0, 100)
	var got []dest.Content
	stubPublish(t, func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		got = append(got, content)
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: "https://www.instagram.com/p/x/"}, nil
	})
	wide := writeImage(t, "wide.jpg", jpegFile(t, 2000, 800))
	square := writeImage(t, "square.jpg", jpegFile(t, 100, 100))
	run(t, 0, "post", "edit", "n1", "--media", wide)
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "ig")
	run(t, 0, "post", "edit", "n1", "--for", "ig", "--media", square)
	run(t, 0, "post", "publish", "n1", "--to", "ig,f1")
	if len(got) != 2 || !slices.Equal(got[0].Media, []string{square}) || !slices.Equal(got[1].Media, []string{wide}) {
		t.Fatalf("sent %+v", got)
	}
	run(t, 0, "post", "edit", "n1", "--media", "")
	run(t, 0, "post", "publish", "n1", "--to", "ig")
	run(t, 0, "post", "edit", "n1", "--for", "ig", "--media", "")
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "ig"); errorCode(env) != "MEDIA_NOT_ALLOWED" {
		t.Fatalf("neither: %v", env["error"])
	}
	run(t, 0, "post", "edit", "n1", "--media", square)
	run(t, 0, "post", "edit", "n1", "--for", "ig", "--no-media")
	if env := runJSON(t, out.ExitUsage, "post", "publish", "n1", "--to", "ig"); errorCode(env) != "MEDIA_NOT_ALLOWED" {
		t.Fatalf("--no-media: %v", env["error"])
	}
	if len(got) != 3 {
		t.Fatalf("%d sends", len(got))
	}
}

// 8. A chain gets the channel's own set: the content its first part
// carries images from.
func TestMediaSetOnAChain(t *testing.T) {
	stub := chainHome(t, 20)
	img := writeImage(t, "a.png", pngFile(t))
	run(t, 0, "post", "edit", "essay", "--for", "toot", "--media", img)
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--thread")
	if len(stub.calls) != 1 || !slices.Equal(stub.calls[0].media, []string{img}) {
		t.Fatalf("calls %+v", stub.calls)
	}
}

// 9. A person's yes covers the protected channel's own set and its files:
// a changed file holds the item; a set for another channel does not.
func TestMediaSetChangedAfterTheYesIsHeld(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", t.TempDir())
	run(t, 0, "channel", "file", "edit", "f1", "--protected", "--yes")
	img := writeImage(t, "a.png", append(pngFile(t), "the picture the person saw"...))
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", img)
	at := time.Now().Add(time.Hour).Format(time.RFC3339)
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--media", img)
	makeDue(t)
	if err := os.WriteFile(img, []byte("another picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "schedule", "start", "--once")
	if it := onlyItem(t); it.Status != store.Failed || !strings.Contains(it.Result, "images for channel f1") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", at, "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--media", "")
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	if got := onlyFile(t, outDir); !strings.Contains(got, img) {
		t.Fatalf("after another channel's change: %q", got)
	}
}

// 17. --no-media: a present empty set, a digest apart from no set and
// from the post's set; that channel sends no images while another gets
// the post's; a protected item approved before it is held; --media ”
// clears it.
func TestNoMedia(t *testing.T) {
	outDir := setupJobs(t)
	other := t.TempDir()
	run(t, 0, "channel", "file", "add", "f2", "--dir", other)
	img := writeImage(t, "a.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--media", img)
	st, _ := store.Load()
	bare := approval(st.Posts["n1"], st.Channels["f1"], false, false)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--no-media")
	if got := dataOf(t, 0, "post", "show", "n1"); !strings.Contains(got, `"media_variants":{"f1":{}}`) {
		t.Fatalf("json: %s", got)
	}
	st, _ = store.Load()
	p := st.Posts["n1"]
	none := approval(p, st.Channels["f1"], false, false)
	p.MediaVariants["f1"] = store.MediaSet{Media: []string{img}}
	same := approval(p, st.Channels["f1"], false, false)
	if none == bare || none == same || same == bare {
		t.Fatalf("digests: no set %s, --no-media %s, the post's set as its own %s", bare, none, same)
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1,f2")
	if got := onlyFile(t, outDir); strings.Contains(got, img) {
		t.Fatalf("f1 wrote %q", got)
	}
	if got := onlyFile(t, other); !strings.Contains(got, img) {
		t.Fatalf("f2 wrote %q", got)
	}
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", "")
	if s := setsOf(t, "n1"); s != nil {
		t.Fatalf("clear left %+v", s)
	}
	run(t, 0, "channel", "file", "edit", "f2", "--protected", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "f2", "--at", time.Now().Add(time.Hour).Format(time.RFC3339), "--yes")
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--no-media")
	makeDue(t)
	run(t, 1, "schedule", "start", "--once")
	st, _ = store.Load()
	for _, it := range st.Items {
		if it.Channel == "f2" && it.Status == store.Failed && strings.Contains(it.Result, "images for channel f2") {
			return
		}
	}
	t.Fatalf("the item approved before --no-media was not held: %+v", st.Items)
}

// 11. A send whose answer was lost, then the channel's set changes:
// --resume stops at CONFIRM_REQUIRED and sends nothing.
func TestMediaSetChangedAfterALostSend(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	img := writeImage(t, "a.png", pngFile(t))
	run(t, 0, "post", "edit", "n1", "--for", "toot", "--media", img)
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot", "--resume"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("%v", env["error"])
	}
	if len(s.sent) != 1 {
		t.Fatalf("%d sends", len(s.sent))
	}
}

// 12. A set edited after scheduling to break the network's limit fails
// the item with MEDIA_NOT_ALLOWED before any send. A waiting item whose
// set changed is refused by schedule retry before any send: the set is
// part of what was sent, so the post changed since the wait.
func TestMediaSetCheckedBySchedulerAndRetry(t *testing.T) {
	s := slowHome(t)
	run(t, 0, "post", "publish", "n1", "--to", "toot", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	txt := writeImage(t, "notes.txt", []byte("not an image"))
	if err := store.Update(func(st *store.State) error {
		st.Posts["n1"].MediaVariants = map[string]store.MediaSet{"toot": {Media: []string{txt}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	makeDue(t)
	run(t, 1, "schedule", "start", "--once")
	if it := itemOn(t, "toot"); it.Status != store.Failed || !strings.Contains(it.Result, "MEDIA_NOT_ALLOWED") || !strings.Contains(it.Result, "channel toot") {
		t.Fatalf("status %q, result %q", it.Status, it.Result)
	}
	if len(s.sent) != 0 {
		t.Fatalf("%d sends", len(s.sent))
	}
	run(t, 0, "post", "edit", "n1", "--for", "toot", "--media", "")
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot")
	id := itemOn(t, "toot").ID
	passWait(t, id)
	run(t, 0, "post", "edit", "n1", "--for", "toot", "--media", writeImage(t, "a.png", pngFile(t)))
	if env := runJSON(t, out.ExitPolicy, "schedule", "retry", id); errorCode(env) != "CONFIRM_REQUIRED" || len(s.sent) != 1 {
		t.Fatalf("%v, %d sends", env["error"], len(s.sent))
	}
}

// 13. A channel rename moves its set; a remove drops it.
func TestMediaSetFollowsTheChannel(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", outDir)
	img := writeImage(t, "a.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", img)
	run(t, 0, "post", "edit", "n1", "--for", "f2", "--no-media")
	run(t, 0, "channel", "file", "rename", "f1", "g1")
	run(t, 0, "channel", "file", "remove", "f2")
	if s := setsOf(t, "n1"); len(s) != 1 || !slices.Equal(s["g1"].Media, []string{img}) {
		t.Fatalf("after rename and remove: %+v", s)
	}
	run(t, 0, "channel", "file", "remove", "g1")
	if s := setsOf(t, "n1"); s != nil {
		t.Fatalf("after the last remove: %+v", s)
	}
}

// 15. The Threads image check is given the channel's own set, not the
// post's.
func TestMediaSetThreadsDryRun(t *testing.T) {
	threadsHome(t)
	stubQuota(t, 0, 250)
	postImg := writeImage(t, "post.jpg", jpegFile(t, 10, 10))
	ownImg := writeImage(t, "own.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--media", postImg)
	run(t, 0, "post", "edit", "n1", "--for", "th", "--media", ownImg)
	var got []string
	old := threadsPlan
	threadsPlan = func(_ context.Context, _ *store.Channel, content dest.Content) (string, error) {
		got = content.Media
		return "", nil
	}
	t.Cleanup(func() { threadsPlan = old })
	run(t, 0, "post", "publish", "n1", "--to", "th", "--dry-run")
	if !slices.Equal(got, []string{ownImg}) {
		t.Fatalf("checked %v", got)
	}
}

// 16. A dry run says which set each channel gets, and sends nothing.
func TestMediaSetDryRun(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", outDir)
	postImg := writeImage(t, "post.jpg", jpegFile(t, 10, 10))
	ownImg := writeImage(t, "own.jpg", jpegFile(t, 10, 10))
	run(t, 0, "post", "edit", "n1", "--media", postImg)
	run(t, 0, "post", "edit", "n1", "--for", "f1", "--media", ownImg)
	got := dataOf(t, 0, "post", "publish", "n1", "--to", "f1,f2", "--dry-run")
	// paths as JSON writes them (Windows paths have escaped backslashes)
	jq := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	if !strings.Contains(got, `"media":[`+jq(ownImg)+`],"media_from":"channel"`) || !strings.Contains(got, `"media":[`+jq(postImg)+`],"media_from":"post"`) {
		t.Fatalf("json: %s", got)
	}
	text := textOf(publishResult{Post: "n1", Results: []publishRow{{Channel: "f1", Status: "would_publish", Media: []string{ownImg}, MediaFrom: "channel"}}})
	// a long path is shortened in the text (Windows temp paths are long), so check the parts that hold
	if !strings.Contains(text, "images: ") || !strings.Contains(text, "own.jpg") || !strings.Contains(text, "(own set for f1)") {
		t.Fatalf("text: %s", text)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("%d files written", len(ents))
	}
}

// The LinkedIn call budget counts the images the channel really gets: its
// own set, an empty --no-media set, or the post's images.
func TestLinkedInCostCountsTheChannelsSet(t *testing.T) {
	c := &store.Channel{Name: "li", Provider: store.LinkedIn, Member: "m"}
	p := &store.Post{Media: []string{"a.jpg"}}
	if got := linkedinItemCost(p, c); got != 3 {
		t.Fatalf("post's 1 image: %d calls, want 3", got)
	}
	p.MediaVariants = map[string]store.MediaSet{"li": {Media: []string{"a.jpg", "b.jpg", "c.jpg", "d.jpg"}}}
	if got := linkedinItemCost(p, c); got != 9 {
		t.Fatalf("own set of 4: %d calls, want 9", got)
	}
	p.MediaVariants = map[string]store.MediaSet{"li": {}}
	if got := linkedinItemCost(p, c); got != 1 {
		t.Fatalf("--no-media: %d calls, want 1", got)
	}
	p.MediaVariants = map[string]store.MediaSet{"other": {Media: []string{"x.jpg", "y.jpg"}}}
	if got := linkedinItemCost(p, c); got != 3 {
		t.Fatalf("another channel's set: %d calls, want 3", got)
	}
}
