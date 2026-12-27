package dest

import (
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// A send the network refused with a clear "slow down"
// (docs/design/retry-waiting.md): the item waits, and goes again after
// the time the network gave, or after a backoff when it gave none. Only
// a complete answer makes one; a lost answer stays unknown.
//
// Where each network's wait comes from, in order:
//
//	telegram   429 with parameters.retry_after; else the backoff
//	mastodon   429: Retry-After, X-RateLimit-Reset; else the backoff
//	bluesky    429: Retry-After, ratelimit-reset; else the backoff
//	facebook   codes 4, 17, 32, 613, 80001, a 429, Kongkow's stop at 95%:
//	           estimated_time_to_regain_access; else the backoff
//	instagram  codes 4, 17, 613, 80002, a 429: the instagram entry of the
//	           usage header; subcode 2207042 and Kongkow's quota read: the
//	           backoff with the 1-hour floor
//	threads    codes 4, 17, 341, a 429: the usage header; Kongkow's quota
//	           read: the backoff with the 1-hour floor
//	linkedin   429: Retry-After; else midnight UTC when Kongkow's own day
//	           count is spent, the backoff when it is not
//	file       never waits
//
// Every other network answers a 429, or a 503 with Retry-After, through
// rawSlow.

const (
	// waitHeaderMax is the longest header value read.
	waitHeaderMax = 64
	// waitMargin is added to any time a network gives.
	waitMargin = 5 * time.Second
	// waitFloor and waitCeiling bound every wait from now.
	waitFloor   = 30 * time.Second
	waitCeiling = 24 * time.Hour
	// backoffFirst doubles with each slow-down in a row, up to backoffCap;
	// a quota over 24 hours waits at least backoffLong.
	backoffFirst = 5 * time.Minute
	backoffCap   = 6 * time.Hour
	backoffLong  = time.Hour
	// WaitsCap is the slow-down in a row at which a part and its item
	// fail; a person's `schedule retry` grants as many again.
	WaitsCap = 5
	// telegramWaitMax is the largest retry_after read, in seconds.
	telegramWaitMax = 86400
)

// waitKind is where the time of a wait came from.
type waitKind int

const (
	waitBackoff  waitKind = iota // the network gave no time
	waitSeconds                  // a number of seconds to wait
	waitDate                     // a time to wait until (Retry-After as a date)
	waitReset                    // the time the network's limit resets
	waitMeta                     // Meta's estimated minutes
	waitMidnight                 // LinkedIn's day, which ends at midnight UTC
)

// slowDown is a refusal the network gave as "slow down". Its error is
// QUOTA_REACHED, and errors.Is(err, ErrRefused) holds. settle fixes its
// time once the part's count of slow-downs is known.
type slowDown struct {
	err  *out.Error
	who  out.Said // the network as people name it: Telegram
	kind waitKind
	secs int64     // waitSeconds: seconds; waitMeta: minutes
	at   time.Time // waitDate, waitReset
	what out.Said  // waitMeta: what Meta throttles: Page, app, account
	why  out.Said  // waitBackoff: what was reached; "" is "<who> asked to slow down"
	long bool      // a quota over 24 hours: the backoff waits at least an hour

	until  time.Time
	reason out.Said
	capped bool // the WaitsCap-th slow-down in a row: the part failed
}

func (e *slowDown) Error() string        { return e.err.Error() }
func (e *slowDown) Unwrap() error        { return e.err }
func (e *slowDown) Is(target error) bool { return target == ErrRefused }

// slow makes e a slow-down whose time is the backoff until a reader
// finds one.
func slow(e *out.Error) *slowDown { return &slowDown{err: e} }

// SlowDown is a refusal of network that asks to wait after seconds, or
// for the backoff when after is 0. Stand-ins in tests make one as a
// network's mapper does.
func SlowDown(provider string, after time.Duration) error {
	s := slow(out.Errf(out.ExitRemote, "QUOTA_REACHED", "", "%s: too many requests (HTTP 429)", provider))
	s.who = networkName(provider)
	if after > 0 {
		s.kind, s.secs = waitSeconds, int64(after/time.Second)
	}
	return s
}

// asSlow is the slow-down in err, or nil.
func asSlow(err error) *slowDown {
	for ; err != nil; err = errors.Unwrap(err) {
		if s, ok := err.(*slowDown); ok {
			return s
		}
	}
	return nil
}

// Wait is what a slow-down left: when the part may go again, the plain
// reason, and whether it was the last one allowed in a row.
type Wait struct {
	Until  time.Time
	Reason out.Said
	Capped bool
}

// WaitOf is the wait in err: ok is false when err is not a slow-down, or
// one not yet settled by SendOnce.
func WaitOf(err error) (Wait, bool) {
	s := asSlow(err)
	if s == nil || s.until.IsZero() {
		return Wait{}, false
	}
	return Wait{Until: s.until, Reason: s.reason, Capped: s.capped}, true
}

// networkName is provider p as people name it.
func networkName(p string) out.Said {
	switch p {
	case store.Telegram:
		return "Telegram"
	case store.Mastodon:
		return "Mastodon"
	case store.Bluesky:
		return "Bluesky"
	case store.Threads:
		return "Threads"
	case store.LinkedIn:
		return "LinkedIn"
	case store.Facebook:
		return "Facebook"
	case store.Instagram:
		return "Instagram"
	}
	return "The network"
}

// settle fixes the time and the reason of s at now, after waits
// slow-downs in a row before it.
func (s *slowDown) settle(now time.Time, waits int) {
	who := s.who
	if who == "" {
		who = "The network"
	}
	var until time.Time
	var reason out.Said
	switch s.kind {
	case waitSeconds:
		d := time.Duration(min(s.secs, int64(waitCeiling/time.Second)+1)) * time.Second
		until = now.Add(d)
		reason = out.Sayf("%s asked to wait %s", who, waitWords(d))
	case waitDate:
		until = laterOf(s.at, now)
		reason = out.Sayf("%s asked to wait until %s", who, out.Time(until, "15:04:05"))
	case waitReset:
		until = laterOf(s.at, now)
		reason = out.Sayf("%s's limit resets at %s", who, out.Time(until, "15:04:05"))
	case waitMeta:
		d := time.Duration(min(s.secs, int64(waitCeiling/time.Minute)+1)) * time.Minute
		until = now.Add(d)
		reason = out.Sayf("Meta throttles this %s for about %s", s.what, waitWords(d))
	case waitMidnight:
		y, m, d := now.UTC().Date()
		until = time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
		reason = out.Sayf("%s's daily limit resets at midnight UTC", who)
	default:
		wait := backoff(waits, s.long)
		until = now.Add(wait)
		why := out.Sayf("%s asked to slow down", who)
		if s.why != "" {
			why = s.why
		}
		reason = out.Sayf("%s; trying again in %s", why, waitWords(wait))
	}
	if s.kind != waitBackoff {
		until = until.Add(waitMargin)
	}
	if until.Before(now.Add(waitFloor)) {
		until = now.Add(waitFloor)
	}
	if until.After(now.Add(waitCeiling)) {
		until = now.Add(waitCeiling)
		reason = out.Sayf("%s; the wait is cut to 24 hours", reason)
	}
	s.until, s.reason = until.UTC(), reason
	s.err = s.err.Until(s.until)
}

func laterOf(t, now time.Time) time.Time {
	if t.Before(now) {
		return now
	}
	return t
}

// backoff is the wait after n slow-downs in a row with no time from the
// network: 5 minutes doubled n times, at least an hour when long, at
// most backoffCap, with up to 10% more at random so items that waited
// together do not all go at once.
func backoff(n int, long bool) time.Duration {
	d := backoffCap
	if n < 10 {
		d = min(backoffFirst<<n, backoffCap)
	}
	if long {
		d = max(d, backoffLong)
	}
	d += time.Duration(rand.Int64N(int64(d)/10 + 1)) // not a secret: math/rand is enough
	return min(d, backoffCap)
}

// waitWords is d as people say it: 37 seconds, 12 minutes, 1 hour.
func waitWords(d time.Duration) out.Said {
	switch {
	case d == time.Second:
		return "1 second"
	case d < 2*time.Minute:
		return out.Sayf("%d seconds", int64(d/time.Second))
	case d < 2*time.Hour:
		return out.Sayf("%d minutes", int64(d/time.Minute))
	}
	h, m := int64(d/time.Hour), int64(d%time.Hour/time.Minute)
	switch {
	case h == 1 && m == 0:
		return "1 hour"
	case m == 0:
		return out.Sayf("%d hours", h)
	case h == 1:
		return out.Sayf("1 hour %d minutes", m)
	}
	return out.Sayf("%d hours %d minutes", h, m)
}

// --- readers of the time a network gives; each value is untrusted ---

// waitDigits reads a header value of digits only, no sign, into an int64
// with an overflow check. ok is false for anything else.
func waitDigits(v string) (int64, bool) {
	if v == "" || len(v) > waitHeaderMax {
		return 0, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil
}

// fromHeader reads the time of an HTTP answer: Retry-After as seconds or
// an HTTP date (RFC 9110, 10.2.3); else Mastodon's X-RateLimit-Reset, an
// ISO 8601 time; else Bluesky's ratelimit-reset, a Unix time when it is
// 1,000,000,000 or more and seconds from now when smaller. Nothing
// readable leaves the backoff.
func (s *slowDown) fromHeader(h http.Header, now time.Time) {
	if s.fromRetryAfter(h) {
		return
	}
	if v := strings.TrimSpace(h.Get("X-RateLimit-Reset")); v != "" && len(v) <= waitHeaderMax {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			s.kind, s.at = waitReset, t
			return
		}
	}
	if n, ok := waitDigits(strings.TrimSpace(h.Get("ratelimit-reset"))); ok {
		s.kind = waitReset
		if n >= 1_000_000_000 {
			s.at = time.Unix(min(n, math.MaxInt64/2), 0)
		} else {
			s.at = now.Add(time.Duration(n) * time.Second)
		}
	}
}

// fromRetryAfter reads Retry-After as seconds or an HTTP date, and says
// whether it could.
func (s *slowDown) fromRetryAfter(h http.Header) bool {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" || len(v) > waitHeaderMax {
		return false
	}
	if n, ok := waitDigits(v); ok {
		s.kind, s.secs = waitSeconds, n
		return true
	}
	if t, err := http.ParseTime(v); err == nil {
		s.kind, s.at = waitDate, t
		return true
	}
	return false
}

