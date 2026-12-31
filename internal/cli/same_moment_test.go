package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Two runs at the same moment: a stand-in starts the second run while the
// first one checks or sends, so the order is the same every time.

// momentRuns are the commands two runs start, as functions: one can run
// inside another, which a whole command line cannot.
var momentRuns = map[string]func(t *testing.T, post string) error{
	"publish": func(t *testing.T, post string) error {
		st := mustLoad(t)
		_, err := sendNow(t.Context(), st, st.Posts[post], st.Channels["toot"], false, false)
		return err
	},
	"chain": func(t *testing.T, post string) error {
		st := mustLoad(t)
		_, err := sendChainNow(t.Context(), st, st.Posts[post], st.Channels["toot"], false, false, chainChoice{Thread: true})
		return err
	},
	"resume": func(t *testing.T, post string) error {
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		return resumeChain(cmd, post, []string{"toot"})
	},
}

// secondRun runs start once, at the first call of its at.
type secondRun struct {
	start func() error
	ran   bool
	err   error
}

func (r *secondRun) at() {
	if !r.ran {
		r.ran = true
		r.err = r.start()
	}
}

// checkMeets makes every check say that the send is not live, and starts
// second during the first check.
func checkMeets(t *testing.T, second *secondRun) {
	t.Helper()
	old := checkSend
	checkSend = func(context.Context, *store.Channel, dest.Content, store.Part) (*dest.Checked, error) {
		second.at()
		return &dest.Checked{Outcome: dest.AbsentByHandle}, nil
	}
	t.Cleanup(func() { checkSend = old })
}

// oneStopped checks that of the two runs one sent and the other, which
// came late, stopped with a hint.
func oneStopped(t *testing.T, sent, stopped error) {
	t.Helper()
	if sent != nil {
		t.Fatalf("the run that came first: %v", sent)
	}
	if code := errCode(t, stopped); code != "SCHEDULE_NOT_PENDING" {
		t.Fatalf("the run that came second: code %q, %v", code, stopped)
	}
	if hint := toErr(stopped).Hint; !strings.Contains(hint, "kongkow post show") {
		t.Fatalf("hint %q", hint)
	}
}

// A single post whose send lost its answer is sent once more, whichever
// two commands repeat it, and whether the second starts while the first
// checks or while it sends.
func TestTwoRunsOfALostPostSendItOnce(t *testing.T) {
	for _, first := range []string{"publish", "resume"} {
		for _, second := range []string{"publish", "resume"} {
			for _, moment := range []string{"check", "send"} {
				t.Run(first+"/"+second+"/"+moment, func(t *testing.T) {
					s := lostHome(t)
					s.lose = 1
					run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
					other := &secondRun{start: func() error { return momentRuns[second](t, "n1") }}
					if moment == "check" {
						checkMeets(t, other)
					} else {
						stubCheck(t, &dest.Checked{Outcome: dest.AbsentByHandle})
						old := publish
						publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
							other.at()
							return old(ctx, c, content)
						}
						t.Cleanup(func() { publish = old })
					}
					err := momentRuns[first](t, "n1")
					if len(s.sent) != 2 {
						t.Fatalf("%d sends, want the lost one and one more", len(s.sent))
					}
					if moment == "check" {
						oneStopped(t, other.err, err) // the second run was through before the first claimed
					} else {
						oneStopped(t, err, other.err)
					}
					done := 0
					for _, it := range itemsOf(t, "toot") {
						if it.Status == store.Done {
							done++
						}
						if it.Status == store.Running {
							t.Fatalf("item %s is still running", it.ID)
						}
					}
					if done != 1 {
						t.Fatalf("%d items done", done)
					}
				})
			}
		}
	}
}

