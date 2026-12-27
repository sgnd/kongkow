package dest

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/sgnd/kongkow/internal/redact"
)

// Redact hides a Telegram bot token in s (see redact.Token).
func Redact(s string) string { return redact.Token(s) }

// scrubErr makes the error of one API call safe to print and save. The address
// in it, which Go copies from the request, becomes address, and each secret is
// hidden in the rest of the text. Every API call returns through it. A
// service's own message is hidden earlier, by hide, before it is quoted.
func scrubErr(err error, address string, secrets ...string) error {
	if s := asSlow(err); s != nil { // a complete answer: its type stays;
		s.err = s.err.Map(Redact) // the mappers hid the secrets in its text
		return s
	}
	var ue *url.Error
	var noAnswer *unreachable
	if errors.As(err, &ue) {
		ue.URL = address
		if ue.Op == "parse" { // the reason quotes a piece of the address
			ue.Err = errors.New("the saved token or the address holds a character that is not allowed")
		} else {
			var op *net.OpError
			var dns *net.DNSError
			noAnswer = &unreachable{timeout: ue.Timeout(), cancelled: errors.Is(ue.Err, context.Canceled),
				dial: errors.As(ue.Err, &dns) || errors.As(ue.Err, &op) && op.Op == "dial"}
		}
	}
	// A timeout while the body is read is not a *url.Error: Go reports it
	// as a plain error whose Timeout() is true.
	var te interface{ Timeout() bool }
	if noAnswer == nil && (ue == nil || ue.Op != "parse") && errors.As(err, &te) && te.Timeout() {
		noAnswer = &unreachable{timeout: true}
	}
	wasRefused := errors.Is(err, ErrRefused)
	clean := hideErr(err, secrets...)
	switch {
	case noAnswer != nil:
		noAnswer.msg = clean.Error()
		return noAnswer
	case wasRefused && !errors.Is(clean, ErrRefused):
		return &refused{clean}
	}
	return clean
}

var (
	// ErrUnreachable is what errors.Is reports for a call that got no answer
	// from the service: no network, a timeout, a refused connection. It says
	// nothing about the token.
	ErrUnreachable = errors.New("no answer from the service")
	// ErrTimeout is what errors.Is reports for a call whose answer did not
	// come in time. Such a call is ErrUnreachable too.
	ErrTimeout = errors.New("the service did not answer in time")
	// ErrRefused is what errors.Is reports for a call the service answered
	// with a refusal: an HTTP status that is not 2xx, or Telegram's "ok":
	// false.
	ErrRefused = errors.New("the service refused the call")
)

// errNotSent is what errors.Is reports for a call that failed before its
// request went out: the connection was never made.
var errNotSent = errors.New("the request did not go out")

// unreachable carries the cleaned text of such an error. It does not wrap the
// original, which may still hold the token.
type unreachable struct {
	msg                string
	timeout, cancelled bool
	// dial: the connection was never made, so no request went out
	dial bool
}

func (e *unreachable) Error() string { return e.msg }
func (e *unreachable) Is(target error) bool {
	switch target {
	case ErrUnreachable:
		return true
	case ErrTimeout:
		return e.timeout
	case context.Canceled:
		return e.cancelled
	case errNotSent:
		return e.dial
	}
	return false
}

// refused is a service's refusal: its text, kongkow's words and the
// service's message with every secret hidden.
type refused struct{ error }

func (e *refused) Unwrap() error        { return e.error }
func (e *refused) Is(target error) bool { return target == ErrRefused }

// redacted is an error's text with a secret taken out. It does not wrap
// the error, which still holds the secret.
type redacted struct{ msg string }

func (e *redacted) Error() string { return e.msg }

// minSecret is the shortest value hide hides: a shorter one is no secret,
// and hiding it would spoil the message.
const minSecret = 6

// hide takes every secret, and any Telegram bot token, out of s. Text from
// outside goes through it before it is quoted: a quoted secret is escaped,
// and hiding the raw form would then miss it.
func hide(s string, secrets ...string) string {
	for _, secret := range secrets {
		if len(secret) < minSecret {
			continue
		}
		quoted := strconv.Quote(secret)
		for _, form := range []string{secret, quoted[1 : len(quoted)-1], url.PathEscape(secret), (&url.URL{Path: secret}).EscapedPath()} {
			s = strings.ReplaceAll(s, form, "<redacted>")
		}
	}
	return Redact(s)
}

// hideErr returns err, or an error with the same text minus the secrets when
// the text holds one. The new error does not wrap err, which still holds it.
func hideErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	if s := hide(err.Error(), secrets...); s != err.Error() {
		return &redacted{s}
	}
	return err
}

// sameHostHTTPS returns link when it is an https address on the same host as
// base, and "" otherwise: a server's answer must not send people elsewhere.
func sameHostHTTPS(base, link string) string {
	b, err1 := url.Parse(base)
	l, err2 := url.Parse(link)
	if err1 != nil || err2 != nil || l.Scheme != "https" || l.User != nil || l.Host == "" || !strings.EqualFold(l.Host, b.Host) {
		return ""
	}
	return link
}
