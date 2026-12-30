package dest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

// social is a stand-in Bluesky PDS and Mastodon server that answers with
// the shapes the providers document, and keeps every request.
//
//   - com.atproto.server.createSession: accessJwt, did, handle
//     (lexicons/com/atproto/server/createSession.json).
//   - com.atproto.repo.createRecord: output uri and cid, both required
//     (lexicons/com/atproto/repo/createRecord.json); a record whose rkey
//     is taken is refused (InvalidSwap / RecordAlreadyExists).
//   - com.atproto.repo.getRecord: uri, cid, value
//     (lexicons/com/atproto/repo/getRecord.json).
//   - POST /api/v1/statuses: the Status entity, with id and url
//     (https://docs.joinmastodon.org/methods/statuses/); the same
//     Idempotency-Key gives the first status again.
//   - POST /api/v2/media: a MediaAttachment with its id
//     (https://docs.joinmastodon.org/methods/media/).
//   - GET /api/v1/accounts/verify_credentials: the account with its id;
//     GET /api/v1/accounts/:id/statuses: the account's own statuses,
//     newest first, an array of Status (https://docs.joinmastodon.org/methods/accounts/).
type social struct {
	t    *testing.T
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []socialReq
	did  string
	// failAt refuses the Nth post call (1-based) with 422; hangAt never
	// answers the Nth post call; badURI answers the Nth with another
	// account's URI; badID answers the Nth Mastodon status with letters.
	failAt, hangAt, badURI, badID int
	posts                         int
	rkeys                         map[string]string // rkey -> cid
	keys                          map[string]string // Idempotency-Key -> status id
	own                           []string          // pages of the own statuses, in turn
	accountID                     string            // the id verify_credentials answers; "" is 42
}

type socialReq struct {
	Path string
	Key  string // the Idempotency-Key header
	Body map[string]any
}

func newSocial(t *testing.T) *social {
	t.Helper()
	s := &social{t: t, did: "did:plc:me", rkeys: map[string]string{}, keys: map[string]string{}}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	trustTestServer(t, s.srv)
	old := bskyService
	bskyService = s.srv.URL
	t.Cleanup(func() { bskyService = old })
	return s
}

