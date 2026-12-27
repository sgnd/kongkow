package dest

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
)

// waitClock fixes the clock of the waits and the sends at now.
func waitClock(t *testing.T, now time.Time) {
	t.Helper()
	old := chainNow
	chainNow = func() time.Time { return now }
	t.Cleanup(func() { chainNow = old })
}

var waitT0 = time.Date(2026, 12, 28, 9, 1, 0, 0, time.UTC)

func hdr(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

// settled is the wait of s at waitT0 after waits earlier slow-downs.
func settled(t *testing.T, s *slowDown, waits int) Wait {
	t.Helper()
	s.settle(waitT0, waits)
	w, ok := WaitOf(s)
	if !ok {
		t.Fatal("WaitOf found no wait")
	}
	return w
}

func quota() *out.Error { return out.Errf(out.ExitRemote, "QUOTA_REACHED", "", "test: slow down") }

// 4. The times a network gives: seconds, HTTP dates, reset times, Meta
// minutes and Telegram's retry_after. A value Kongkow cannot read is
// ignored and the backoff used.
func TestWaitTimesFromTheNetwork(t *testing.T) {
	past := waitT0.Add(-time.Hour).Format(http.TimeFormat)
	soon := waitT0.Add(10 * time.Minute).Format(http.TimeFormat)
	cases := []struct {
		name string
		h    http.Header
		want time.Duration // from waitT0; 0: the backoff
	}{
		{"seconds", hdr("Retry-After", "120"), 125 * time.Second},
		{"http date", hdr("Retry-After", soon), 10*time.Minute + 5*time.Second},
		{"date in the past is now, then the floor", hdr("Retry-After", past), 30 * time.Second},
		{"negative", hdr("Retry-After", "-5"), 0},
		{"not digits", hdr("Retry-After", "12a"), 0},
		{"65 bytes", hdr("Retry-After", strings.Repeat("1", 65)), 0},
		{"overflow", hdr("Retry-After", "99999999999999999999999"), 0},
		{"mastodon reset", hdr("X-RateLimit-Reset", waitT0.Add(4*time.Minute).Format("2006-01-02T15:04:05.000Z")), 4*time.Minute + 5*time.Second},
		{"bluesky unix time", hdr("ratelimit-reset", "1798448760"), time.Unix(1798448760, 0).Sub(waitT0) + 5*time.Second},
		{"bluesky seconds", hdr("ratelimit-reset", "300"), 305 * time.Second},
		{"retry-after first", hdr("Retry-After", "60", "ratelimit-reset", "300"), 65 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := slow(quota())
			s.fromHeader(c.h, waitT0)
			w := settled(t, s, 0)
			got := w.Until.Sub(waitT0)
			if c.want == 0 {
				if got < backoffFirst || got > backoffFirst*11/10 {
					t.Fatalf("want the backoff, got %s", got)
				}
				return
			}
			if got != c.want {
				t.Fatalf("want %s, got %s (%s)", c.want, got, w.Reason)
			}
		})
	}
}

func TestMetaMinutes(t *testing.T) {
	usage := func(min string) http.Header {
		return hdr("X-Business-Use-Case-Usage", `{"1":[{"type":"pages","call_count":100,"estimated_time_to_regain_access":`+min+`}]}`)
	}
	for _, c := range []struct {
		min  string
		want time.Duration
		cut  bool
	}{{"0", 30 * time.Second, false}, {"12", 12*time.Minute + 5*time.Second, false}, {"5000", 24 * time.Hour, true}} {
		s := slow(quota())
		s.fromMeta(usage(c.min), "", "Page")
		w := settled(t, s, 0)
		if got := w.Until.Sub(waitT0); got != c.want {
			t.Fatalf("%s minutes: want %s, got %s", c.min, c.want, got)
		}
		if strings.Contains(string(w.Reason), "cut to 24 hours") != c.cut {
			t.Fatalf("%s minutes: reason %q", c.min, w.Reason)
		}
	}
	// Instagram reads only its own entry; Facebook the highest of all
	both := hdr("X-Business-Use-Case-Usage", `{"1":[{"type":"pages","estimated_time_to_regain_access":12}],"2":[{"type":"instagram","estimated_time_to_regain_access":3}]}`)
	s := slow(quota())
	s.fromMeta(both, "", "Page")
	if got := settled(t, s, 0).Until.Sub(waitT0); got != 12*time.Minute+5*time.Second {
		t.Fatalf("highest entry: got %s", got)
	}
	s = slow(quota())
	s.fromMeta(both, "instagram", "account")
	if got := settled(t, s, 0).Until.Sub(waitT0); got != 3*time.Minute+5*time.Second {
		t.Fatalf("instagram entry: got %s", got)
	}
	if !strings.Contains(string(settled(t, s, 0).Reason), "Meta throttles this account for about 3 minutes") {
		t.Fatalf("reason %q", string(settled(t, s, 0).Reason))
	}
}