// The same for a stopped chain: a resume and a new chain, or two of one.
func TestTwoRunsOfAChainSendItOnce(t *testing.T) {
	for _, first := range []string{"chain", "resume"} {
		for _, second := range []string{"chain", "resume"} {
			for _, moment := range []string{"check", "send"} {
				if moment == "check" && first == "chain" {
					continue // a new chain checks nothing
				}
				t.Run(first+"/"+second+"/"+moment, func(t *testing.T) {
					stub := chainHome(t, 40)
					stub.failAt, stub.err = 2, out.Errf(out.ExitTimeout, "TIMEOUT", "", "could not send part 2: TIMEOUT")
					run(t, out.ExitTimeout, "post", "publish", "essay", "--to", "toot", "--thread")
					stub.failAt = 0
					other := &secondRun{start: func() error { return momentRuns[second](t, "essay") }}
					if moment == "check" {
						checkMeets(t, other)
					} else {
						stubCheck(t, &dest.Checked{Outcome: dest.AbsentByHandle})
						old := publishChain
						publishChain = func(ctx context.Context, c *store.Channel, content dest.Content, parts []string, state []store.Part, again map[int]bool, key string, save dest.SaveParts) (*dest.Result, error) {
							other.at()
							return old(ctx, c, content, parts, state, again, key, save)
						}
						t.Cleanup(func() { publishChain = old })
					}
					err := momentRuns[first](t, "essay")
					if len(stub.calls) != 2 {
						t.Fatalf("%d chains went out, want the stopped one and one more", len(stub.calls))
					}
					if moment == "check" {
						oneStopped(t, other.err, err)
					} else {
						oneStopped(t, err, other.err)
					}
				})
			}
		}
	}
}

// The same publish to two channels, started while the first run sends to
// the first one: the second run gets the second channel, and the first run,
// which comes there late, stops though that send has ended. Each channel
// gets the post once. After both, the same publish goes out again with its
// warning.
func TestTwoPublishesToTwoChannelsSendItOnceEach(t *testing.T) {
	for _, how := range []string{"post", "chain"} {
		t.Run(how, func(t *testing.T) {
			var sent []string
			var second map[string]any
			args := []string{"post", "publish", "n1", "--to", "toot,toot2"}
			other := &secondRun{start: func() error {
				second = runJSON(t, out.ExitRemote, args...)
				return nil
			}}
			post := "n1"
			if how == "chain" {
				chainHome(t, 40)
				run(t, 0, "channel", "mastodon", "add", "toot2", "--server", "https://social.example", "--credential", "m")
				post = "essay"
				args = []string{"post", "publish", post, "--to", "toot,toot2", "--thread"}
				old := publishChain
				publishChain = func(ctx context.Context, c *store.Channel, content dest.Content, parts []string, state []store.Part, again map[int]bool, key string, save dest.SaveParts) (*dest.Result, error) {
					sent = append(sent, c.Name)
					other.at()
					return old(ctx, c, content, parts, state, again, key, save)
				}
				t.Cleanup(func() { publishChain = old })
			} else {
				slowHome(t)
				old := publish
				publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
					sent = append(sent, c.Name)
					other.at()
					return old(ctx, c, content)
				}
				t.Cleanup(func() { publish = old })
			}
			first := publishBoth(t, post, how == "chain")
			if strings.Join(sent, ",") != "toot,toot2" {
				t.Fatalf("sent to %v, want each channel once", sent)
			}
			if first["toot"] != nil || errCode(t, first["toot2"]) != "SCHEDULE_NOT_PENDING" {
				t.Fatalf("the first run: %v", first)
			}
			data, _ := second["data"].(map[string]any)
			rows, _ := data["results"].([]any)
			if len(rows) != 2 {
				t.Fatalf("the second run: %v", second)
			}
			a, _ := rows[0].(map[string]any)
			b, _ := rows[1].(map[string]any)
			if e, _ := a["error"].(string); a["status"] != store.Failed || !strings.Contains(e, "SCHEDULE_NOT_PENDING") || b["status"] != store.Done {
				t.Fatalf("the second run: %v", rows)
			}

			run(t, 0, args...)
			if len(sent) != 4 {
				t.Fatalf("a publish after both ended: sent to %v", sent)
			}
		})
	}
}

// publishBoth sends post to toot, then to toot2, as one publish to both
// does: with the store read once, before the first send.
func publishBoth(t *testing.T, post string, thread bool) map[string]error {
	t.Helper()
	st := mustLoad(t)
	errs := map[string]error{}
	for _, name := range []string{"toot", "toot2"} {
		if thread {
			_, errs[name] = sendChainNow(t.Context(), st, st.Posts[post], st.Channels[name], false, false, chainChoice{Thread: true})
		} else {
			_, errs[name] = sendNow(t.Context(), st, st.Posts[post], st.Channels[name], false, false)
		}
	}
	return errs
}

