package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// longWords is a text longer than text output shows of a value it cuts.
const longWords = "this is a long text that a person has to read to the very end, which stands here: the end"

// What a person must read is whole in the text form of every result: a
// warning, an error, a detail, a reason, and how an item ended.
func TestTextShowsWhatAPersonMustReadWhole(t *testing.T) {
	now := time.Now()
	item := func(status string) *store.Item {
		return &store.Item{ID: "sch_1", Post: "n1", Channel: "c", At: now, Status: status, Result: longWords,
			Parts: []store.Part{{N: 1, Status: store.PartWaiting, WaitUntil: now, Error: longWords}}}
	}
	post := &store.Post{Name: "n1", Body: "hi"}
	cases := []struct {
		name string
		r    out.Texter
	}{
		{"publish warning", publishResult{Post: "n1", Results: []publishRow{{Channel: "c", Status: store.Done, URL: "https://a.example/1", Warning: longWords}}}},
		{"publish detail", publishResult{Post: "n1", Results: []publishRow{{Channel: "c", Status: "would_publish", Detail: longWords}}}},
		{"publish error", publishResult{Post: "n1", Results: []publishRow{{Channel: "c", Status: store.Failed, Error: longWords}}}},
		{"test detail", testResult{Results: []testRow{{Channel: "c", OK: true, Detail: longWords}}}},
		{"test warning", testRow{Channel: "c", OK: true, Warning: longWords}},
		{"test error", testRow{Channel: "c", Error: longWords}},
		{"info warning", infoResult{Channel: "c", Info: &dest.Info{Warning: longWords}}},
		{"messages warning", messagesResult{Channel: "c", Messages: &dest.Messages{Warning: longWords}}},
		{"feed warning", feedResult{Channel: "c", Feed: &dest.Feed{Warning: longWords}}},
		{"feed content warning", feedResult{Channel: "c", Feed: &dest.Feed{Posts: []dest.FeedPost{{ContentWarning: longWords}}}}},
		{"comments skipped", commentsResult{Skipped: []skippedChannel{{Channel: "c", Provider: store.Bluesky, Reason: longWords}}}},
		{"doctor detail", doctorReport{Checks: []doctorCheck{{Name: "x", Detail: out.Sayf("%s", longWords)}}}},
		{"schedule list, failed", itemListResult{Items: []*store.Item{item(store.Failed)}}},
		{"schedule list, waiting", itemListResult{Items: []*store.Item{item(store.Waiting)}}},
		{"schedule start", roundResult{Ran: []*store.Item{item(store.Failed)}}},
		{"status, failed", statusResult{Failed: []*store.Item{item(store.Failed)}}},
		{"status, next", statusResult{Next: []*store.Item{item(store.Waiting)}}},
		{"audit error", auditResult{Entries: []auditEntry{{Seq: 1, Rec: map[string]any{"command": "post publish", "ok": false, "error": longWords}}}}},
		{"source list", sourceListResult{Sources: []sourceRow{{Name: "s", LastError: longWords}}}},
		{"source error", sourceResult{Source: "s", Status: "failed", Error: longWords}},
		{"source not sent", sourceResult{Source: "s", Status: "read", Posts: []sourcePost{{Post: "p", NotSent: []notSent{{Channel: "c", Reason: longWords}}}}}},
		{"source skipped", sourceResult{Source: "s", Status: "read", Skipped: []sourceSkip{{Title: "t", Reason: longWords}}}},
		{"skill skipped", skillResult{Skipped: []skippedAgent{{Agent: "kiro", Reason: out.Sayf("%s", longWords)}}}},
		{"skill skipped, with a command", skillResult{Skipped: []skippedAgent{{Agent: "kiro", Reason: out.Sayf("%s", longWords), Add: "kongkow agent skill install"}}}},
		{"post show, a waiting send", postView{Post: post, Waiting: []chainView{{ID: "sch_1", Channel: "c", Status: store.Waiting, Parts: item(store.Waiting).Parts}}}},
		{"post show, a failed part", postView{Post: post, Chains: []chainView{{ID: "sch_1", Channel: "c", Status: store.Failed,
			Parts: []store.Part{{N: 1, Status: store.PartSent, URL: "https://a.example/1"}, {N: 2, Status: store.PartFailed, Error: longWords}}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetOut()
			got := textOf(tc.r)
			if whole := strings.ReplaceAll(got, "\n  | ", ""); !strings.Contains(whole, longWords) || cutValue(got) >= 0 {
				t.Errorf("not whole: %s", got)
			}
		})
	}
}

// The second publish of a post says so in one whole sentence.
func TestTheWarningOfASecondPublishIsWhole(t *testing.T) {
	setupJobs(t)
	run(t, 0, "post", "publish", "n1", "--to", "f1")
	code, text := runAll(t, "post", "publish", "n1", "--to", "f1", "-o", "text")
	if code != 0 || !strings.Contains(text, sentTwice) {
		t.Fatalf("exit %d: %s", code, text)
	}
}

// No line that cuts a long value takes a field a person must read: those
// go through Fullf or Whole, also in a result added later.
func TestNoLinefTakesAFieldAPersonMustRead(t *testing.T) {
	mustRead := map[string]bool{"Warning": true, "ContentWarning": true, "Error": true, "LastError": true, "Hint": true, "Detail": true, "Reason": true, "Result": true}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if fn, ok := call.Fun.(*ast.SelectorExpr); !ok || fn.Sel.Name != "Linef" {
				return true
			}
			lines++
			for _, arg := range call.Args {
				ast.Inspect(arg, func(n ast.Node) bool {
					if s, ok := n.(*ast.SelectorExpr); ok && mustRead[s.Sel.Name] {
						t.Errorf("%s: Linef cuts %s; use Fullf", fset.Position(s.Pos()), s.Sel.Name)
					}
					if id, ok := n.(*ast.Ident); ok && id.Name == "itemLine" {
						t.Errorf("%s: Linef cuts how an item ended; use Fullf", fset.Position(id.Pos()))
					}
					return true
				})
			}
			return true
		})
	}
	if lines == 0 {
		t.Fatal("no Linef call found: the check reads nothing")
	}
}
