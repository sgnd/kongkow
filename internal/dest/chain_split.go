package dest

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// How a long post is cut into the parts of a thread chain
// (docs/design/thread-chains.md, "How Kongkow splits"). Everything here is
// pure: no network, no store.

// MaxParts is the most parts one chain holds: Kongkow's own cap, to bound
// the calls of one command.
const MaxParts = 25

// breakMost is the most runes a --break line holds.
const breakMost = 32

// ChainOptions are a chain's choices from the command line.
type ChainOptions struct {
	// Break is the line that ends a part; "" lets Kongkow split by itself.
	Break string
	// NoCounter leaves out the " 1/4" at the end of each part.
	NoCounter bool
	// Signature is the channel's signature at the end of the text: it is
	// never cut, so it goes whole on the last part.
	Signature string
}

// Chain is a text cut into parts.
type Chain struct {
	// Parts is what each part sends, its counter included.
	Parts []string
	// Bare is each part without its counter.
	Bare []string
	// Joins is the run cut out after each part: blanks at a cut, the break
	// line with its line ends, "" between two runes. Bare and Joins in
	// turn give the text back byte for byte.
	Joins []string
}

// CanChain says whether a channel of provider p can send a thread chain.
func CanChain(p string) bool {
	return p == store.Bluesky || p == store.Mastodon || p == store.Threads
}

// CheckBreak checks a --break TEXT: one line of 1 to 32 runes, not blank,
// with no control character and no character that reorders text.
func CheckBreak(s string) error {
	n := utf8.RuneCountInString(s)
	switch {
	case strings.TrimSpace(s) == "":
		return out.Usage("--break needs the text of a line, like ---")
	case n > breakMost:
		return out.Usage("--break holds %d characters; at most %d", n, breakMost)
	case !utf8.ValidString(s):
		return out.Usage("--break is not valid UTF-8")
	}
	for _, r := range s {
		if unicode.IsControl(r) || reorders(r) {
			return out.Usage("--break must be one line with no control characters")
		}
	}
	return nil
}

// reorders says whether r changes the direction of the text around it.
func reorders(r rune) bool {
	return r == '\u200e' || r == '\u200f' || r == '\u061c' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}

// SplitChain cuts the text c sends to d into the parts of a chain and
// checks each one: its length with its counter by d's own rule, and on
// Threads its links. A text that fits in one part, without --break, is one
// part with no counter.
func SplitChain(d *store.Channel, c Content, o ChainOptions) (*Chain, error) {
	limit, _, _ := publishLimits(d.Provider)
	if !CanChain(d.Provider) || limit == 0 {
		return nil, NoChain(d)
	}
	text := postText(d, c)
	length := func(s string) int { return textLength(d, s) }
	var ch Chain
	var err error
	switch {
	case o.Break != "":
		ch.Bare, ch.Joins, err = splitBreak(text, strings.TrimSpace(o.Break))
	case length(text) <= limit:
		ch.Bare, ch.Joins = []string{text}, []string{""}
	default:
		ch.Bare, ch.Joins, err = splitFit(text, limit, length, !o.NoCounter, protected(text, o.Signature))
	}
	if err != nil {
		return nil, err
	}
	n := len(ch.Bare)
	if n > MaxParts {
		return nil, out.Errf(out.ExitUsage, "POST_TOO_LONG",
			"shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`",
			"the post needs %d parts on channel %s, and a chain holds at most %d parts", n, store.ShowName(d.Name), MaxParts)
	}
	for i, b := range ch.Bare {
		p := b
		if n > 1 && !o.NoCounter {
			p += counter(i+1, n)
		}
		if err := CheckPartLength(d, p, i+1, n); err != nil {
			return nil, err
		}
		if err := checkPartLinks(d, p, i+1, n); err != nil {
			return nil, err
		}
		ch.Parts = append(ch.Parts, p)
	}
	return &ch, nil
}

// NoChain is the refusal of --thread on a channel whose network has no
// reply chain.
func NoChain(d *store.Channel) error {
	return out.Usage("%s has no reply chain; leave out --thread or this channel (%s)", d.Provider, store.ShowName(d.Name))
}

// counter is the " 1/4" at the end of part i of n.
func counter(i, n int) string { return " " + strconv.Itoa(i) + "/" + strconv.Itoa(n) }

// CheckPartLength says whether part n of total, as sent (its counter and,
// on the last part, the signature included), fits d's text limit, counted
// by d's own rule.
func CheckPartLength(d *store.Channel, part string, n, total int) error {
	limit, _, _ := publishLimits(d.Provider)
	if got := textLength(d, part); limit > 0 && got > limit {
		return out.Errf(out.ExitUsage, "POST_TOO_LONG",
			"shorten that part with `kongkow post edit NAME`, or move its break line",
			"%s allows %d; part %d of %d counts %d (channel %s)", d.Provider, limit, n, total, got, store.ShowName(d.Name))
	}
	return nil
}

// checkPartLinks refuses a Threads part with more unique links than
// Threads takes.
func checkPartLinks(d *store.Channel, part string, n, total int) error {
	if d.Provider != store.Threads {
		return nil
	}
	if got := len(uniqueLinks(part)); got > threadsLinks {
		return out.Errf(out.ExitUsage, "TOO_MANY_LINKS", "remove links with `kongkow post edit NAME`, or move a break line",
			"threads takes at most %d unique links in a post; part %d of %d has %d (channel %s)", threadsLinks, n, total, got, store.ShowName(d.Name))
	}
	return nil
}