// The whole command keeps the store it read at its start for every
// channel: here the first run is a command line too.
func TestAPublishToTwoChannelsKnowsWhenItStarted(t *testing.T) {
	slowHome(t)
	args := []string{"post", "publish", "n1", "--to", "toot,toot2"}
	var sent []string
	other := &secondRun{start: func() error {
		run(t, out.ExitRemote, args...)
		return nil
	}}
	old := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		sent = append(sent, c.Name)
		other.at()
		return old(ctx, c, content)
	}
	t.Cleanup(func() { publish = old })
	run(t, out.ExitRemote, args...)
	if strings.Join(sent, ",") != "toot,toot2" {
		t.Fatalf("sent to %v, want each channel once", sent)
	}
	row := firstRow(t, runJSON(t, 0, args...))
	if w, _ := row["warning"].(string); len(sent) != 4 || !strings.Contains(w, sentTwice) {
		t.Fatalf("a publish after both ended: sent to %v, row %v", sent, row)
	}
}

// A run that ended before this one started is no overlap; one that ended,
// or was sent again, since then is.
func TestSentSince(t *testing.T) {
	at := time.Now().UTC()
	state := func(its ...store.Item) *store.State {
		s := &store.State{Items: map[string]*store.Item{}}
		for _, it := range its {
			it.Post, it.Channel = "n1", "toot"
			s.Items[it.ID] = &it
		}
		return s
	}
	done := store.Item{ID: "a", Status: store.Done, UpdatedAt: at}
	cases := []struct {
		name       string
		first, now *store.State
		except     string
		want       bool
	}{
		{"ended before", state(done), state(done), "", false},
		{"new and done", state(), state(done), "", true},
		{"was running", state(store.Item{ID: "a", Status: store.Running, UpdatedAt: at}), state(done), "", true},
		{"failed again", state(store.Item{ID: "a", Status: store.Failed, UpdatedAt: at}), state(store.Item{ID: "a", Status: store.Failed, UpdatedAt: at.Add(time.Second)}), "", true},
		{"the item this run read", state(), state(done), "a", false},
		{"cancelled since", state(), state(store.Item{ID: "a", Status: store.Cancelled, UpdatedAt: at}), "", false},
	}
	for _, tc := range cases {
		if got := sentSince(tc.now, tc.first, "n1", "toot", tc.except); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A person's retry of an item after the cap stops while a publish sends
// the same post there. Another waiting item of the post does not stop it.
func TestARetryStopsWhileAPublishSends(t *testing.T) {
	s := slowHome(t)
	const id = "sch_capped"
	item := func(id, status string, p store.Part) {
		t.Helper()
		if err := store.Update(func(st *store.State) error {
			st.Items[id] = &store.Item{ID: id, Post: "n1", Channel: "tg", Status: status, UpdatedAt: time.Now().UTC(), Parts: []store.Part{p}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	item(id, store.Failed, store.Part{N: 1, Status: store.PartFailed, Waits: dest.WaitsCap})
	read := mustLoad(t).Items[id]
	other := &secondRun{start: func() error { return claimRetry(id, read) }}
	old := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		other.at()
		return old(ctx, c, content)
	}
	t.Cleanup(func() { publish = old })
	run(t, 0, "post", "publish", "n1", "--to", "tg")
	oneStopped(t, nil, other.err)
	if len(s.sent) != 1 || statusOf(t, id) != store.Failed {
		t.Fatalf("%d sends, item %s", len(s.sent), statusOf(t, id))
	}
	item("sch_waits", store.Waiting, store.Part{N: 1, Status: store.PartWaiting, WaitUntil: time.Now().Add(time.Hour).UTC()})
	if err := claimRetry(id, read); err != nil {
		t.Fatalf("beside a waiting item: %v", err)
	}
}

// A person's --yes for a changed post replaces the lost send once: the
// same command while it sends stops.
func TestTwoYesForAChangedPostSendItOnce(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	setAgent(t, false, true)
	other := &secondRun{start: func() error { return momentRuns["publish"](t, "n1") }}
	old := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		other.at()
		return old(ctx, c, content)
	}
	t.Cleanup(func() { publish = old })
	err := momentRuns["publish"](t, "n1")
	if len(s.sent) != 2 {
		t.Fatalf("%d sends", len(s.sent))
	}
	oneStopped(t, err, other.err)
}

// A post the scheduler is sending is not sent by hand at the same moment.
func TestAHandRunStopsWhileTheSchedulerSends(t *testing.T) {
	s := lostHome(t)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider}, nil
	})
	id := addDue(t, "n1", "toot")
	other := &secondRun{start: func() error { return momentRuns["publish"](t, "n1") }}
	old := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		other.at()
		return old(ctx, c, content)
	}
	t.Cleanup(func() { publish = old })
	run(t, 0, "schedule", "start", "--once")
	if len(s.sent) != 1 || statusOf(t, id) != store.Done {
		t.Fatalf("%d sends, item %s", len(s.sent), statusOf(t, id))
	}
	oneStopped(t, nil, other.err)
}

