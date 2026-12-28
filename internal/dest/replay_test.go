package dest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
)

// dropStand is a stand-in server that answers the first request with
// warm and, from the second on, reads the whole request and then closes
// the connection without an answer. The first call leaves the connection
// idle, so the second goes out on a reused connection: the case in which
// Go's transport resends a request it can rewind.
type dropStand struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits int
}

func newDropStand(t *testing.T, warm string) *dropStand {
	t.Helper()
	s := &dropStand{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		s.hits++
		n := s.hits
		s.mu.Unlock()
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, warm)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(s.srv.Close)
	trustTestServer(t, s.srv)
	return s
}

// writes is the number of requests after the warm-up one.
func (s *dropStand) writes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits - 1
}

func TestJSONCallSendsAKeyedPostOnceWhenTheReusedConnectionDrops(t *testing.T) {
	s := newDropStand(t, `{}`)
	ctx := context.Background()
	if err := headerCall(ctx, http.MethodGet, s.srv.URL+"/warm", "tok", nil, nil, nil); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	hdr := http.Header{"Idempotency-Key": {"k1"}}
	err := headerCall(ctx, http.MethodPost, s.srv.URL+"/api/v1/statuses", "tok", hdr, map[string]any{"status": "hi"}, nil)
	if err == nil {
		t.Fatal("a dropped answer gave no error")
	}
	if n := s.writes(); n != 1 {
		t.Fatalf("the post reached the server %d times, want 1", n)
	}
}

func TestUploadCallSendsOnceWhenTheReusedConnectionDrops(t *testing.T) {
	s := newDropStand(t, `{}`)
	ctx := context.Background()
	if err := headerCall(ctx, http.MethodGet, s.srv.URL+"/warm", "tok", nil, nil, nil); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	hdr := http.Header{"Idempotency-Key": {"k1"}}
	var buf bytes.Buffer
	buf.WriteString("image bytes")
	if err := rawCall(ctx, http.MethodPost, s.srv.URL+"/api/v2/media", "tok", "image/png", hdr, &buf, nil); err == nil {
		t.Fatal("a dropped answer gave no error")
	}
	if n := s.writes(); n != 1 {
		t.Fatalf("the upload reached the server %d times, want 1", n)
	}
}

func TestTelegramCallSendsOnceWhenTheReusedConnectionDrops(t *testing.T) {
	s := newDropStand(t, `{"ok":true,"result":{}}`)
	old := telegramBase
	telegramBase = s.srv.URL
	t.Cleanup(func() { telegramBase = old })
	ctx := context.Background()
	if err := tgCall(ctx, "123:abc", "getMe", nil, nil); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	if err := tgCall(ctx, "123:abc", "sendMessage", map[string]any{"text": "hi"}, nil); err == nil {
		t.Fatal("a dropped answer gave no error")
	}
	if n := s.writes(); n != 1 {
		t.Fatalf("the message reached the server %d times, want 1", n)
	}
}

func TestGraphCallSendsOnceWhenTheReusedConnectionDrops(t *testing.T) {
	s := newDropStand(t, `{}`)
	ctx := context.Background()
	req := func(method string, post bool) graphReq {
		return graphReq{network: "threads", method: method, url: s.srv.URL + "/me/threads", shown: s.srv.URL,
			contentType: "application/x-www-form-urlencoded", body: []byte("text=hi"), tok: "tok", post: post,
			lostHint: "look before you publish again",
			refuse:   func(int, http.Header, []byte, ...string) error { return errors.New("refused") }}
	}
	if _, err := graphDo(ctx, req(http.MethodGet, false)); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	_, err := graphDo(ctx, req(http.MethodPost, true))
	if !isTimeout(err) {
		t.Fatalf("a dropped answer to a post is %v, want TIMEOUT", err)
	}
	if n := s.writes(); n != 1 {
		t.Fatalf("the post reached the server %d times, want 1", n)
	}
}

func TestLinkedInCallSendsOnceWhenTheReusedConnectionDrops(t *testing.T) {
	s := newDropStand(t, `{}`)
	old := LinkedInCalls
	LinkedInCalls = &memBook{used: map[string]int{}}
	t.Cleanup(func() { LinkedInCalls = old })
	ctx := context.Background()
	if err := linkedinDo(ctx, liChannel(), "tok", liCall{method: http.MethodGet, url: s.srv.URL + "/v2/userinfo"}); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	err := linkedinDo(ctx, liChannel(), "tok", liCall{method: http.MethodPost, url: s.srv.URL + "/rest/posts", rest: true,
		contentType: "application/json", body: []byte(`{}`), post: true})
	if !isTimeout(err) {
		t.Fatalf("a dropped answer to a post is %v, want TIMEOUT", err)
	}
	if n := s.writes(); n != 1 {
		t.Fatalf("the post reached the server %d times, want 1", n)
	}
}

func isTimeout(err error) bool {
	var e *out.Error
	return errors.As(err, &e) && e.Code == "TIMEOUT"
}
