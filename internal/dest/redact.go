package dest

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/sgnd/kongkow/internal/redact"
)

// Redact hides a Telegram bot token in s (see redact.Token).
func Redact(s string) string { return redact.Token(s) }

// scrubErr makes the error of one API call safe to print and save. The address
// in it, which Go copies from the request, becomes address, and secret is
// hidden in the rest of the text. Every API call returns through it.
func scrubErr(err error, address, secret string) error {
	var ue *url.Error
	noAnswer := false
	if errors.As(err, &ue) {
		ue.URL = address
		if ue.Op == "parse" { // the reason quotes a piece of the address
			ue.Err = errors.New("the saved token or the address holds a character that is not allowed")
		} else {
			noAnswer = true
		}
	}
	clean := hideErr(err, secret)
	if noAnswer {
		return &unreachable{clean.Error()}
	}
	return clean
}

// ErrUnreachable is what errors.Is reports for a call that got no answer from
// the service: no network, a timeout, a refused connection. It says nothing
// about the token.
var ErrUnreachable = errors.New("no answer from the service")

// unreachable carries the cleaned text of such an error. It does not wrap the
// original, which may still hold the token.
type unreachable struct{ msg string }

func (e *unreachable) Error() string        { return e.msg }
func (e *unreachable) Is(target error) bool { return target == ErrUnreachable }

// minSecret is the shortest value hideErr hides: a shorter one is no secret,
// and hiding it would spoil the message.
const minSecret = 6

// hideErr returns err, or an error with the same text minus secret when the
// text holds it. The new error does not wrap err, which still holds it.
func hideErr(err error, secret string) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	if len(secret) >= minSecret {
		quoted := strconv.Quote(secret)
		for _, form := range []string{secret, quoted[1 : len(quoted)-1], url.PathEscape(secret), (&url.URL{Path: secret}).EscapedPath()} {
			s = strings.ReplaceAll(s, form, "<redacted>")
		}
	}
	if s = Redact(s); s != err.Error() {
		return errors.New(s)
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