func (s *social) serve(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	if r.URL.Path == "/api/v2/media" {
		// Media, Upload media as an attachment: the MediaAttachment id
		s.mu.Lock()
		s.reqs = append(s.reqs, socialReq{Path: r.URL.Path})
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"22001","type":"image"}`))
		return
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.reqs = append(s.reqs, socialReq{Path: r.URL.Path, Key: r.Header.Get("Idempotency-Key"), Body: body})
	post := r.URL.Path == "/xrpc/com.atproto.repo.createRecord" || r.URL.Path == "/api/v1/statuses"
	n := 0
	if post {
		s.posts++
		n = s.posts
	}
	hangAt, failAt, badURI, badID := s.hangAt, s.failAt, s.badURI, s.badID
	s.mu.Unlock()
	if post && n == hangAt && r.URL.Path == "/api/v1/statuses" {
		<-r.Context().Done()
		return
	}
	if post && n == failAt {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"Validation failed: Text character limit of 500 exceeded"}`))
		return
	}
	switch r.URL.Path {
	case "/xrpc/com.atproto.server.createSession":
		fmt.Fprintf(w, `{"accessJwt":"JWT","did":%q,"handle":"me.bsky.social"}`, s.did)
	case "/xrpc/com.atproto.repo.createRecord":
		rkey, _ := body["rkey"].(string)
		if rkey == "" {
			rkey = fmt.Sprintf("3k%011d", n)
		}
		s.mu.Lock()
		_, taken := s.rkeys[rkey]
		cid := "bafyreicid" + strings.Repeat("a", n) // base32: a-z and 2-7
		if !taken {
			s.rkeys[rkey] = cid
		}
		s.mu.Unlock()
		if n == hangAt { // the record is made, the answer never comes
			<-r.Context().Done()
			return
		}
		if taken {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidSwap","message":"Record already exists"}`))
			return
		}
		repo := s.did
		if n == badURI {
			repo = "did:plc:someoneelse"
		}
		fmt.Fprintf(w, `{"uri":"at://%s/app.bsky.feed.post/%s","cid":%q}`, repo, rkey, cid)
	case "/xrpc/com.atproto.repo.getRecord":
		rkey := r.URL.Query().Get("rkey")
		s.mu.Lock()
		cid, ok := s.rkeys[rkey]
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"RecordNotFound"}`))
			return
		}
		fmt.Fprintf(w, `{"uri":"at://%s/app.bsky.feed.post/%s","cid":%q,"value":{}}`, s.did, rkey, cid)
	case "/api/v1/accounts/verify_credentials":
		fmt.Fprintf(w, `{"id":%q,"acct":"me"}`, s.account())
	case "/api/v1/accounts/" + s.account() + "/statuses":
		s.mu.Lock()
		page := "[]"
		if len(s.own) > 0 {
			page, s.own = s.own[0], s.own[1:]
		}
		s.mu.Unlock()
		_, _ = w.Write([]byte(page))
	case "/xrpc/com.atproto.identity.resolveHandle":
		_, _ = w.Write([]byte(`{"did":"did:plc:friend"}`))
	case "/api/v1/statuses":
		key := r.Header.Get("Idempotency-Key")
		s.mu.Lock()
		id, seen := s.keys[key]
		if !seen || key == "" {
			id = fmt.Sprintf("11350%d", n)
			if n == badID {
				id = "abc" + id
			}
			if key != "" {
				s.keys[key] = id
			}
		}
		s.mu.Unlock()
		fmt.Fprintf(w, `{"id":%q,"url":"%s/@me/%s"}`, id, s.srv.URL, id)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

// postReqs are the requests that make a post, in order.
func (s *social) postReqs() []socialReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rs []socialReq
	for _, r := range s.reqs {
		if r.Path == "/xrpc/com.atproto.repo.createRecord" || r.Path == "/api/v1/statuses" {
			rs = append(rs, r)
		}
	}
	return rs
}

func (s *social) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.reqs {
		if r.Path == path {
			n++
		}
	}
	return n
}

func skyChannel() *store.Channel {
	return &store.Channel{Name: "sky", Provider: store.Bluesky, Credential: "credential:b"}
}

func tootChannel(s *social) *store.Channel {
	return &store.Channel{Name: "toot", Provider: store.Mastodon, Server: s.srv.URL, Credential: "credential:m"}
}

// One post, as before chains: no reply field, no record key, no
// Idempotency-Key, no reply_to_id.
func TestSinglePostSendsNoReplyFields(t *testing.T) {
	s := newSocial(t)
	if _, err := Publish(t.Context(), skyChannel(), Content{Body: "one post"}, secretResolver); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(t.Context(), tootChannel(s), Content{Body: "one post"}, secretResolver); err != nil {
		t.Fatal(err)
	}
	rs := s.postReqs()
	if len(rs) != 2 {
		t.Fatalf("%d post requests", len(rs))
	}
	sky := rs[0].Body
	if _, ok := sky["rkey"]; ok {
		t.Errorf("bluesky body has rkey: %v", sky)
	}
	if rec := sky["record"].(map[string]any); rec["reply"] != nil {
		t.Errorf("bluesky record has reply: %v", rec)
	}
	if _, ok := rs[1].Body["in_reply_to_id"]; ok || rs[1].Key != "" {
		t.Errorf("mastodon: body %v, key %q", rs[1].Body, rs[1].Key)
	}
	if len(rs[1].Body) != 1 {
		t.Errorf("mastodon body %v", rs[1].Body)
	}

	g := newGraph(t)
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "one post"}, freshToken()); err != nil {
		t.Fatal(err)
	}
	if c := g.containers()[0]; c.Has("reply_to_id") {
		t.Errorf("threads container %v", c)
	}
	if got := strings.Join(g.steps(), "|"); strings.Contains(got, "reply") {
		t.Errorf("threads calls %s", got)
	}
}

// partsOf is a chain's fresh state: every part not sent.
func partsOf(n int) []store.Part {
	ps := make([]store.Part, n)
	for i := range ps {
		ps[i] = store.Part{N: i + 1, Status: store.PartNotSent}
	}
	return ps
}

// saver keeps every save, and can fail the Nth.
type saver struct {
	saves  [][]store.Part
	failAt int
}

func (s *saver) save(ps []store.Part) error {
	s.saves = append(s.saves, ps)
	if len(s.saves) == s.failAt {
		return fmt.Errorf("disk full")
	}
	return nil
}

func (s *saver) last() []store.Part { return s.saves[len(s.saves)-1] }

func statuses(ps []store.Part) string {
	var b []string
	for _, p := range ps {
		b = append(b, p.Status)
	}
	return strings.Join(b, ",")
}

// 5. Bluesky: part 1 has no reply; part 3 has root = part 1 and parent =
// part 2 with the URIs and CIDs from the answers; every part carries the
// record key saved before it was sent.
func TestChainBlueskyReplyRefs(t *testing.T) {
	s := newSocial(t)
	var sv saver
	parts := []string{"one 1/3", "two 2/3", "three 3/3"}
	res, err := PublishChain(t.Context(), skyChannel(), Content{Name: "essay"}, parts, partsOf(3), nil, "sch_1", sv.save, secretResolver)
	if err != nil {
		t.Fatal(err)
	}
	rs := s.postReqs()
	if len(rs) != 3 || s.count("/xrpc/com.atproto.server.createSession") != 1 {
		t.Fatalf("%d posts, %d logins", len(rs), s.count("/xrpc/com.atproto.server.createSession"))
	}
	saved := sv.last()
	rec := func(i int) map[string]any { return rs[i].Body["record"].(map[string]any) }
	if rec(0)["reply"] != nil {
		t.Fatalf("part 1 reply %v", rec(0)["reply"])
	}
	reply := rec(2)["reply"].(map[string]any)
	root, parent := reply["root"].(map[string]any), reply["parent"].(map[string]any)
	if root["uri"] != saved[0].RemoteID || root["cid"] != saved[0].CID || parent["uri"] != saved[1].RemoteID || parent["cid"] != saved[1].CID {
		t.Fatalf("reply %v, saved %+v", reply, saved)
	}
	if saved[0].CID == "" || !strings.HasPrefix(saved[1].RemoteID, "at://did:plc:me/") {
		t.Fatalf("saved %+v", saved)
	}
	for i, r := range rs {
		if r.Body["rkey"] != saved[i].RKey || len(saved[i].RKey) != 13 {
			t.Errorf("part %d rkey %v, saved %q", i+1, r.Body["rkey"], saved[i].RKey)
		}
		if rec(i)["text"] != parts[i] {
			t.Errorf("part %d text %v", i+1, rec(i)["text"])
		}
	}
	// each part was saved as sending, with its key, before its request
	if sv.saves[0][0].Status != store.PartSending || sv.saves[0][0].RKey == "" {
		t.Fatalf("first save %+v", sv.saves[0])
	}
	if statuses(saved) != "sent,sent,sent" || res.URL != saved[0].URL || res.URL == "" {
		t.Fatalf("result %+v, saved %v", res, statuses(saved))
	}
}

// 6. Mastodon: part N has in_reply_to_id of part N-1 and its own
// Idempotency-Key.
func TestChainMastodonReplies(t *testing.T) {
	s := newSocial(t)
	var sv saver
	_, err := PublishChain(t.Context(), tootChannel(s), Content{Name: "essay"}, []string{"a 1/3", "b 2/3", "c 3/3"}, partsOf(3), nil, "sch_1", sv.save, secretResolver)
	if err != nil {
		t.Fatal(err)
	}
	rs, saved := s.postReqs(), sv.last()
	keys := map[string]bool{}
	for i, r := range rs {
		keys[r.Key] = true
		if i == 0 {
			if _, ok := r.Body["in_reply_to_id"]; ok {
				t.Errorf("part 1 replies")
			}
			continue
		}
		if r.Body["in_reply_to_id"] != saved[i-1].RemoteID {
			t.Errorf("part %d in_reply_to_id %v, want %s", i+1, r.Body["in_reply_to_id"], saved[i-1].RemoteID)
		}
	}
	if len(keys) != 3 || keys[""] {
		t.Fatalf("keys %v", keys)
	}
}

// 7. Threads: part N's container has reply_to_id of part N-1's media ID;
// a reply quota with too few left is QUOTA_REACHED before part 1.
func TestChainThreadsReplies(t *testing.T) {
	g := newGraph(t)
	var sv saver
	_, err := PublishChain(t.Context(), thChannel(), Content{Name: "essay"}, []string{"a 1/3", "b 2/3", "c 3/3"}, partsOf(3), nil, "sch_1", sv.save, freshToken())
	if err != nil {
		t.Fatal(err)
	}
	cs, saved := g.containers(), sv.last()
	if len(cs) != 3 || cs[0].Has("reply_to_id") || cs[1].Get("reply_to_id") != saved[0].RemoteID || cs[2].Get("reply_to_id") != saved[1].RemoteID {
		t.Fatalf("containers %v, saved %+v", cs, saved)
	}
	if saved[0].Ref == "" {
		t.Fatalf("container not kept: %+v", saved[0])
	}

	g = newGraph(t)
	g.replies = [2]int{999, 1000}
	_, err = PublishChain(t.Context(), thChannel(), Content{Name: "essay"}, []string{"a 1/3", "b 2/3", "c 3/3"}, partsOf(3), nil, "sch_1", (&saver{}).save, freshToken())
	if codeOf(err) != "QUOTA_REACHED" || len(g.containers()) != 0 {
		t.Fatalf("%v, %d containers", err, len(g.containers()))
	}
}

// 8. Images and the link card go on part 1 only.
func TestChainImagesAndCardOnPartOneOnly(t *testing.T) {
	s := newSocial(t)
	img := writeFile(t, "a.png", pngHeader)
	c := Content{Name: "essay", Media: []string{img}, Alt: []string{"alt"}}
	parts := []string{"see https://example.com 1/2", "and https://example.org 2/2"}
	if _, err := PublishChain(t.Context(), tootChannel(s), c, parts, partsOf(2), nil, "k", (&saver{}).save, secretResolver); err != nil {
		t.Fatal(err)
	}
	rs := s.postReqs()
	if rs[0].Body["media_ids"] == nil || rs[1].Body["media_ids"] != nil {
		t.Fatalf("media: %v / %v", rs[0].Body, rs[1].Body)
	}
	if n := s.count("/api/v2/media"); n != 1 {
		t.Fatalf("%d uploads", n)
	}
	// a Bluesky card would be built from part 2's link if it were asked:
	// the parts after the first go with NoCard
	l, _ := chainLink(skyChannel(), partsOf(2), 0, false)
	if l.ParentURI != "" {
		t.Fatal("part 1 has a parent")
	}
}

// 9. A refusal at part 3 of 5: parts 1 and 2 sent with links, 3 failed,
// 4 and 5 not sent, and no request for part 4.
func TestChainStopsAtARefusal(t *testing.T) {
	s := newSocial(t)
	s.failAt = 3
	var sv saver
	parts := []string{"1", "2", "3", "4", "5"}
	_, err := PublishChain(t.Context(), tootChannel(s), Content{Name: "essay"}, parts, partsOf(5), nil, "k", sv.save, secretResolver)
	if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "part 3 of 5") {
		t.Fatalf("err %v", err)
	}
	saved := sv.last()
	if statuses(saved) != "sent,sent,failed,not_sent,not_sent" || saved[0].URL == "" || saved[2].Error == "" {
		t.Fatalf("saved %+v", saved)
	}
	if n := len(s.postReqs()); n != 3 {
		t.Fatalf("%d post requests", n)
	}
}

// 10. No answer in time at part 3: exactly one request for it, and its
// state is unknown.
func TestChainTimeoutLeavesThePartUnknown(t *testing.T) {
	s := newSocial(t)
	s.hangAt = 3
	httpClient.Timeout = 300 * time.Millisecond // trustTestServer gave a copy
	var sv saver
	_, err := PublishChain(t.Context(), tootChannel(s), Content{Name: "essay"}, []string{"1", "2", "3", "4"}, partsOf(4), nil, "k", sv.save, secretResolver)
	if codeOf(err) != "TIMEOUT" {
		t.Fatalf("err %v", err)
	}
	if statuses(sv.last()) != "sent,sent,unknown,not_sent" || len(s.postReqs()) != 3 {
		t.Fatalf("saved %v, %d requests", statuses(sv.last()), len(s.postReqs()))
	}
}

// 11. A resume goes on at the first part not sent, with the part before
// as parent; an unknown Bluesky part is sent with the same record key and
// a record that exists is read back.
func TestChainResumeReusesTheRecordKey(t *testing.T) {
	s := newSocial(t)
	s.hangAt = 2
	httpClient.Timeout = 300 * time.Millisecond
	var sv saver
	parts := []string{"1", "2", "3"}
	if _, err := PublishChain(t.Context(), skyChannel(), Content{Name: "essay"}, parts, partsOf(3), nil, "k", sv.save, secretResolver); codeOf(err) != "TIMEOUT" {
		t.Fatalf("err %v", err)
	}
	state := sv.last()
	if statuses(state) != "sent,unknown,not_sent" {
		t.Fatalf("state %v", statuses(state))
	}
	rkey := state[1].RKey
	s.mu.Lock()
	s.hangAt = 0
	s.mu.Unlock()
	var sv2 saver
	if _, err := PublishChain(t.Context(), skyChannel(), Content{Name: "essay"}, parts, state, map[int]bool{2: true}, "k", sv2.save, secretResolver); err != nil {
		t.Fatal(err)
	}
	rs := s.postReqs()
	if len(rs) != 4 || rs[2].Body["rkey"] != rkey {
		t.Fatalf("%d posts, part 2 again with %v, want %s", len(rs), rs[2].Body["rkey"], rkey)
	}
	if s.count("/xrpc/com.atproto.repo.getRecord") != 1 {
		t.Fatal("the existing record was not read back")
	}
	final := sv2.last()
	reply := rs[3].Body["record"].(map[string]any)["reply"].(map[string]any)
	if reply["parent"].(map[string]any)["uri"] != final[1].RemoteID || statuses(final) != "sent,sent,sent" {
		t.Fatalf("reply %v, final %+v", reply, final)
	}
}

// 12. An answer with another account's URI, or a status ID with letters,
// stops the chain before the next request.
func TestChainStopsOnAnAnswerOfAnotherAccount(t *testing.T) {
	s := newSocial(t)
	s.badURI = 1
	var sv saver
	_, err := PublishChain(t.Context(), skyChannel(), Content{Name: "essay"}, []string{"1", "2"}, partsOf(2), nil, "k", sv.save, secretResolver)
	if err == nil || len(s.postReqs()) != 1 || statuses(sv.last()) != "unknown,not_sent" {
		t.Fatalf("err %v, %d requests, %v", err, len(s.postReqs()), statuses(sv.last()))
	}
	s2 := newSocial(t)
	s2.badID = 1
	sv = saver{}
	_, err = PublishChain(t.Context(), tootChannel(s2), Content{Name: "essay"}, []string{"1", "2"}, partsOf(2), nil, "k", sv.save, secretResolver)
	if err == nil || len(s2.postReqs()) != 1 {
		t.Fatalf("err %v, %d requests", err, len(s2.postReqs()))
	}
}

// 15. The loop stops before part N+1 when saving part N fails.
func TestChainStopsWhenASaveFails(t *testing.T) {
	s := newSocial(t)
	sv := saver{failAt: 2} // save 1: part 1 sending; save 2: part 1 sent
	_, err := PublishChain(t.Context(), tootChannel(s), Content{Name: "essay"}, []string{"1", "2", "3"}, partsOf(3), nil, "k", sv.save, secretResolver)
	if err == nil || len(s.postReqs()) != 1 {
		t.Fatalf("err %v, %d requests", err, len(s.postReqs()))
	}
	sv = saver{failAt: 1} // the first save: nothing goes out
	_, err = PublishChain(t.Context(), tootChannel(s), Content{Name: "essay"}, []string{"1", "2"}, partsOf(2), nil, "k", sv.save, secretResolver)
	if err == nil || len(s.postReqs()) != 1 {
		t.Fatalf("err %v, %d requests", err, len(s.postReqs()))
	}
}

// 13. Telegram has no chain.
func TestChainRefusesTelegram(t *testing.T) {
	d := &store.Channel{Name: "tg", Provider: store.Telegram, Chat: "1"}
	_, err := PublishChain(t.Context(), d, Content{}, []string{"a"}, partsOf(1), nil, "k", (&saver{}).save, secretResolver)
	codeIs(t, err, "USAGE")
	_, err = SplitChain(d, Content{Body: "x"}, ChainOptions{})
	codeIs(t, err, "USAGE")
}

func (s *social) account() string {
	if s.accountID == "" {
		return "42"
	}
	return s.accountID
}

// A Threads container that could not be saved does not stop the chain,
// and the result says so, once.
func TestChainWarnsOfAnUnsavedContainer(t *testing.T) {
	g := newGraph(t)
	sv := saver{failAt: 2} // save 1: part 1 sending; save 2: its container
	res, err := PublishChain(t.Context(), thChannel(), Content{Name: "essay"}, []string{"a 1/2", "b 2/2"}, partsOf(2), nil, "sch_1", sv.save, freshToken())
	if err != nil || len(g.containers()) != 2 {
		t.Fatalf("%v, %d containers", err, len(g.containers()))
	}
	if strings.Count(res.Warning, containerUnsaved) != 1 {
		t.Fatalf("warning %q", res.Warning)
	}
	if statuses(sv.last()) != "sent,sent" {
		t.Fatalf("saved %s", statuses(sv.last()))
	}

	newGraph(t)
	res, err = PublishChain(t.Context(), thChannel(), Content{Name: "essay"}, []string{"a 1/2", "b 2/2"}, partsOf(2), nil, "sch_1", (&saver{}).save, freshToken())
	if err != nil || strings.Contains(res.Warning, containerUnsaved) {
		t.Fatalf("every save worked: %+v %v", res, err)
	}
}
