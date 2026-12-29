package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// mark is the text every stored field holds in these tests: a line break
// followed by a line shaped like kongkow's own hint with a command to copy,
// and the characters a terminal acts on or that reorder or hide text.
const mark = "MARK\nHint: FORGED run `kongkow forged` $HOME!\x1b[8m\u202e\r\t\u2028\u0085\u200bEND"

// plainMark is a stored value of plain words only, no control character and
// no backtick, shaped like kongkow's own hint.
const plainMark = "MARK x x Hint: FORGED run kongkow forged now"

// marks are the stored values the tests plant, by name.
var marks = map[string]string{"control": mark, "plain": plainMark}

// rawControls are characters that may never reach a person's terminal as
// they are.
var rawControls = []string{"\x1b", "\r", "\u202e", "\u2028", "\u0085", "\u200b"}

// checkLines fails when text shows a stored value as it is: a raw control
// character, a line that starts like kongkow's hint, the hint's words
// outside quotes, or a command between backticks that the stored text
// wrote. A line of a post's own body starts with "  | " and may hold the
// person's text as it is.
func checkLines(t *testing.T, what, text string) {
	t.Helper()
	for _, c := range rawControls {
		if strings.Contains(text, c) {
			t.Errorf("%s: raw %q in %q", what, c, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "Hint: FORGED") {
			t.Errorf("%s: a stored value drew a line of its own: %q", what, line)
		}
		if strings.HasPrefix(line, "  | ") {
			continue
		}
		if i := strings.Index(line, "Hint: FORGED"); i >= 0 && !insideQuotes(line[:i]) {
			t.Errorf("%s: a stored value shows without quotes: %q", what, line)
		}
		for _, c := range commandsIn(line) {
			if strings.Contains(c, "forged") {
				t.Errorf("%s: a stored value gave a command to copy: %q in %q", what, c, line)
			}
		}
	}
}

// fillText sets every text field of the record v points to to s.
func fillText(v any, s string) {
	rv := reflect.ValueOf(v).Elem()
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		switch {
		case !f.CanSet():
		case f.Kind() == reflect.String:
			f.SetString(s)
		case f.Type() == reflect.TypeOf([]string{}):
			f.Set(reflect.ValueOf([]string{s}))
		case f.Type() == reflect.TypeOf(map[string]string{}):
			f.Set(reflect.ValueOf(map[string]string{s: s}))
		}
	}
}

// plantedStore is a store, as an older kongkow or any caller of the store
// could leave it, in which every text field of every record holds mark.
// "f" is a file channel whose folder cannot be made, "w" one whose folder
// can; the post "p" and the item "job_run" are due for "f".
func plantedStore(t *testing.T) (failTarget, okTarget string) {
	t.Helper()
	return plantedStoreWith(t, mark)
}