// splitBreak cuts text at every line that equals brk once its blanks at
// both ends are trimmed. The line and its line ends are not sent.
func splitBreak(text, brk string) (bare, joins []string, err error) {
	pos, start := 0, 0
	for {
		end := len(text)
		if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
			end = start + i
		}
		if strings.TrimSpace(text[start:end]) == brk {
			from := max(start-1, pos) // the line end before the break line
			if start == 0 {
				from = 0
			}
			to := min(end+1, len(text))
			bare, joins = append(bare, text[pos:from]), append(joins, text[from:to])
			pos = to
		}
		if end == len(text) {
			break
		}
		start = end + 1
	}
	bare, joins = append(bare, text[pos:]), append(joins, "")
	for i, b := range bare {
		if strings.TrimSpace(b) == "" {
			return nil, nil, out.Usage("part %d is empty: two --break lines in a row, or one at the start or the end of the post", i+1)
		}
	}
	return bare, joins, nil
}

// splitFit fills each part greedily. With the counter on, each part is
// filled to the limit minus the counter of the final n: split with room
// for " 1/1", then again with room for the n that came out, until n stays.
// More room for the counter never gives fewer parts, so n only grows.
func splitFit(text string, limit int, length func(string) int, withCounter bool, keep [][2]int) (bare, joins []string, err error) {
	n := 1
	for {
		room := limit
		if withCounter {
			room -= length(counter(n, n))
		}
		bare, joins, err = fill(text, room, length, keep)
		if err != nil || !withCounter || len(bare) <= n || len(bare) > MaxParts {
			return bare, joins, err
		}
		n = len(bare)
	}
}

// fill cuts text into parts of at most room each: at the last paragraph
// end that fits, else the last sentence end, else the last blank, else
// between two runes. No cut falls inside a span of keep.
func fill(text string, room int, length func(string) int, keep [][2]int) (bare, joins []string, err error) {
	pos := 0
	for pos < len(text) {
		if length(text[pos:]) <= room {
			bare, joins = append(bare, text[pos:]), append(joins, "")
			break
		}
		cut, next := bestCut(text, pos, fitEnd(text, pos, room, length), keep)
		if cut <= pos {
			return nil, nil, out.Errf(out.ExitUsage, "POST_TOO_LONG",
				"shorten the link, mention or signature, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`",
				"a link, a mention, a hashtag or the signature is longer than one part")
		}
		bare, joins = append(bare, text[pos:cut]), append(joins, text[cut:next])
		pos = next
	}
	// blanks at the end of the text are no part of the last part
	if last := len(bare) - 1; last >= 0 {
		trimmed := strings.TrimRightFunc(bare[last], unicode.IsSpace)
		joins[last] = bare[last][len(trimmed):] + joins[last]
		bare[last] = trimmed
	}
	return bare, joins, nil
}

// fitEnd is the largest rune boundary e after pos where text[pos:e] fits
// in room. length adds up rune by rune for every network that chains.
func fitEnd(text string, pos, room int, length func(string) int) int {
	used, e := 0, pos
	for e < len(text) {
		_, size := utf8.DecodeRuneInString(text[e:])
		w := length(text[e : e+size])
		if used+w > room {
			break
		}
		used += w
		e += size
	}
	return e
}

// sentenceEnds end a sentence when a blank or the end follows; cjkEnds
// end one with nothing after them.
const (
	sentenceEnds = ".!?…"
	cjkEnds      = "。！？"
)

// bestCut picks where the part from pos ends, at most at limit, and where
// the next part starts.
func bestCut(text string, pos, limit int, keep [][2]int) (cut, next int) {
	var para, sentence, blank [2]int
	for i := pos; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if i > limit {
			break
		}
		if unicode.IsSpace(r) {
			j := i
			for j < len(text) {
				r2, s2 := utf8.DecodeRuneInString(text[j:])
				if !unicode.IsSpace(r2) {
					break
				}
				j += s2
			}
			if i > pos && !inside(i, keep) {
				run := text[i:j]
				before, _ := utf8.DecodeLastRuneInString(text[:i])
				switch {
				case strings.Count(run, "\n") >= 2:
					para = [2]int{i, j}
				case strings.ContainsRune(sentenceEnds+cjkEnds, before):
					sentence = [2]int{i, j}
				default:
					blank = [2]int{i, j}
				}
			}
			i = j
			continue
		}
		if e := i + size; strings.ContainsRune(cjkEnds, r) && e <= limit && !inside(e, keep) {
			sentence = [2]int{e, e}
		}
		i += size
	}
	for _, c := range [][2]int{para, sentence, blank} {
		if c[0] > pos {
			return c[0], c[1]
		}
	}
	// a word longer than a part: between two runes, before any kept span
	cut = limit
	for _, k := range keep {
		if k[0] < cut && cut < k[1] {
			cut = k[0]
		}
	}
	return cut, cut
}

// inside says whether a cut at i falls inside one of the spans.
func inside(i int, spans [][2]int) bool {
	for _, s := range spans {
		if s[0] < i && i < s[1] {
			return true
		}
	}
	return false
}

// tagRe finds a mention or a hashtag, which is never cut.
var tagRe = regexp.MustCompile(`[@#][\p{L}\p{N}_.:-]+`)

// protected are the spans of text no cut may fall in: links, mentions,
// hashtags, and the signature at the end.
func protected(text, signature string) [][2]int {
	var spans [][2]int
	for _, re := range []*regexp.Regexp{linkRe, tagRe} {
		for _, m := range re.FindAllStringIndex(text, -1) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	if signature != "" && strings.HasSuffix(text, signature) {
		spans = append(spans, [2]int{len(text) - len(signature), len(text)})
	}
	return spans
}
