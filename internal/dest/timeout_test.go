package dest

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A service that sends its headers and then stalls while the body is read
// timed out too: Go reports that as a plain error whose Timeout() is true,
// not as a *url.Error, and it must still be ErrTimeout.
func TestATimeoutWhileTheBodyIsReadIsATimeout(t *testing.T) {
	stall := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":`))
		w.(http.Flusher).Flush()
		select {
		case <-stall:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stall) })

	c := &http.Client{Timeout: 200 * time.Millisecond}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("the headers should come: %v", err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("reading the stalled body should fail")
	}
	got := scrubErr(err, "https://service.example/api")
	if !errors.Is(got, ErrTimeout) || !errors.Is(got, ErrUnreachable) {
		t.Fatalf("a timeout while the body is read: %v is not ErrTimeout", got)
	}
}
