package dest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// standIn answers every request with h over TLS, and counts them.
func standIn(t *testing.T, h http.HandlerFunc) (*httptest.Server, *int) {
	t.Helper()
	n := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	trustTestServer(t, srv)
	return srv, &n
}

// sendOnce sends c to d as the one part of an item through SendOnce.
func sendOnce(t *testing.T, d *store.Channel, part *store.Part) error {
	t.Helper()
	_, err := SendOnce(d, Content{Name: "n1", Body: "hi"}, part, "sch_1", func() error { return nil },
		func(c Content) (*Result, error) { return Publish(t.Context(), d, c, tokenResolver) })
	return err
}

// 1. Telegram: ok false with error_code 429 and parameters.retry_after
// (Bot API, ResponseParameters: https://core.telegram.org/bots/api#responseparameters;
// Bots FAQ on "429 errors": https://core.telegram.org/bots/faq). The part
// waits retry_after plus the margin, after exactly one request.
func TestTelegramSlowDownMakesThePartWait(t *testing.T) {
	waitClock(t, waitT0)
	srv, n := standIn(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 37","parameters":{"retry_after":37}}`))
	})
	old := telegramBase
	telegramBase = srv.URL
	t.Cleanup(func() { telegramBase = old })
	part := store.Part{N: 1, Status: store.PartNotSent}
	err := sendOnce(t, tgDest(), &part)
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || e.Exit != out.ExitRemote || *n != 1 {
		t.Fatalf("error %v, %d requests", err, *n)
	}
	if part.Status != store.PartWaiting || part.Waits != 1 || part.WaitUntil.Sub(waitT0) != 42*time.Second || part.Error != "Telegram asked to wait 37 seconds" {
		t.Fatalf("part %+v", part)
	}
	// the next clear send ends the count
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":5,"chat":{}}}`))
	})
	if err := sendOnce(t, tgDest(), &part); err != nil || part.Status != store.PartSent || part.Waits != 0 || !part.WaitUntil.IsZero() {
		t.Fatalf("after the wait: %v, part %+v", err, part)
	}
}

// 1 and 3. Mastodon and Bluesky answer through rawCall: a 429, or a 503
// with Retry-After, is a slow-down (Mastodon, Rate limits:
// https://docs.joinmastodon.org/api/rate-limits/; Bluesky, Rate limits:
// https://github.com/bluesky-social/bsky-docs/blob/main/docs/advanced-guides/rate-limits.md).
// A 5xx without Retry-After and a 400 are plain refusals.
func TestRawCallSlowDowns(t *testing.T) {
	waitClock(t, waitT0)
	reset := waitT0.Add(4 * time.Minute).Format("2006-01-02T15:04:05.000Z")
	for _, c := range []struct {
		name   string
		status int
		header http.Header
		want   time.Duration // 0: not a slow-down
	}{
		{"mastodon 429", 429, hdr("X-RateLimit-Reset", reset), 4*time.Minute + 5*time.Second},
		{"bluesky 429", 429, hdr("ratelimit-reset", strconv.FormatInt(waitT0.Add(10*time.Minute).Unix(), 10)), 10*time.Minute + 5*time.Second},
		{"503 with Retry-After", 503, hdr("Retry-After", "60"), 65 * time.Second},
		{"503 alone", 503, nil, 0},
		{"500", 500, nil, 0},
		{"400", 400, nil, 0},
	} {
		srv, n := standIn(t, func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range c.header {
				w.Header()[k] = v
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(`{"error":"slow down"}`))
		})
		err := jsonCall(t.Context(), http.MethodPost, srv.URL+"/x", "TOKEN-123456", map[string]string{"a": "b"}, nil)
		s := asSlow(err)
		if !errors.Is(err, ErrRefused) || *n != 1 {
			t.Fatalf("%s: %v, %d requests", c.name, err, *n)
		}
		if c.want == 0 {
			if s != nil {
				t.Fatalf("%s: a slow-down", c.name)
			}
			continue
		}
		if s == nil {
			t.Fatalf("%s: not a slow-down: %v", c.name, err)
		}
		s.settle(waitT0, 0)
		if got := s.until.Sub(waitT0); got != c.want {
			t.Fatalf("%s: wait %s, want %s", c.name, got, c.want)
		}
	}
}