// What holds a post back, and what does not: a run that was stopped does
// so only until its item counts as stuck.
func TestUnderWay(t *testing.T) {
	now := time.Now().UTC()
	waits := []store.Part{{N: 1, Status: store.PartWaiting, WaitUntil: now.Add(time.Hour)}}
	cases := []struct {
		name string
		it   store.Item
		want string
	}{
		{"running", store.Item{Post: "n1", Channel: "toot", Status: store.Running, UpdatedAt: now}, "SCHEDULE_NOT_PENDING"},
		{"running and stuck", store.Item{Post: "n1", Channel: "toot", Status: store.Running, UpdatedAt: now.Add(-staleAfter - time.Minute)}, ""},
		{"waiting", store.Item{Post: "n1", Channel: "toot", Status: store.Waiting, Parts: waits}, "QUOTA_REACHED"},
		{"pending", store.Item{Post: "n1", Channel: "toot", Status: store.Pending, UpdatedAt: now}, ""},
		{"failed", store.Item{Post: "n1", Channel: "toot", Status: store.Failed, UpdatedAt: now}, ""},
		{"done", store.Item{Post: "n1", Channel: "toot", Status: store.Done, UpdatedAt: now}, ""},
		{"another post", store.Item{Post: "n2", Channel: "toot", Status: store.Running, UpdatedAt: now}, ""},
		{"another channel", store.Item{Post: "n1", Channel: "tg", Status: store.Running, UpdatedAt: now}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.it.ID = "x"
			s := &store.State{Items: map[string]*store.Item{"x": &tc.it}}
			if got := errCode(t, underWay(s, "n1", "toot")); got != tc.want {
				t.Fatalf("code %q, want %q", got, tc.want)
			}
		})
	}
}