func TestTelegramRetryAfter(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want time.Duration
	}{
		{`37`, 42 * time.Second},
		{`0`, 30 * time.Second},
		{`86401`, 0}, {`-5`, 0}, {`1.5`, 0}, {`"37"`, 0},
	} {
		s := slow(quota())
		s.who = "Telegram"
		s.fromTelegram([]byte(c.raw))
		w := settled(t, s, 0)
		got := w.Until.Sub(waitT0)
		if c.want == 0 {
			if got < backoffFirst || got > backoffFirst*11/10 {
				t.Fatalf("%s: want the backoff, got %s", c.raw, got)
			}
			continue
		}
		if got != c.want {
			t.Fatalf("%s: want %s, got %s", c.raw, c.want, got)
		}
	}
	s := slow(quota())
	s.who = "Telegram"
	s.fromTelegram([]byte(`37`))
	if r := string(settled(t, s, 0).Reason); r != "Telegram asked to wait 37 seconds" {
		t.Fatalf("reason %q", r)
	}
}

// 5. The clamp: under 30 seconds becomes 30; over 24 hours becomes 24
// hours, and the reason says so.
func TestWaitClamp(t *testing.T) {
	s := slow(quota())
	s.fromHeader(hdr("Retry-After", "1"), waitT0)
	if got := settled(t, s, 0).Until.Sub(waitT0); got != waitFloor {
		t.Fatalf("floor: got %s", got)
	}
	s = slow(quota())
	s.fromHeader(hdr("Retry-After", "200000"), waitT0)
	w := settled(t, s, 0)
	if got := w.Until.Sub(waitT0); got != waitCeiling || !strings.Contains(string(w.Reason), "cut to 24 hours") {
		t.Fatalf("ceiling: got %s, %q", got, w.Reason)
	}
}

// 6. The backoff: 5, 10, 20, 40, 80 minutes within the spread; the 1-hour
// floor of the 24-hour quotas; the 6-hour cap.
func TestBackoff(t *testing.T) {
	for n, want := range []time.Duration{5, 10, 20, 40, 80} {
		for range 20 {
			got := backoff(n, false)
			if got < want*time.Minute || got > want*time.Minute*11/10 {
				t.Fatalf("wait %d: want %d minutes plus up to 10%%, got %s", n+1, want, got)
			}
		}
	}
	if got := backoff(0, true); got < time.Hour || got > time.Hour*11/10 {
		t.Fatalf("1-hour floor: got %s", got)
	}
	if got := backoff(10, false); got != backoffCap {
		t.Fatalf("cap: got %s", got)
	}
	s := slow(quota())
	s.long, s.why = true, "Instagram's publishing limit for 24 hours is reached"
	w := settled(t, s, 0)
	// the 1-hour floor plus up to 10% spread reads as 1 hour or 61 to 66 minutes
	if !regexp.MustCompile(`^Instagram's publishing limit for 24 hours is reached; trying again in (1 hour|6[0-6] minutes)$`).MatchString(string(w.Reason)) {
		t.Fatalf("reason %q", w.Reason)
	}
}

// A slow-down is a refusal with QUOTA_REACHED that keeps its type
// through scrubErr, and the JSON error carries wait_until.
func TestSlowDownIsARefusal(t *testing.T) {
	s := slow(quota())
	s.settle(waitT0, 0)
	err := scrubErr(s, "https://example.test/x", "SECRET-TOKEN")
	if !errors.Is(err, ErrRefused) {
		t.Fatal("not ErrRefused")
	}
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || e.WaitUntil.IsZero() {
		t.Fatalf("error %#v", e)
	}
	if _, ok := WaitOf(err); !ok {
		t.Fatal("scrubErr lost the wait")
	}
	if partFailure(err) != "waiting" {
		t.Fatalf("part state %s", partFailure(err))
	}
}
