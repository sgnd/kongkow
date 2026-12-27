package dest

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// joined puts the parts back together: each counter taken off, then the
// recorded runs between them.
func joined(ch *Chain) string {
	var b strings.Builder
	for i, p := range ch.Bare {
		b.WriteString(p)
		b.WriteString(ch.Joins[i])
	}
	return b.String()
}

func codeIs(t *testing.T, err error, code string) {
	t.Helper()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error %v, want code %s", err, code)
	}
}

func words(n int, w string) string { return strings.TrimSpace(strings.Repeat(w+" ", n)) }

// 1. Every part fits by the channel's rule, no link or mention is cut, and
// the parts give the text back byte for byte.
func TestSplitPartsFitAndJoinBack(t *testing.T) {
	sky := &store.Channel{Name: "sky", Provider: store.Bluesky}
	toot := &store.Channel{Name: "toot", Provider: store.Mastodon}
	th := &store.Channel{Name: "th", Provider: store.Threads}
	link := "https://example.com/a/very/long/path/that/stays/whole?x=1"
	texts := map[string]string{
		"paragraphs":  words(30, "alpha") + "\n\n" + words(30, "beta") + "\n\n" + words(30, "gamma"),
		"sentences":   strings.Repeat("This is one sentence. ", 40) + "End!",
		"long word":   strings.Repeat("x", 700),
		"link":        words(55, "word") + " " + link + " " + words(40, "more"),
		"mention":     words(57, "word") + " @friend.bsky.social and #hashtag " + words(40, "more"),
		"emoji":       strings.Repeat("🙂 ok ", 150),
		"cjk":         strings.Repeat("今日は良い天気です。", 80),
		"cjk bang":    strings.Repeat("すごい！", 200),
		"ellipsis":    strings.Repeat("and then… ", 80),
		"line breaks": strings.Repeat("line one\n", 80),
	}
	for _, d := range []*store.Channel{sky, toot, th} {
		limit, _, _ := publishLimits(d.Provider)
		for name, text := range texts {
			for _, counter := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/%v", d.Provider, name, counter), func(t *testing.T) {
					ch, err := SplitChain(d, Content{Body: text}, ChainOptions{NoCounter: !counter})
					if err != nil {
						t.Fatal(err)
					}
					if got := joined(ch); got != text {
						t.Fatalf("joined text differs:\n got %q\nwant %q", got, text)
					}
					for i, p := range ch.Parts {
						if n := textLength(d, p); n > limit {
							t.Errorf("part %d counts %d of %d", i+1, n, limit)
						}
						if strings.TrimSpace(ch.Bare[i]) == "" {
							t.Errorf("part %d is blank", i+1)
						}
					}
					for _, keep := range []string{link, "@friend.bsky.social", "#hashtag"} {
						if strings.Contains(text, keep) && !strings.Contains(strings.Join(ch.Parts, "\x00"), keep) {
							t.Errorf("%s was cut", keep)
						}
					}
				})
			}
		}
	}
}

// Limit minus one, limit and limit plus one, by each channel's own rule.
func TestSplitAtTheLimit(t *testing.T) {
	for _, tc := range []struct {
		d    *store.Channel
		unit string // one counted character
	}{
		{&store.Channel{Name: "sky", Provider: store.Bluesky}, "é"},
		{&store.Channel{Name: "toot", Provider: store.Mastodon}, "a"},
		{&store.Channel{Name: "th", Provider: store.Threads}, "a"},
	} {
		limit, _, _ := publishLimits(tc.d.Provider)
		for _, n := range []int{limit - 1, limit, limit + 1} {
			text := strings.Repeat(tc.unit, n)
			ch, err := SplitChain(tc.d, Content{Body: text}, ChainOptions{})
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if n > limit {
				want = 2
			}
			if len(ch.Parts) != want {
				t.Errorf("%s %d: %d parts, want %d", tc.d.Provider, n, len(ch.Parts), want)
			}
			if want == 1 && ch.Parts[0] != text {
				t.Errorf("%s %d: a post that fits got %q", tc.d.Provider, n, ch.Parts[0])
			}
			if joined(ch) != text {
				t.Errorf("%s %d: joined text differs", tc.d.Provider, n)
			}
		}
	}
	// Threads counts every non-ASCII character by its bytes
	th := &store.Channel{Name: "th", Provider: store.Threads}
	ch, err := SplitChain(th, Content{Body: strings.Repeat("é", 251)}, ChainOptions{})
	if err != nil || len(ch.Parts) != 2 {
		t.Fatalf("threads é x251: %v %v", ch, err)
	}
}

