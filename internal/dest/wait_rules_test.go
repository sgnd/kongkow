package dest

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWaitWordsForEachSize(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{time.Second, "1 second"},
		{30 * time.Second, "30 seconds"},
		{2*time.Minute - time.Second, "119 seconds"},
		{2 * time.Minute, "2 minutes"},
		{2*time.Hour - time.Minute, "119 minutes"},
		{2 * time.Hour, "2 hours"},
		{2*time.Hour + 5*time.Minute, "2 hours 5 minutes"},
		{25 * time.Hour, "25 hours"},
	}
	for _, tc := range cases {
		if got := string(waitWords(tc.d)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestWaitDigitsEdges(t *testing.T) {
	cases := []struct {
		v    string
		n    int64
		ok   bool
		name string
	}{
		{"", 0, false, "empty"},
		{"0", 0, true, "zero"},
		{"9", 9, true, "nine"},
		{"09", 9, true, "leading zero"},
		{"/", 0, false, "below 0"},
		{":", 0, false, "above 9"},
		{strings.Repeat("0", waitHeaderMax-1) + "7", 7, true, "the longest"},
		{strings.Repeat("0", waitHeaderMax) + "7", 0, false, "one too long"},
	}
	for _, tc := range cases {
		n, ok := waitDigits(tc.v)
		if n != tc.n || ok != tc.ok {
			t.Errorf("%s: %d %v, want %d %v", tc.name, n, ok, tc.n, tc.ok)
		}
	}
}

func TestWaitReadersEdges(t *testing.T) {
	t.Run("unix time starts at a billion", func(t *testing.T) {
		s := slow(quota())
		s.fromHeader(hdr("ratelimit-reset", "1000000000"), waitT0)
		if !s.at.Equal(time.Unix(1_000_000_000, 0)) {
			t.Fatalf("at %v", s.at)
		}
		s = slow(quota())
		s.fromHeader(hdr("ratelimit-reset", "999999999"), waitT0)
		if !s.at.Equal(waitT0.Add(999999999 * time.Second)) {
			t.Fatalf("at %v", s.at)
		}
	})
	t.Run("a reset time too long is not read", func(t *testing.T) {
		s := slow(quota())
		long := waitT0.Format("2006-01-02T15:04:05.") + strings.Repeat("0", waitHeaderMax) + "Z"
		s.fromHeader(hdr("X-RateLimit-Reset", long), waitT0)
		if s.kind != waitBackoff {
			t.Fatalf("kind %d", s.kind)
		}
	})
	t.Run("a reset time of the longest length is read", func(t *testing.T) {
		v := waitT0.Format("2006-01-02T15:04:05.")
		v += strings.Repeat("0", waitHeaderMax-len(v)-1) + "Z"
		s := slow(quota())
		s.fromHeader(hdr("X-RateLimit-Reset", v), waitT0)
		if len(v) != waitHeaderMax || s.kind != waitReset || !s.at.Equal(waitT0) {
			t.Fatalf("len %d kind %d at %v", len(v), s.kind, s.at)
		}
	})
	t.Run("a Retry-After too long is not read", func(t *testing.T) {
		s := slow(quota())
		if s.fromRetryAfter(hdr("Retry-After", strings.Repeat("0", waitHeaderMax)+"5")) || s.kind != waitBackoff {
			t.Fatalf("kind %d", s.kind)
		}
		if !s.fromRetryAfter(hdr("Retry-After", strings.Repeat("0", waitHeaderMax-1)+"5")) || s.secs != 5 {
			t.Fatalf("secs %d", s.secs)
		}
	})
	t.Run("telegram takes a day at most", func(t *testing.T) {
		s := slow(quota())
		s.fromTelegram([]byte("86400"))
		if s.kind != waitSeconds || s.secs != 86400 {
			t.Fatalf("kind %d secs %d", s.kind, s.secs)
		}
	})
	t.Run("meta header size", func(t *testing.T) {
		entry := `{"1":[{"type":"pages","estimated_time_to_regain_access":7}]}`
		pad := func(n int) string { return entry + strings.Repeat(" ", n-len(entry)) }
		if v := pad(8 << 10); len(v) != 8<<10 {
			t.Fatalf("pad %d", len(v))
		}
		if m, ok := metaRegain(pad(8<<10), ""); !ok || m != 7 {
			t.Fatalf("8 KiB: %d %v", m, ok)
		}
		if _, ok := metaRegain(pad(8<<10+1), ""); ok {
			t.Fatal("over 8 KiB read")
		}
		if _, ok := metaRegain(entry, "instagram"); ok {
			t.Fatal("another type read")
		}
		if m, ok := metaRegain(entry, "pages"); !ok || m != 7 {
			t.Fatalf("its type: %d %v", m, ok)
		}
	})
}

func TestRawSlowStatuses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		h      http.Header
		want   bool
	}{
		{"429", http.StatusTooManyRequests, hdr(), true},
		{"503 with Retry-After", http.StatusServiceUnavailable, hdr("Retry-After", "5"), true},
		{"503 without", http.StatusServiceUnavailable, hdr(), false},
		{"500 with Retry-After", http.StatusInternalServerError, hdr("Retry-After", "5"), false},
	}
	for _, tc := range cases {
		if got := rawSlow(tc.status, tc.h, quota()) != nil; got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSettleForEachKind(t *testing.T) {
	t.Run("seconds past a day are cut", func(t *testing.T) {
		s := slow(quota())
		s.kind, s.secs = waitSeconds, 1<<40
		w := settled(t, s, 0)
		if w.Until.Sub(waitT0) != waitCeiling || string(w.Reason) != "The network asked to wait 24 hours; the wait is cut to 24 hours" {
			t.Fatalf("%s %q", w.Until.Sub(waitT0), w.Reason)
		}
	})
	t.Run("a day of seconds is the ceiling, not cut words", func(t *testing.T) {
		s := slow(quota())
		s.kind, s.secs = waitSeconds, 86400-5
		w := settled(t, s, 0)
		if w.Until.Sub(waitT0) != waitCeiling || strings.Contains(string(w.Reason), "cut") {
			t.Fatalf("%s %q", w.Until.Sub(waitT0), w.Reason)
		}
	})
	t.Run("reset", func(t *testing.T) {
		s := slow(quota())
		s.who, s.kind, s.at = "Mastodon", waitReset, waitT0.Add(time.Hour)
		w := settled(t, s, 0)
		if w.Until.Sub(waitT0) != time.Hour+waitMargin || !strings.HasPrefix(string(w.Reason), "Mastodon's limit resets at ") {
			t.Fatalf("%s %q", w.Until.Sub(waitT0), w.Reason)
		}
	})
	t.Run("midnight", func(t *testing.T) {
		s := dayWait(quota())
		var sd *slowDown
		if !errors.As(s, &sd) {
			t.Fatal("not a slow-down")
		}
		sd.who = "LinkedIn"
		w := settled(t, sd, 0)
		if !w.Until.Equal(time.Date(2026, 12, 29, 0, 0, 5, 0, time.UTC)) || string(w.Reason) != "LinkedIn's daily limit resets at midnight UTC" {
			t.Fatalf("%v %q", w.Until, w.Reason)
		}
	})
	t.Run("backoff has no margin", func(t *testing.T) {
		s := slow(quota())
		s.who = "Bluesky"
		w := settled(t, s, 9)
		if d := w.Until.Sub(waitT0); d != backoffCap {
			t.Fatalf("wait %s", d)
		}
		if string(w.Reason) != "Bluesky asked to slow down; trying again in 6 hours" {
			t.Fatalf("reason %q", w.Reason)
		}
	})
	t.Run("a nameless network", func(t *testing.T) {
		s := slow(quota())
		s.kind, s.secs = waitSeconds, 60
		if r := string(settled(t, s, 0).Reason); r != "The network asked to wait 60 seconds" {
			t.Fatalf("reason %q", r)
		}
	})
}

func TestBackoffNineDoublings(t *testing.T) {
	// 5 minutes doubled 9 times is past the cap; 6 is not
	if got := backoff(9, false); got != backoffCap {
		t.Fatalf("9: %s", got)
	}
	if got := backoff(6, true); got < 320*time.Minute || got > backoffCap {
		t.Fatalf("6 long: %s", got)
	}
}

func TestQuotaWaitKeepsOtherErrors(t *testing.T) {
	plain := errors.New("x")
	if quotaWait(plain, "why") != plain || dayWait(plain) != plain {
		t.Fatal("a plain error was wrapped")
	}
	var sd *slowDown
	if err := quotaWait(quota(), "why"); !errors.As(err, &sd) || !sd.long || sd.why != "why" {
		t.Fatalf("quota wait %+v", sd)
	}
}

func TestSlowDownTakesTheNetworksSeconds(t *testing.T) {
	var sd *slowDown
	if !errors.As(SlowDown("telegram", time.Minute), &sd) {
		t.Fatal("not a slow-down")
	}
	if w := settled(t, sd, 0); w.Until.Sub(waitT0) != time.Minute+waitMargin {
		t.Fatalf("a minute: %s", w.Until.Sub(waitT0))
	}
	if !errors.As(SlowDown("telegram", 0), &sd) {
		t.Fatal("not a slow-down")
	}
	if w := settled(t, sd, 0); w.Until.Sub(waitT0) < backoffFirst {
		t.Fatalf("no time: %s, want the backoff", w.Until.Sub(waitT0))
	}
}
