package store

import (
	"regexp"

	"github.com/sgnd/kongkow/internal/out"
)

// nameRule is the rule for every name a person chooses (a secret, a
// destination, a post, a collection, a bookmark): 1 to 64 characters of
// a-z, 0-9, '-' and '_', starting with a letter or digit, as in
// docs/design/command-structure-v1.md. A name reaches notices, lists,
// doctor and logs, so it holds no control character, newline or escape.
var nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// CheckName refuses a name of noun that breaks the name rule.
func CheckName(noun, name string) error {
	if nameRule.MatchString(name) {
		return nil
	}
	return out.Usage("%s name %s: a name is 1 to 64 characters of a-z, 0-9, - and _, starting with a letter or digit", noun, out.Quote(name))
}

// ShowName is name as text output shows it. A name stored before the name
// rule may hold anything, so one that breaks the rule is shown by Quote.
func ShowName(name string) out.Said {
	if nameRule.MatchString(name) {
		return out.Sayf("%s", name) // a name of the rule is plain: Show leaves it bare
	}
	return out.Quote(name)
}