// The cut prefers a paragraph end, then a sentence end, then a space.
func TestSplitPrefersParagraphsThenSentences(t *testing.T) {
	d := &store.Channel{Name: "toot", Provider: store.Mastodon}
	first := words(40, "one") + ". Second sentence here"
	text := first + "\n\n" + words(100, "two")
	ch, err := SplitChain(d, Content{Body: text}, ChainOptions{NoCounter: true})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Bare[0] != first || ch.Joins[0] != "\n\n" {
		t.Fatalf("part 1 %q join %q", ch.Bare[0], ch.Joins[0])
	}
	text = strings.Repeat("Short one. ", 30) + words(100, "x")
	ch, err = SplitChain(d, Content{Body: text}, ChainOptions{NoCounter: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(ch.Bare[0], ".") {
		t.Fatalf("part 1 ends %q", ch.Bare[0][len(ch.Bare[0])-10:])
	}
}

// A link longer than a part is refused, not cut.
func TestSplitRefusesALinkLongerThanAPart(t *testing.T) {
	d := &store.Channel{Name: "sky", Provider: store.Bluesky}
	_, err := SplitChain(d, Content{Body: "see https://example.com/" + strings.Repeat("a", 400)}, ChainOptions{})
	codeIs(t, err, "POST_TOO_LONG")
}

// 2. The counter: n goes from 9 to 10 and every part still fits;
// --no-counter gives none; a post that fits gets none.
func TestSplitCounter(t *testing.T) {
	d := &store.Channel{Name: "toot", Provider: store.Mastodon}
	// ten words of 494: " 1/1" leaves room for each, and " 10/10" just fits
	text := strings.Repeat(strings.Repeat("a", 494)+" ", 9) + strings.Repeat("a", 494)
	ch, err := SplitChain(d, Content{Body: text}, ChainOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Parts) < 10 {
		t.Fatalf("%d parts", len(ch.Parts))
	}
	n := len(ch.Parts)
	for i, p := range ch.Parts {
		if runeCount(p) > mastodonLimit {
			t.Errorf("part %d has %d", i+1, runeCount(p))
		}
		if !strings.HasSuffix(p, fmt.Sprintf(" %d/%d", i+1, n)) {
			t.Errorf("part %d ends %q", i+1, p[len(p)-8:])
		}
	}
	if joined(ch) != text {
		t.Fatal("joined text differs")
	}
	ch, err = SplitChain(d, Content{Body: text}, ChainOptions{NoCounter: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Parts) != 10 || strings.Contains(ch.Parts[0], "1/") {
		t.Fatalf("no counter: %d parts, %q", len(ch.Parts), ch.Parts[0][len(ch.Parts[0])-6:])
	}
	ch, err = SplitChain(d, Content{Body: "short"}, ChainOptions{})
	if err != nil || len(ch.Parts) != 1 || ch.Parts[0] != "short" {
		t.Fatalf("fits: %v %v", ch, err)
	}
}

// The signature goes at the end of the last part only, before the
// counter.
func TestSplitSignatureOnTheLastPartOnly(t *testing.T) {
	d := &store.Channel{Name: "sky", Provider: store.Bluesky, Signature: "-- my signature line"}
	body := words(100, "word") + "\n\n" + d.Signature
	ch, err := SplitChain(d, Content{Body: body}, ChainOptions{Signature: d.Signature})
	if err != nil {
		t.Fatal(err)
	}
	last := len(ch.Parts) - 1
	for i, p := range ch.Parts {
		has := strings.Contains(p, "signature")
		if has != (i == last) {
			t.Errorf("part %d: signature %v: %q", i+1, has, p)
		}
	}
	if !strings.HasSuffix(ch.Parts[last], d.Signature+fmt.Sprintf(" %d/%d", last+1, last+1)) {
		t.Errorf("last part %q", ch.Parts[last])
	}
}

// 3. --break: a line equal to TEXT splits and is not sent; TEXT inside a
// longer line does not; --- without --break is text.
func TestSplitAtBreakLines(t *testing.T) {
	d := &store.Channel{Name: "toot", Provider: store.Mastodon}
	text := "first part\n---\nsecond --- part\n  ---  \nthird"
	ch, err := SplitChain(d, Content{Body: text}, ChainOptions{Break: "---"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"first part 1/3", "second --- part 2/3", "third 3/3"}
	if strings.Join(ch.Parts, "|") != strings.Join(want, "|") {
		t.Fatalf("parts %q", ch.Parts)
	}
	if joined(ch) != text {
		t.Fatalf("joined %q", joined(ch))
	}
	ch, err = SplitChain(d, Content{Body: text}, ChainOptions{})
	if err != nil || len(ch.Parts) != 1 || ch.Parts[0] != text {
		t.Fatalf("without --break: %q %v", ch.Parts, err)
	}
	_, err = SplitChain(d, Content{Body: "a\n---\n---\nb"}, ChainOptions{Break: "---"})
	codeIs(t, err, "USAGE")
	_, err = SplitChain(d, Content{Body: "a\n---\n" + strings.Repeat("b", 600)}, ChainOptions{Break: "---"})
	codeIs(t, err, "POST_TOO_LONG")
	if !strings.Contains(err.Error(), "part 2") {
		t.Fatalf("error does not name the part: %v", err)
	}
}

func TestCheckBreak(t *testing.T) {
	for _, bad := range []string{"", "   ", "a\nb", strings.Repeat("x", 33), "a\tb", "x\u202e"} {
		codeIs(t, CheckBreak(bad), "USAGE")
	}
	for _, good := range []string{"---", "x", strings.Repeat("y", 32), "🧵"} {
		if err := CheckBreak(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

// 4. A text that needs 26 parts is refused.
func TestSplitRefusesMoreThan25Parts(t *testing.T) {
	d := &store.Channel{Name: "sky", Provider: store.Bluesky}
	_, err := SplitChain(d, Content{Body: words(26*60, "abcd")}, ChainOptions{})
	codeIs(t, err, "POST_TOO_LONG")
	if !strings.Contains(err.Error(), "at most 25 parts") {
		t.Fatalf("err %v", err)
	}
	var parts []string
	for range 26 {
		parts = append(parts, "x")
	}
	_, err = SplitChain(d, Content{Body: strings.Join(parts, "\n--\n")}, ChainOptions{Break: "--"})
	codeIs(t, err, "POST_TOO_LONG")
}

// Threads: at most 5 unique links in each part.
func TestSplitThreadsLinksPerPart(t *testing.T) {
	d := &store.Channel{Name: "th", Provider: store.Threads}
	var ls []string
	for i := range 6 {
		ls = append(ls, fmt.Sprintf("https://e%d.example", i))
	}
	_, err := SplitChain(d, Content{Body: strings.Join(ls, " ") + "\n~\nok"}, ChainOptions{Break: "~"})
	codeIs(t, err, "TOO_MANY_LINKS")
	if !strings.Contains(err.Error(), "part 1") {
		t.Fatalf("err %v", err)
	}
}
