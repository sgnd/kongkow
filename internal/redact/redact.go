// Package redact hides secrets in text that may come from an error.
package redact

import "regexp"

// botToken matches the token part of a Telegram bot URL, /bot<digits>:<secret>,
// with whatever stands before the digits, up to the next slash, quote or
// space, so all of it is hidden. A backslash counts only together with the
// character after it and never with a quote, so text inside JSON stays valid.
var botToken = regexp.MustCompile(`(/bot)(?:[^/\s"\\]|\\[^"])*?[0-9]+:(?:[^/\s"\\]|\\[^"])+`)

// Token hides a Telegram bot token in s. Telegram puts the token in the URL
// path, and Go prints the whole URL of a failed request, so any text that
// came from an error may hold one.
func Token(s string) string {
	return botToken.ReplaceAllString(s, "${1}<redacted>")
}