// dayWait is refusal e of a LinkedIn send past Kongkow's own count of
// the day's calls: a slow-down until the next midnight UTC, when the
// count resets.
func dayWait(e error) error {
	var oe *out.Error
	if !errors.As(e, &oe) {
		return e
	}
	s := slow(oe)
	s.kind = waitMidnight
	return s
}

// fromTelegram reads Telegram's parameters.retry_after: a JSON integer of
// seconds, 0 to 86,400. Anything else leaves the backoff.
func (s *slowDown) fromTelegram(raw json.RawMessage) {
	n, ok := waitDigits(strings.TrimSpace(string(raw)))
	if !ok || n > telegramWaitMax {
		return
	}
	s.kind, s.secs = waitSeconds, n
}

// fromMeta reads estimated_time_to_regain_access, in minutes, from Meta's
// X-Business-Use-Case-Usage header: the highest across its entries, or
// across those of type typ when typ is set. what names what Meta
// throttles. Nothing readable leaves the backoff.
func (s *slowDown) fromMeta(h http.Header, typ string, what out.Said) {
	if m, ok := metaRegain(h.Get("X-Business-Use-Case-Usage"), typ); ok {
		s.kind, s.secs, s.what = waitMeta, m, what
	}
}

// metaRegain is the highest estimated_time_to_regain_access in the usage
// header v, in minutes.
func metaRegain(v, typ string) (int64, bool) {
	if v == "" || len(v) > 8<<10 {
		return 0, false
	}
	var m map[string][]struct {
		Type   string          `json:"type"`
		Regain json.RawMessage `json:"estimated_time_to_regain_access"`
	}
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		return 0, false
	}
	best, found := int64(0), false
	for _, list := range m {
		for _, e := range list {
			if typ != "" && e.Type != typ {
				continue
			}
			if n, ok := waitDigits(string(e.Regain)); ok {
				best, found = max(best, n), true
			}
		}
	}
	return best, found
}

// rawSlow is the slow-down of an answer to a network without its own
// mapper (Mastodon, Bluesky): a 429, or a 503 with Retry-After. nil for
// any other answer.
func rawSlow(status int, h http.Header, e *out.Error) *slowDown {
	if status != http.StatusTooManyRequests && (status != http.StatusServiceUnavailable || h.Get("Retry-After") == "") {
		return nil
	}
	s := slow(e)
	s.fromHeader(h, chainNow())
	return s
}

// quotaWait is refusal e of a send past a 24-hour quota Kongkow read
// itself (Threads, Instagram): a slow-down with the backoff of at least
// an hour, as the window moves and has no reset time. why says what is
// used up.
func quotaWait(e error, why out.Said) error {
	var oe *out.Error
	if !errors.As(e, &oe) {
		return e
	}
	s := slow(oe)
	s.long, s.why = true, why
	return s
}