// plantedStoreWith is plantedStore with m in place of mark. HOME is a
// folder named m in a temporary folder, for agent skill install.
func plantedStoreWith(t *testing.T, mark string) (failTarget, okTarget string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot hold a line break on Windows")
	}
	freshCLI(t)
	resetOut()
	home := filepath.Join(t.TempDir(), mark)
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, mark), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failTarget = filepath.Join(dir, mark, "y")
	okTarget = filepath.Join(dir, "ok-"+mark)
	now := time.Now().UTC()
	at := now.Add(-time.Hour)
	if err := vault.Set(mark, "MADE-UP-VALUE", vault.Token, "", store.Telegram, "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	err := store.Update(func(s *store.State) error {
		p := &store.Post{}
		fillText(p, mark)
		p.Name, p.CreatedAt, p.UpdatedAt = "p", now, now
		s.Posts[p.Name] = p
		pm := &store.Post{}
		fillText(pm, mark)
		pm.CreatedAt, pm.UpdatedAt = now, now
		s.Posts[pm.Name] = pm
		for name, target := range map[string]string{"f": failTarget, "w": okTarget} {
			d := &store.Channel{}
			fillText(d, mark)
			d.Name, d.Provider, d.Dir, d.Credential, d.Slots = name, store.File, target, "", nil
			d.CreatedAt, d.UpdatedAt = now, now
			s.Channels[name] = d
		}
		dm := &store.Channel{}
		fillText(dm, mark)
		dm.Provider, dm.Protected, dm.CreatedAt, dm.UpdatedAt = store.File, true, now, now
		dm.Dir = filepath.Join(t.TempDir(), mark) // testing the channel makes it: keep it out of the package folder
		s.Channels[dm.Name] = dm
		dx := &store.Channel{}
		fillText(dx, mark)
		dx.Name, dx.CreatedAt, dx.UpdatedAt = "x", now, now // a provider kongkow does not know
		s.Channels[dx.Name] = dx
		c := &store.Group{}
		fillText(c, mark)
		c.CreatedAt, c.UpdatedAt = now, now
		s.Groups[c.Name] = c
		b := &store.Bookmark{}
		fillText(b, mark)
		b.CreatedAt, b.UpdatedAt = now, now
		s.Bookmarks[b.Name] = b
		for id, status := range map[string]string{"job_run": store.Pending, "job_failed": store.Failed, "job_done": store.Done, "job_mark": store.Pending} {
			j := &store.Item{}
			fillText(j, mark)
			j.ID, j.Status, j.At, j.CreatedAt, j.UpdatedAt = id, status, at, now, now
			if id == "job_run" {
				j.Post, j.Channel, j.Result, j.URL = "p", "f", "", ""
			}
			if id == "job_mark" {
				j.At = now.Add(time.Hour)
			}
			s.Items[id] = j
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return failTarget, okTarget
}

// storedTextCommands are every command that shows a stored value, in the
// order they run on a store planted with mark (some change it).
func storedTextCommands(mark string) [][]string {
	return [][]string{
		{"list"},
		{"post", "list"},
		{"post", "show", "p"},
		{"post", "show", mark},
		{"channel", "file", "list"},
		{"channel", "file", "show", "f"},
		{"channel", "file", "show", mark},
		{"channel", "telegram", "show", "x"},
		{"group", "list"},
		{"group", "show", mark},
		{"bookmark", "list"},
		{"bookmark", "show", mark},
		{"credential", "list"},
		{"credential", "token", "list"},
		{"credential", "token", "show", mark},
		{"credential", "token", "show", mark + "x"},
		{"credential", "token", "remove", mark + "x"},
		{"schedule", "list"},
		{"schedule", "show", "job_failed"},
		{"status"},
		{"doctor", "--offline"},
		{"doctor"},
		{"test", "f"},
		{"channel", "file", "test", "f"},
		{"channel", "file", "edit", mark, "--notes", "x"},
		{"channel", "file", "remove", mark + "x"},
		{"post", "publish", "p", "--to", "f"},
		{"post", "publish", "p", "--to", "w"},
		{"post", "publish", "p", "--to", "f,w"},
		{"post", "publish", "p", "--to", "f", "--dry-run"},
		{"schedule", "start", "--once"},
		{"schedule", "remove", mark},
		{"post", "publish", "p", "--to", "f", "--next-slot"},
		{"post", "publish", "p", "--to", "w", "--at", "2030-01-02T03:04:05Z"},
		{"channel", "file", "test", "w"},
		{"post", "edit", "p", "--title", "new title"},
		{"agent", "skill", "install"},
		{"config", "show"},
		{"version"},
		{"audit", "list", "--limit", "0"},
	}
}

// Every command that shows a stored value shows it on one line, escaped, in
// text; in JSON its data holds the exact value, and no character a terminal
// acts on is written raw.
func TestStoredTextNeverForgesALine(t *testing.T) {
	for name, m := range marks {
		t.Run(name+" text", func(t *testing.T) {
			plantedStoreWith(t, m)
			for _, args := range storedTextCommands(m) {
				_, text := runAll(t, append(args, "-o", "text")...)
				checkLines(t, strings.Join(args, " "), text)
			}
		})
		t.Run(name+" text at width 80", func(t *testing.T) {
			plantedStoreWith(t, m)
			atWidth(t, 80)
			for _, args := range storedTextCommands(m) {
				_, text := runAll(t, append(args, "-o", "text")...)
				checkLines(t, strings.Join(args, " "), text)
			}
		})
		t.Run(name+" json", func(t *testing.T) {
			plantedStoreWith(t, m)
			for _, args := range storedTextCommands(m) {
				_, text := runAll(t, append(args, "-o", "json")...)
				for _, c := range rawControls[2:] {
					if strings.Contains(text, c) {
						t.Errorf("%v: raw %q in the JSON: %q", args, c, text)
					}
				}
			}
		})
	}
	t.Run("json keeps the exact value", func(t *testing.T) {
		_, okTarget := plantedStore(t)
		for _, c := range []struct {
			args  []string
			field string
			want  string
		}{
			{[]string{"channel", "file", "show", "f"}, "notes", mark},
			{[]string{"post", "show", "p"}, "body", mark},
			{[]string{"bookmark", "show", mark}, "url", mark},
			{[]string{"channel", "file", "show", "w"}, "dir", okTarget},
		} {
			env := runJSON(t, 0, c.args...)
			data, _ := env["data"].(map[string]any)
			if got, _ := data[c.field].(string); got != c.want {
				t.Errorf("%v: %s is %q, want %q", c.args, c.field, got, c.want)
			}
		}
	})
}

// The reader's case: a file channel whose folder holds a line break and a
// line shaped like kongkow's hint. No output it reaches shows that line on
// its own.
func TestATargetWithAHintShapedLineForgesNoHint(t *testing.T) {
	for _, c := range []struct {
		name string
		args [][]string
	}{
		{"publish error", [][]string{{"post", "publish", "p", "--to", "f"}}},
		{"doctor credential check", [][]string{{"doctor"}}},
		{"doctor failed items", [][]string{{"schedule", "start", "--once"}, {"doctor", "--offline"}}},
		{"notice and schedule list", [][]string{{"schedule", "start", "--once"}, {"schedule", "list"}}},
		{"channel list", [][]string{{"channel", "file", "list"}}},
		{"published path", [][]string{{"post", "publish", "p", "--to", "w"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			plantedStore(t)
			for _, args := range c.args {
				_, text := runAll(t, append(args, "-o", "text")...)
				// an error shows a long value whole on marked rows
				if !strings.Contains(strings.ReplaceAll(text, "\n  | ", ""), "FORGED") && cutValue(text) < 0 {
					t.Fatalf("%v does not show the target, whole or cut: %q", args, text)
				}
				checkLines(t, strings.Join(args, " "), text)
			}
		})
	}
}

// A new chat, server, folder, title, path, tag, URL or note that holds a control
// character or a line break is refused; a post's body is text and keeps its
// line breaks and tabs.
func TestNewTextArgumentsRefuseControlCharacters(t *testing.T) {
	freshCLI(t)
	setCred(t, "tg", "MADE-UP", "telegram")
	old := readValue
	readValue = func() (string, error) { return "MADE-UP", nil }
	t.Cleanup(func() { readValue = old })
	dir := t.TempDir()
	runJSON(t, 0, "channel", "file", "add", "ok", "--dir", dir)
	runJSON(t, 0, "post", "create", "ok", "--body", "hi")
	for _, v := range []string{"x\ny", "x\rHint", "x\x1b[8my", "x\ty", "x\u202ey", "x\u2066y", "x\u0085y", "x\u2028y"} {
		for _, args := range [][]string{
			{"channel", "file", "add", "d1", "--dir", dir + "/" + v},
			{"channel", "file", "add", "d1", "--dir", dir, "--notes", v},
			{"channel", "telegram", "add", "d1", "--chat", v, "--credential", "tg"},
			{"channel", "file", "edit", "ok", "--dir", dir + "/" + v, "--yes"},
			{"channel", "file", "edit", "ok", "--notes", v},
			{"post", "create", "p1", "--title", v},
			{"post", "create", "p1", "--media", v},
			{"post", "create", "p1", "--media", "a.png", "--alt", v},
			{"post", "create", "p1", "--tags", v},
			{"post", "edit", "ok", "--title", v},
			{"post", "edit", "ok", "--media", v},
			{"post", "edit", "ok", "--tags", v},
			{"group", "create", "c1", "--title", v},
			{"group", "create", "c1", "--notes", v},
			{"group", "create", "c1", "--tags", v},
			{"bookmark", "add", "b1", "--url", "https://example.com/" + v},
			{"bookmark", "add", "b1", "--url", "https://example.com", "--title", v},
			{"bookmark", "add", "b1", "--url", "https://example.com", "--notes", v},
			{"bookmark", "add", "b1", "--url", "https://example.com", "--tags", v},
			{"credential", "token", "add", "s1", "--provider", "mastodon", "--server", "https://example.com/" + v},
			{"credential", "password", "add", "s1", "--user", v},
		} {
			runJSON(t, out.ExitUsage, args...)
		}
	}
	env := runJSON(t, 0, "list")
	if b, _ := json.Marshal(env["data"]); strings.Contains(string(b), `"p1"`) || strings.Contains(string(b), `"c1"`) || strings.Contains(string(b), `"b1"`) || strings.Contains(string(b), `"d1"`) {
		t.Fatalf("a refused value was stored: %s", b)
	}
	// A body keeps its line breaks and tabs; other control characters are
	// refused there too.
	runJSON(t, 0, "post", "create", "p2", "--body", "line one\nline two\twith a tab\r\n")
	runJSON(t, out.ExitUsage, "post", "create", "p3", "--body", "x\x1b[8my")
	bodyFile := filepath.Join(t.TempDir(), "body.txt")
	if err := os.WriteFile(bodyFile, []byte("x\x1b]8;;https://example.com\x07y"), 0o600); err != nil {
		t.Fatal(err)
	}
	runJSON(t, out.ExitUsage, "post", "create", "p3", "--body-file", bodyFile)
	// ordinary text passes, emoji joined by a zero-width joiner included
	runJSON(t, 0, "post", "create", "p4", "--title", "Save $5! 👨\u200d👩\u200d👧 `code`", "--tags", "a,b")
	runJSON(t, 0, "bookmark", "add", "b2", "--url", "https://example.com/a?b=c", "--title", "Ex")
}

// oldTextStore is a fresh data folder holding a copy of the store made by
// kongkow v0.2.0 in internal/vault/testdata/v0-2-0-stored-text, whose
// records hold text with a line break, an escape and a backtick.
func oldTextStore(t *testing.T) string {
	t.Helper()
	home := oldStore(t)
	b, err := os.ReadFile(filepath.Join("..", "vault", "testdata", "v0-2-0-stored-text", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, store.StoreFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// oldForged is the text the records of oldTextStore hold after a word.
const oldForged = "\nHint: FORGED run `kongkow forged`\x1b[8m"

// A store written by v0.2.0 whose text fields hold control characters is
// never refused on read: it is shown escaped, every command that names its
// records works, and a field can be set again to the same or a clean value.
func TestAnOldStoreWithControlCharactersStaysUsable(t *testing.T) {
	oldTextStore(t)
	for _, args := range [][]string{
		{"list"}, {"channel", "file", "list"}, {"channel", "file", "show", "f"}, {"post", "list"}, {"post", "show", "p"},
		{"group", "list"}, {"group", "show", "c"}, {"bookmark", "list"}, {"bookmark", "show", "b"},
		{"schedule", "list"}, {"doctor", "--offline"},
	} {
		code, text := runAll(t, append(args, "-o", "text")...)
		if code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, text)
		}
		checkLines(t, strings.Join(args, " "), text)
	}
	runJSON(t, 0, "channel", "file", "edit", "f", "--notes", "a clean note")
	runJSON(t, 0, "channel", "file", "edit", "f", "--dir", "never-written"+oldForged, "--yes")
	runJSON(t, 0, "post", "edit", "p", "--title", "title"+oldForged, "--tags", "tag"+oldForged)
	runJSON(t, 0, "post", "edit", "p", "--body", "a clean body")
	runJSON(t, out.ExitUsage, "channel", "file", "edit", "f", "--dir", "other"+oldForged, "--yes")
	runJSON(t, 0, "channel", "file", "edit", "f", "--dir", t.TempDir(), "--yes")
	env := runJSON(t, 0, "channel", "file", "show", "f")
	if d, _ := env["data"].(map[string]any); strings.Contains(d["dir"].(string), "FORGED") {
		t.Fatalf("the clean folder was not saved: %v", d)
	}
	runJSON(t, 0, "group", "remove", "c")
	runJSON(t, 0, "bookmark", "remove", "b")
	runJSON(t, 0, "post", "remove", "p")
	runJSON(t, 0, "channel", "file", "remove", "f")
}

// A vault that cannot be read does not count as holding the name: the
// read error comes back, so an old name is never let through on it.
func TestACredentialNameCheckDoesNotTakeAReadErrorForFound(t *testing.T) {
	oldStore(t)
	t.Setenv("KONGKOW_VAULT_PASS", "")
	vault.TakeUnlockEnv()
	err := checkCredentialName("Bad.Name")
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "VAULT_LOCKED" {
		t.Fatalf("want the locked vault's error, got %v", err)
	}
}
