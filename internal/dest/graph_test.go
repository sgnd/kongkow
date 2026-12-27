package dest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// These pin how a Threads call behaves, so that the Graph API call and
// its error decoding can be shared with Facebook without a change to
// Threads. Graph API, Handle errors:
// https://developers.facebook.com/docs/graph-api/guides/error-handling/

// graphStandIn answers every request with h, after it recorded it.
func graphStandIn(t *testing.T, h http.HandlerFunc) *[]*http.Request {
	t.Helper()
	var seen []*http.Request
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		seen = append(seen, r)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	trustTestServer(t, srv)
	old := threadsBase
	threadsBase = srv.URL
	t.Cleanup(func() { threadsBase = old })
	return &seen
}

func TestThreadsCallSendsAFormWithTheTokenInTheHeader(t *testing.T) {
	seen := graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":"123"}`)) })
	var res struct{ ID string }
	if _, err := threadsCall(t.Context(), http.MethodPost, "/me/threads", url.Values{"text": {"hi"}}, thToken, &res); err != nil || res.ID != "123" {
		t.Fatalf("call: %v %+v", err, res)
	}
	r := (*seen)[0]
	if r.Header.Get("Authorization") != "Bearer "+thToken || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
		r.PostForm.Get("text") != "hi" || r.URL.Path != "/v1.0/me/threads" || r.URL.RawQuery != "" {
		t.Fatalf("request: %s %s %v", r.URL, r.Header, r.PostForm)
	}
}

func TestThreadsCallCapsTheAnswer(t *testing.T) {
	graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + strings.Repeat("1", threadsAnswer) + `"}`))
	})
	_, err := threadsCall(t.Context(), http.MethodGet, "/me", nil, thToken, &struct{}{})
	if err == nil || !strings.Contains(err.Error(), "threads: the answer is longer than 65536 bytes") {
		t.Fatalf("long answer: %v", err)
	}
}

func TestThreadsCallRefusesAnAnswerItCannotRead(t *testing.T) {
	graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`not json`)) })
	_, err := threadsCall(t.Context(), http.MethodGet, "/me", nil, thToken, &struct{}{})
	if err == nil || err.Error() != "threads: could not read the answer" {
		t.Fatalf("bad answer: %v", err)
	}
}

func TestThreadsCallErrorHidesTheTokenAndTheQuery(t *testing.T) {
	graphStandIn(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad token ` + thToken + `","type":"Other","code":1,"fbtrace_id":"Ftr"}}`))
	})
	_, err := threadsDebug(t.Context(), thToken)
	if err == nil || strings.Contains(err.Error(), thToken) || !strings.Contains(err.Error(), "<redacted>") ||
		!strings.Contains(err.Error(), `threads: "bad token <redacted>"`) || !strings.Contains(err.Error(), "fbtrace_id Ftr") || !errors.Is(err, ErrRefused) {
		t.Fatalf("refusal: %v", err)
	}
	// a call that gets no answer names the host and path, never the query
	threadsBase = "https://127.0.0.1:1"
	_, err = threadsDebug(t.Context(), thToken)
	if err == nil || strings.Contains(err.Error(), thToken) || strings.Contains(err.Error(), "input_token") || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
}