// A run that was stopped after its claim does not hold the post for ever.
func TestAStoppedRunLetsThePostGoLater(t *testing.T) {
	s := lostHome(t)
	set := func(age time.Duration) {
		t.Helper()
		if err := store.Update(func(st *store.State) error {
			st.Items["x"] = &store.Item{ID: "x", Post: "n1", Channel: "toot", Status: store.Running, UpdatedAt: time.Now().Add(-age).UTC(),
				Parts: []store.Part{{N: 1, Status: store.PartSending}}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(time.Minute)
	env := runJSON(t, out.ExitConflict, "post", "publish", "n1", "--to", "toot")
	if hint, _ := errOf(env)["hint"].(string); errorCode(env) != "SCHEDULE_NOT_PENDING" || !strings.Contains(hint, "after ") || len(s.sent) != 0 {
		t.Fatalf("error %v, %d sends", env["error"], len(s.sent))
	}
	set(staleAfter + time.Minute)
	run(t, 0, "post", "publish", "n1", "--to", "toot")
	if len(s.sent) != 1 {
		t.Fatalf("%d sends", len(s.sent))
	}
}

// momentReply is the reply the tests below send.
var momentReply = []string{"channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "Yes."}

// replyAttempts are the kept attempts of replies through channel m.
func replyAttempts(t *testing.T) []store.ReplySend {
	t.Helper()
	return mustLoad(t).Channels["m"].ReplySends
}

// The same reply started while the first one reads the comment or sends
// stops before it reads or sends anything, for a first reply and for one
// whose answer was lost.
func TestTwoRunsOfAReplySendItOnce(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost %v", lost), func(t *testing.T) {
			commentSetup(t)
			n := fakeComments(t)
			if lost {
				n.fail["send:m"] = out.Errf(out.ExitTimeout, "TIMEOUT", "", "no answer")
				runJSON(t, out.ExitTimeout, momentReply...)
				delete(n.fail, "send:m")
			}
			before := n.sends
			var env map[string]any
			other := &secondRun{start: func() error {
				env = runJSON(t, out.ExitConflict, momentReply...)
				return nil
			}}
			old := sendCommentReply
			sendCommentReply = func(ctx context.Context, c *store.Channel, comment, text string, part *store.Part, mode dest.ReplyMode, save func() error) (*dest.CommentReply, error) {
				other.at()
				return old(ctx, c, comment, text, part, mode, save)
			}
			t.Cleanup(func() { sendCommentReply = old })
			run(t, 0, momentReply...)
			if hint, _ := errOf(env)["hint"].(string); errorCode(env) != "SCHEDULE_NOT_PENDING" || !strings.Contains(hint, "look at the comment") {
				t.Fatalf("the second run: %v", env["error"])
			}
			if n.sends != before+1 {
				t.Fatalf("%d sends, want 1", n.sends-before)
			}
			if as := replyAttempts(t); len(as) != 0 {
				t.Fatalf("a clear answer kept its attempt: %+v", as)
			}
		})
	}
}

// A reply that ends before it sends gives its claim back: the next run
// goes at once, and a lost attempt is kept as it was.
func TestAReplyThatSendsNothingGivesItsClaimBack(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	stub := sendCommentReply
	refuse := func(context.Context, *store.Channel, string, string, *store.Part, dest.ReplyMode, func() error) (*dest.CommentReply, error) {
		return nil, out.Errorf("the comment could not be read")
	}
	sendCommentReply = refuse
	run(t, out.ExitError, momentReply...)
	if as := replyAttempts(t); len(as) != 0 {
		t.Fatalf("attempts %+v", as)
	}
	sendCommentReply = stub
	n.fail["send:m"] = out.Errf(out.ExitTimeout, "TIMEOUT", "", "no answer")
	run(t, out.ExitTimeout, momentReply...)
	lost := replyAttempts(t)
	sendCommentReply = refuse
	run(t, out.ExitError, momentReply...)
	if as := replyAttempts(t); len(as) != 1 || as[0].Part.Status != store.PartUnknown || !as[0].Part.TriedAt.Equal(lost[0].Part.TriedAt) || !as[0].Part.CheckedAt.IsZero() {
		t.Fatalf("attempts %+v, want %+v", as, lost)
	}
}

// A reply whose run was stopped can be run again after a while: checked
// first when it may have gone out, as a new one when it never did.
func TestAStoppedReplyCanBeRunAgain(t *testing.T) {
	now := time.Now().UTC()
	long := now.Add(-staleAfter - time.Minute)
	cases := []struct {
		name string
		part store.Part
		code string
		want store.Part // what the next run goes on from
	}{
		{"sending now", store.Part{N: 1, Status: store.PartSending, Key: "k", TriedAt: now}, "SCHEDULE_NOT_PENDING", store.Part{}},
		{"checking an old send now", store.Part{N: 1, Status: store.PartSending, Key: "k", TriedAt: long, CheckedAt: now}, "SCHEDULE_NOT_PENDING", store.Part{}},
		{"stopped while it sent", store.Part{N: 1, Status: store.PartSending, Key: "k", TriedAt: long}, "", store.Part{Status: store.PartUnknown, Key: "k"}},
		{"stopped before it sent", store.Part{N: 1, Status: store.PartSending, CheckedAt: long}, "", store.Part{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			commentSetup(t)
			n := fakeComments(t)
			if err := store.Update(func(s *store.State) error {
				s.Channels["m"].ReplySends = []store.ReplySend{{Target: "1135", Digest: dest.ReplyDigest("Yes."), Part: tc.part}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				if env := runJSON(t, out.ExitConflict, momentReply...); errorCode(env) != tc.code || n.sends != 0 {
					t.Fatalf("error %v, %d sends", env["error"], n.sends)
				}
				return
			}
			run(t, 0, momentReply...)
			if len(n.parts) != 1 || n.parts[0].Status != tc.want.Status || n.parts[0].Key != tc.want.Key {
				t.Fatalf("went on from %+v, want %+v", n.parts, tc.want)
			}
		})
	}
}

// commentServer is a tootServer with comment 1135 of another account
// under the account's own post 500; what it is sent are replies to it.
type commentServer struct{ *tootServer }

func (s commentServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	own, other := map[string]any{"id": "42", "acct": "me"}, map[string]any{"id": "7", "acct": "ana"}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/statuses/1135":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1135", "in_reply_to_id": "500", "visibility": "public", "account": other})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/statuses/1135/context":
		s.mu.Lock()
		defer s.mu.Unlock()
		replies := []map[string]any{}
		for i, p := range s.posts {
			replies = append(replies, map[string]any{"id": fmt.Sprint(100 + i), "in_reply_to_id": "1135", "visibility": "public",
				"created_at": p.at.UTC().Format(time.RFC3339Nano), "content": "<p>" + p.text + "</p>", "account": own})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ancestors": []map[string]any{{"id": "500", "account": own}}, "descendants": replies})
	default:
		s.tootServer.ServeHTTP(w, r)
	}
}

// A reply whose answer was lost is repeated and told to slow down: the
// attempt stays with its key, and the next run checks it first. A reply
// found live is not sent again; one not found needs a person.
func TestASlowDownOfARepeatedReplyKeepsTheAttempt(t *testing.T) {
	for _, first := range []string{lostLive, lostGone} {
		t.Run(first, func(t *testing.T) {
			s := &tootServer{next: []string{first, slowed}}
			tootHome(t, commentServer{s})
			reply := []string{"channel", "mastodon", "reply", "toot", "--comment", "1135", "--text", "Yes."}
			attempt := func() store.Part {
				t.Helper()
				as := mustLoad(t).Channels["toot"].ReplySends
				if len(as) != 1 {
					t.Fatalf("attempts %+v, want one", as)
				}
				return as[0].Part
			}
			if code, text := runAll(t, reply...); code == 0 {
				t.Fatalf("the lost reply: %s", text)
			}
			lost := attempt()
			if lost.Status != store.PartUnknown || lost.Key == "" {
				t.Fatalf("after the lost reply: %+v", lost)
			}
			e := errOf(runJSON(t, out.ExitRemote, reply...))
			if msg, _ := e["message"].(string); e["code"] != "QUOTA_REACHED" || e["wait_until"] == nil || !strings.Contains(msg, "may be live") {
				t.Fatalf("the slow-down: %v", e)
			}
			if p := attempt(); p.Status != store.PartUnknown || p.Key != lost.Key || !p.WaitUntil.IsZero() {
				t.Fatalf("after the slow-down: %+v", p)
			}
			if keys := s.sentKeys(); len(keys) != 2 || keys[0] != keys[1] {
				t.Fatalf("keys %v", keys)
			}

			// past the hour the server keeps the key: only a check can tell
			s.pass(t, 70*time.Minute)
			if err := store.Update(func(st *store.State) error {
				p := &st.Channels["toot"].ReplySends[0].Part
				for _, at := range []*time.Time{&p.TriedAt, &p.FirstTriedAt, &p.HandleAt} {
					*at = at.Add(-70 * time.Minute)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if first == lostLive {
				data, _ := runJSON(t, 0, reply...)["data"].(map[string]any)
				if data["status"] != dest.ReplyAlreadySent {
					t.Fatalf("answer %v", data)
				}
			} else if env := runJSON(t, out.ExitPolicy, reply...); errorCode(env) != "CONFIRM_REQUIRED" {
				t.Fatalf("not found: %v", env["error"])
			}
			if len(s.sentKeys()) != 2 {
				t.Fatalf("sent without a check: keys %v", s.sentKeys())
			}
		})
	}
}
