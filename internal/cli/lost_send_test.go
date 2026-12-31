package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// tootServer stands in for a Mastodon server and counts its posts. It
// keeps an Idempotency-Key for an hour, as Mastodon does: a repeat within
// it answers the first post.
type tootServer struct {
	mu    sync.Mutex
	next  []string // how the next sends end; none left: posted
	posts []tootPost
	keys  []string // the key of every send
}

type tootPost struct {
	key, text string
	at        time.Time
}

// How a send to tootServer ends besides posted.
const (
	lostLive = "posted, the answer lost"
	lostGone = "not posted, the answer lost"
	slowed   = "429"
	denied   = "401"
)

func (s *tootServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.URL.Path == "/api/v1/accounts/verify_credentials":
		_, _ = w.Write([]byte(`{"id":"42","acct":"me"}`))
	case r.URL.Path == "/api/v1/accounts/42/statuses":
		page := []map[string]any{}
		if r.URL.Query().Get("max_id") == "" {
			for i, p := range slices.Backward(s.posts) {
				page = append(page, map[string]any{"id": fmt.Sprint(100 + i), "created_at": p.at.UTC().Format(time.RFC3339Nano),
					"content": "<p>" + strings.ReplaceAll(html.EscapeString(p.text), "\n", "<br>") + "</p>"})
			}
		}
		_ = json.NewEncoder(w).Encode(page)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/statuses":
		var in struct {
			Status string `json:"status"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.send(w, r.Header.Get("Idempotency-Key"), in.Status)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *tootServer) send(w http.ResponseWriter, key, text string) {
	s.keys = append(s.keys, key)
	end := ""
	if len(s.next) > 0 {
		end, s.next = s.next[0], s.next[1:]
	}
	switch end {
	case lostGone:
		panic(http.ErrAbortHandler)
	case slowed:
		w.Header().Set("Retry-After", "37")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case denied:
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	i := slices.IndexFunc(s.posts, func(p tootPost) bool { return p.key == key && time.Since(p.at) < time.Hour })
	if i < 0 {
		s.posts, i = append(s.posts, tootPost{key, text, time.Now()}), len(s.posts)
	}
	if end == lostLive {
		panic(http.ErrAbortHandler)
	}
	_, _ = fmt.Fprintf(w, `{"id":"%d"}`, 100+i)
}

// pass lets d go by: the posts and the times Kongkow keeps get older.
func (s *tootServer) pass(t *testing.T, d time.Duration) {
	t.Helper()
	s.mu.Lock()
	for i := range s.posts {
		s.posts[i].at = s.posts[i].at.Add(-d)
	}
	s.mu.Unlock()
	if err := store.Update(func(st *store.State) error {
		for _, it := range st.Items {
			for i := range it.Parts {
				p := &it.Parts[i]
				for _, at := range []*time.Time{&p.TriedAt, &p.FirstTriedAt, &p.HandleAt, &p.WaitUntil} {
					if !at.IsZero() {
						*at = at.Add(-d)
					}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (s *tootServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.posts)
}

// sentKeys is the key of every send so far.
func (s *tootServer) sentKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.keys)
}

// tootHome makes the post n1 and the Mastodon channel toot on s, with the
// real send and the real check.
func tootHome(t *testing.T, s http.Handler) {
	t.Helper()
	setupJobs(t)
	setCred(t, "m", "MASTODON-TOKEN-123", store.Mastodon, "https://social.example")
	run(t, 0, "channel", "mastodon", "add", "toot", "--server", "https://social.example", "--credential", "m")
	srv := httptest.NewTLSServer(s)
	t.Cleanup(srv.Close)
	services(t, srv, srv.Listener.Addr().String(), 5*time.Second)
	checkSend = func(ctx context.Context, c *store.Channel, content dest.Content, p store.Part) (*dest.Checked, error) {
		return dest.Check(ctx, c, content, p, vault.ResolveFor)
	}
}

// openPart is the part of the newest item on toot that is not sent.
func openPart(t *testing.T) (*store.Item, store.Part) {
	t.Helper()
	it := newestFailed(mustLoad(t), "n1", "toot", func(*store.Item) bool { return true })
	if it == nil || lastPart(it) == nil {
		t.Fatalf("no failed item: %+v", itemOn(t, "toot"))
	}
	return it, *lastPart(it)
}

func mustLoad(t *testing.T) *store.State {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// A send loses its answer, its repeat under the same key is refused, and
// a later send goes out: there is one post, whether the first one was
// live or not, within the hour the key is kept and after it. In between
// nothing but a person's command sends.
func TestARefusedRepeatOfALostSendPostsOnce(t *testing.T) {
	for _, first := range []string{lostLive, lostGone} {
		for _, repeat := range []string{slowed, denied} {
			for _, how := range []string{"resume", "publish", "chain"} {
				for _, wait := range []time.Duration{5 * time.Minute, 70 * time.Minute} {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", first, repeat, how, wait), func(t *testing.T) {
						s := &tootServer{next: []string{first, repeat}}
						tootHome(t, s)
						publish := []string{"post", "publish", "n1", "--to", "toot"}
						resume := append(slices.Clone(publish), "--resume")
						start, again, want := publish, resume, 1
						switch how {
						case "publish":
							again = publish
						case "chain":
							run(t, 0, "post", "edit", "n1", "--body", "one\n***\ntwo")
							start, want = append(slices.Clone(publish), "--thread", "--break", "***"), 2
							s.next = append([]string{""}, s.next...)
						}
						if code, text := runAll(t, start...); code == 0 {
							t.Fatalf("the lost send: %s", text)
						}
						if _, p := openPart(t); p.Status != store.PartUnknown {
							t.Fatalf("after the lost send: %+v", p)
						}
						env := runJSON(t, out.ExitRemote, again...)
						if e := errOf(env); repeat == slowed && (e["code"] != "QUOTA_REACHED" || e["wait_until"] == nil || !strings.Contains(e["message"].(string), "may be live")) {
							t.Fatalf("the slow-down: %v", e)
						}
						it, p := openPart(t)
						if it.Status != store.Failed || p.Status != store.PartUnknown || !p.WaitUntil.IsZero() {
							t.Fatalf("after the refused repeat: item %s, part %+v", it.Status, p)
						}
						s.pass(t, wait)
						sends := len(s.sentKeys())
						run(t, 0, "schedule", "start", "--once")
						run(t, out.ExitPolicy, "schedule", "retry", it.ID)
						if len(s.sentKeys()) != sends {
							t.Fatal("something was sent without a check")
						}
						run(t, 0, resume...)
						if n := s.count(); n != want {
							t.Fatalf("%d posts, want %d; keys %v", n, want, s.sentKeys())
						}
						if got := statusOf(t, it.ID); got != store.Done {
							t.Fatalf("item is %s", got)
						}
					})
				}
			}
		}
	}
}

// A lookup that found nothing settles the lost send: a slow-down after it
// waits as any other does, and the scheduler sends it with a new key.
func TestASlowDownAfterALookupWaits(t *testing.T) {
	s := &tootServer{next: []string{lostGone, slowed}}
	tootHome(t, s)
	if code, text := runAll(t, "post", "publish", "n1", "--to", "toot"); code == 0 {
		t.Fatalf("the lost send: %s", text)
	}
	s.pass(t, 70*time.Minute)
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot", "--resume")
	it := itemOn(t, "toot")
	if it.Status != store.Waiting || it.Parts[0].Status != store.PartWaiting {
		t.Fatalf("item %s, part %+v", it.Status, it.Parts[0])
	}
	s.pass(t, time.Minute)
	run(t, 0, "schedule", "start", "--once")
	keys := s.sentKeys()
	if s.count() != 1 || statusOf(t, it.ID) != store.Done || len(keys) != 3 || keys[2] == keys[1] {
		t.Fatalf("%d posts, item %s, keys %v", s.count(), statusOf(t, it.ID), keys)
	}
}

// A resume whose item another run sent since, and left with a lost
// answer, sends nothing: it did not check that send.
func TestAResumeLeavesASendLostSince(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	id := itemOn(t, "toot").ID
	checkSend = func(context.Context, *store.Channel, dest.Content, store.Part) (*dest.Checked, error) {
		// the other run, while this one checks
		err := store.Update(func(st *store.State) error {
			p := &st.Items[id].Parts[0]
			p.TriedAt = p.TriedAt.Add(time.Second)
			return nil
		})
		return &dest.Checked{Outcome: dest.AbsentByLookup}, err
	}
	env := runJSON(t, out.ExitConflict, "post", "publish", "n1", "--to", "toot", "--resume")
	if it := itemOn(t, "toot"); errorCode(env) != "SCHEDULE_NOT_PENDING" || len(s.sent) != 1 || it.Status != store.Failed {
		t.Fatalf("error %v, %d sends, item %s", env["error"], len(s.sent), it.Status)
	}
}

// The claim of a chain's resume looks at every part: one that was refused
// when the resume read it may have lost its answer since. A part that
// was lost already, and is as it was read, is claimed.
func TestTheResumeClaimLooksAtEveryPart(t *testing.T) {
	setupJobs(t)
	at := time.Now().Add(-time.Hour).UTC()
	read := &store.Item{ID: "sch_1", Post: "n1", Channel: "f1", Status: store.Failed, Parts: []store.Part{
		{N: 1, Status: store.PartUnknown, TriedAt: at}, {N: 2, Status: store.PartFailed, TriedAt: at}}}
	set := func(second store.Part) {
		t.Helper()
		if err := store.Update(func(st *store.State) error {
			it := *read
			it.Parts = []store.Part{read.Parts[0], second}
			st.Items[it.ID] = &it
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(store.Part{N: 2, Status: store.PartUnknown, TriedAt: at.Add(time.Minute)})
	if err := claimResume(read, "", &store.State{}); err == nil || errCode(t, err) != "SCHEDULE_NOT_PENDING" || statusOf(t, read.ID) != store.Failed {
		t.Fatalf("a part lost since: %v, item %s", err, statusOf(t, read.ID))
	}
	set(read.Parts[1])
	if err := claimResume(read, "", &store.State{}); err != nil || statusOf(t, read.ID) != store.Running {
		t.Fatalf("nothing changed: %v, item %s", err, statusOf(t, read.ID))
	}
}
