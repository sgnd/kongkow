package dest

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

func TestCommentsArgsEdges(t *testing.T) {
	week := 7 * 24 * time.Hour
	cases := []struct {
		name         string
		p            string
		since        time.Duration
		posts, limit int
		post, cursor string
		ok           bool
	}{
		{"fewest", store.Mastodon, CommentsMinSince, 1, 1, "", "", true},
		{"most", store.Mastodon, CommentsMaxSince, CommentsMaxPosts, CommentsMaxLimit, "", "", true},
		{"one post too many", store.Mastodon, week, CommentsMaxPosts + 1, 50, "", "", false},
		{"one comment too many", store.Mastodon, week, 10, CommentsMaxLimit + 1, "", "", false},
		{"just under an hour", store.Mastodon, CommentsMinSince - time.Second, 10, 50, "", "", false},
		{"just over 30 days", store.Mastodon, CommentsMaxSince + time.Second, 10, 50, "", "", false},
		{"a post", store.Mastodon, week, 10, 50, "501", "", true},
		{"a post and its cursor", store.Mastodon, week, 10, 50, "501", "502", true},
		{"a bad cursor", store.Mastodon, week, 10, 50, "501", "5/2", false},
		{"a bluesky post on mastodon", store.Mastodon, week, 10, 50, ownPostURI, "", false},
		{"a mastodon cursor on bluesky", store.Bluesky, week, 10, 50, ownPostURI, "502", false},
	}
	for _, tc := range cases {
		err := CheckCommentsArgs(tc.p, tc.since, tc.posts, tc.limit, tc.post, tc.cursor)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestNoCommentsSaysWhy(t *testing.T) {
	cases := map[string]string{
		store.Threads:  "threads_read_replies",
		store.LinkedIn: "r_member_social_feed",
		store.Telegram: "a telegram channel has no comments",
		store.File:     "a file channel has no comments",
	}
	for p, want := range cases {
		if err := noComments(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if !HasComments(store.Mastodon) || !HasComments(store.Bluesky) || HasComments(store.Threads) {
		t.Fatal("HasComments")
	}
}

func TestCommentReplyArgsEdges(t *testing.T) {
	cases := []struct {
		name, p, comment, text string
		ok                     bool
	}{
		{"plain", store.Mastodon, "501", "thanks", true},
		{"no comment", store.Mastodon, "", "thanks", false},
		{"a bad comment", store.Mastodon, "5/1", "thanks", false},
		{"a bluesky comment", store.Bluesky, anaReplyURI, "thanks", true},
		{"a mastodon comment on bluesky", store.Bluesky, "501", "thanks", false},
		{"blank text", store.Mastodon, "501", " \n ", false},
		{"a control character", store.Mastodon, "501", "a\u0007b", false},
		{"mastodon's limit", store.Mastodon, "501", strings.Repeat("x", mastodonLimit), true},
		{"over mastodon's limit", store.Mastodon, "501", strings.Repeat("x", mastodonLimit+1), false},
		{"bluesky's limit", store.Bluesky, anaReplyURI, strings.Repeat("x", blueskyLimit), true},
		{"over bluesky's limit", store.Bluesky, anaReplyURI, strings.Repeat("x", blueskyLimit+1), false},
		{"no comments", store.Telegram, "501", "thanks", false},
	}
	for _, tc := range cases {
		err := CheckCommentReplyArgs(tc.p, tc.comment, tc.text)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestReplyItemNamesTheAttempt(t *testing.T) {
	a := ReplyItem("masto", "501", "thanks\r\n")
	if a != "reply:masto:501:"+ReplyDigest("thanks") || len(ReplyDigest("x")) != 32 {
		t.Fatalf("item %q", a)
	}
	if a == ReplyItem("masto", "501", "thank you") {
		t.Fatal("another text, same item")
	}
}

func TestSortCommentsNewestFirst(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cs := []Comment{
		{ID: "a", When: t0},
		{ID: "zero"},
		{ID: "c", When: t0.Add(time.Hour)},
		{ID: "b", When: t0},
		{ID: "d", When: t0.Add(-time.Hour)},
	}
	SortComments(cs)
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "c,b,a,d,zero" {
		t.Fatalf("order %v", ids)
	}
}

func TestReadCommentsPagesOnePost(t *testing.T) {
	n := mastodonNet(t)
	d := mastodonCommentChannel(n)
	week := 7 * 24 * time.Hour
	ids := func(cs *Comments) string {
		var s []string
		for _, c := range cs.Comments {
			s = append(s, c.ID)
		}
		return strings.Join(s, ",")
	}
	got, err := ReadComments(t.Context(), d, secretResolver, week, 10, 2, "500", "")
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "503,502" || got.NextCursor != "502" {
		t.Fatalf("first page %q, next %q", ids(got), got.NextCursor)
	}
	got, err = ReadComments(t.Context(), d, secretResolver, week, 10, 2, "500", "502")
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "501" || got.NextCursor != "" {
		t.Fatalf("second page %q, next %q", ids(got), got.NextCursor)
	}
	got, err = ReadComments(t.Context(), d, secretResolver, week, 10, 3, "500", "")
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "503,502,501" || got.NextCursor != "" {
		t.Fatalf("a whole page %q, next %q", ids(got), got.NextCursor)
	}
	if _, err := ReadComments(t.Context(), d, secretResolver, week, 10, 2, "500", "999"); err == nil {
		t.Fatal("a cursor of no comment read")
	}
	got, err = ReadComments(t.Context(), d, secretResolver, week, 10, 2, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "503,502" || got.NextCursor != "" {
		t.Fatalf("recent posts %q, next %q", ids(got), got.NextCursor)
	}
}

func TestSortCommentsKeepsTiesInOrder(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cs := []Comment{{ID: "1", When: t0, Channel: "a"}, {ID: "1", When: t0, Channel: "b"}, {ID: "1", When: t0, Channel: "c"}}
	SortComments(cs)
	if cs[0].Channel != "a" || cs[1].Channel != "b" || cs[2].Channel != "c" {
		t.Fatalf("order %+v", cs)
	}
}

func TestBlueskyCommentsAtMost100PerPost(t *testing.T) {
	n := newCommentNet(t)
	own := bskyPost(ownPostURI, "did:plc:me", "me.bsky.social", "launch", "", 3*time.Hour)
	var replies []string
	for i := range 101 {
		uri := fmt.Sprintf("at://did:plc:ana/app.bsky.feed.post/3r%c%caaa", 'a'+i/26, 'a'+i%26)
		replies = append(replies, view(bskyPost(uri, "did:plc:ana", "ana.example", "c", ownPostURI, time.Hour), ""))
	}
	n.route = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		switch r.URL.Path {
		case "/xrpc/com.atproto.server.createSession":
			writeJSON(w, `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`)
		case "/xrpc/app.bsky.feed.getPostThread":
			writeJSON(w, `{"thread":`+view(own, `,"replies":[`+strings.Join(replies, ",")+`]`)+`}`)
		default:
			notFound(w)
		}
	}
	got, err := ReadComments(t.Context(), blueskyCommentChannel(), secretResolver, 7*24*time.Hour, 10, 200, ownPostURI, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Comments) != commentsPerPost {
		t.Fatalf("%d comments", len(got.Comments))
	}
}

// replyContext makes the thread of comment 501 hold desc below it.
func replyContext(n *commentNet, desc string) {
	old := n.route
	host := strings.TrimPrefix(n.srv.URL, "https://")
	n.route = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		if r.URL.Path == "/api/v1/statuses/501/context" {
			writeJSON(w, strings.ReplaceAll(`{"ancestors":[`+mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)+`],"descendants":[`+desc+`]}`, "HOST", host))
			return
		}
		old(w, r, body)
	}
}

func TestReplyAfterALostAnswerPerCheck(t *testing.T) {
	tried := time.Now().Add(-30 * time.Minute).UTC()
	cases := []struct {
		name string
		part store.Part
		desc string
		mode ReplyMode
		sent bool
	}{
		{"unclear, resume", store.Part{N: 1, Status: store.PartUnknown}, "", ReplyMode{Resume: true}, false},
		{"unclear, resume and yes", store.Part{N: 1, Status: store.PartUnknown}, "", ReplyMode{Resume: true, Yes: true}, true},
		{"absent by lookup", store.Part{N: 1, Status: store.PartUnknown, TriedAt: tried}, "", ReplyMode{}, false},
		{"absent by lookup, resume", store.Part{N: 1, Status: store.PartUnknown, TriedAt: tried}, "", ReplyMode{Resume: true}, true},
		{"another account's reply with a bad ID, resume", store.Part{N: 1, Status: store.PartUnknown, TriedAt: tried},
			mstatus("x-1", "501", "9", "eve", "<p>thanks</p>", "public", 30*time.Minute), ReplyMode{Resume: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := mastodonNet(t)
			replyContext(n, tc.desc)
			p := tc.part
			got, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "thanks", &p, tc.mode, func() error { return nil })
			if tc.sent != (err == nil) || tc.sent != (n.writes() == 1) {
				t.Fatalf("err %v, %d writes", err, n.writes())
			}
			if tc.sent && got.Status != ReplySent {
				t.Fatalf("reply %+v", got)
			}
			if !tc.sent && codeOf(err) != "CONFIRM_REQUIRED" {
				t.Fatalf("code %q", codeOf(err))
			}
		})
	}
}

func TestSettledWaitOfARead(t *testing.T) {
	waitClock(t, waitT0)
	if _, ok := SettledWait(errors.New("x")); ok {
		t.Fatal("a plain error has a wait")
	}
	w, ok := SettledWait(SlowDown(store.Mastodon, time.Minute))
	if !ok || w.Until.Sub(waitT0) != time.Minute+waitMargin {
		t.Fatalf("wait %+v %v", w, ok)
	}
}