// 1, 2 and 3. Meta: code 4 with the usage header waits for its minutes
// (Graph API, Rate limiting:
// https://developers.facebook.com/docs/graph-api/overview/rate-limiting).
// A 429 whose body is cut on a post is a lost answer: TIMEOUT, never a
// wait. Instagram 2207051 is a restriction, not a wait.
func TestGraphSlowDownsAndALostAnswer(t *testing.T) {
	waitClock(t, waitT0)
	graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Business-Use-Case-Usage", `{"1":[{"type":"pages","call_count":100,"estimated_time_to_regain_access":12}]}`)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Application request limit reached","code":4}}`))
	})
	_, err := threadsCall(t.Context(), http.MethodPost, "/me/threads", nil, thToken, nil)
	s := asSlow(err)
	if s == nil || codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("code 4: %v", err)
	}
	s.who = "Threads"
	s.settle(waitT0, 0)
	if s.until.Sub(waitT0) != 12*time.Minute+5*time.Second || s.reason != "Meta throttles this app for about 12 minutes" {
		t.Fatalf("wait %s, %q", s.until.Sub(waitT0), s.reason)
	}

	// the code says it, not the status: a complete 500 with a throttle
	// code waits too
	for name, refuse := range map[string]func(int, http.Header, []byte, ...string) error{
		"facebook": facebookError(false, false), "instagram": instagramError(false),
		"threads": func(status int, h http.Header, raw []byte, secrets ...string) error {
			return threadsError(status, h, raw, false, secrets...)
		},
	} {
		if err := refuse(http.StatusInternalServerError, nil, []byte(`{"error":{"message":"limit","code":4}}`)); asSlow(err) == nil {
			t.Errorf("%s: code 4 with HTTP 500 does not wait: %v", name, err)
		}
	}

	graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "500")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":4`))
	})
	_, err = graphDo(t.Context(), graphReq{network: "threads", method: http.MethodPost, url: threadsBase + "/v1.0/me/threads_publish", shown: "x",
		tok: thToken, post: true, lostHint: "look first",
		refuse: func(status int, h http.Header, raw []byte, secrets ...string) error {
			return threadsError(status, h, raw, false, secrets...)
		}})
	if asSlow(err) != nil || codeOf(err) != "TIMEOUT" || partFailure(err) != store.PartUnknown {
		t.Fatalf("cut body: %v (%s)", err, partFailure(err))
	}

	if err := instagramError(false)(400, nil, []byte(`{"error":{"message":"restricted","code":4,"error_subcode":2207051}}`)); asSlow(err) != nil {
		t.Fatalf("2207051 waits: %v", err)
	}
	if err := instagramError(false)(400, nil, []byte(`{"error":{"message":"limit","code":9,"error_subcode":2207042}}`)); asSlow(err) == nil || !asSlow(err).long {
		t.Fatalf("2207042: %v", err)
	}
}

// 13. The handle of a waiting part on its next send: Mastodon a new key,
// Bluesky the same record key, Threads the saved container within 24
// hours and none after.
func TestHandlesOfAWaitingPart(t *testing.T) {
	now := waitT0
	m := store.Part{N: 1, Status: store.PartWaiting, Key: "oldkey", HandleAt: now.Add(-time.Minute)}
	if err := Prepare(&store.Channel{Provider: store.Mastodon}, "n1", &m, "sch_1", now); err != nil || m.Key == "oldkey" || m.Key == "" || !m.HandleAt.Equal(now) {
		t.Fatalf("mastodon: %v %+v", err, m)
	}
	b := store.Part{N: 1, Status: store.PartWaiting, RKey: "3kabcdefghijk", HandleAt: now.Add(-time.Hour)}
	if err := Prepare(&store.Channel{Provider: store.Bluesky}, "n1", &b, "sch_1", now); err != nil || b.RKey != "3kabcdefghijk" {
		t.Fatalf("bluesky: %v %+v", err, b)
	}
	th := store.Part{N: 1, Status: store.PartWaiting, Ref: "1789", HandleAt: now.Add(-23 * time.Hour)}
	if err := Prepare(&store.Channel{Provider: store.Threads}, "n1", &th, "sch_1", now); err != nil || th.Ref != "1789" {
		t.Fatalf("threads within 24 hours: %v %+v", err, th)
	}
	th = store.Part{N: 1, Status: store.PartWaiting, Ref: "1789", HandleAt: now.Add(-25 * time.Hour)}
	if err := Prepare(&store.Channel{Provider: store.Threads}, "n1", &th, "sch_1", now); err != nil || th.Ref != "" {
		t.Fatalf("threads after 24 hours: %v %+v", err, th)
	}
}

// 15 and 16. LinkedIn: a 429 with Kongkow's count at its budget waits
// until midnight UTC; under it, the backoff ("infrastructure
// protection"). Kongkow's own count, spent, waits until midnight too.
func TestLinkedInWaits(t *testing.T) {
	_, book, now := newLin(t)
	waitClock(t, *now)
	d := &store.Channel{Name: "li", Provider: store.LinkedIn, Credential: "credential:li"}
	day := LinkedInDay(*now)
	book.used["credential:li|"+day] = linkedinDayCalls
	s := asSlow(liWait(d, linkedinError(429, nil, "TOKEN", false), http.Header{}))
	if s == nil || s.kind != waitMidnight {
		t.Fatalf("at budget: %+v", s)
	}
	s.who = "LinkedIn"
	s.settle(*now, 0)
	if s.until != time.Date(2026, 12, 28, 0, 0, 5, 0, time.UTC) || s.reason != "LinkedIn's daily limit resets at midnight UTC" {
		t.Fatalf("until %s, %q", s.until, s.reason)
	}
	book.used["credential:li|"+day] = 10
	if s := asSlow(liWait(d, linkedinError(429, nil, "TOKEN", false), http.Header{})); s == nil || s.kind != waitBackoff {
		t.Fatalf("under budget: %+v", s)
	}
	if s := asSlow(liWait(d, linkedinError(429, nil, "TOKEN", false), hdr("Retry-After", "90"))); s == nil || s.kind != waitSeconds {
		t.Fatalf("Retry-After: %+v", s)
	}
	book.used["credential:li|"+day] = linkedinDayCalls
	if s := asSlow(linkedinTake(d)); s == nil || s.kind != waitMidnight || codeOf(s) != "QUOTA_REACHED" {
		t.Fatalf("own count: %v", s)
	}
}
