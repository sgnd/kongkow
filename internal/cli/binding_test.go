package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// listener stands in for a server on this computer. It takes connections,
// notes where each came from, and closes them; it never answers.
type listener struct {
	ln    net.Listener
	mu    sync.Mutex
	addrs []string
}

func newListener(t *testing.T) *listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			l.mu.Lock()
			l.addrs = append(l.addrs, c.RemoteAddr().String())
			l.mu.Unlock()
			c.Close()
		}
	}()
	return l
}

func (l *listener) url() string { return "https://" + l.ln.Addr().String() }

// count is how many connections reached the listener so far. It sends one
// marker connection and waits until the listener has taken it, so every
// connection made before it has been counted.
func (l *listener) count(t *testing.T) int {
	t.Helper()
	c, err := net.Dial("tcp", l.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	mark := c.LocalAddr().String()
	c.Close()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		i := slices.Index(l.addrs, mark)
		l.mu.Unlock()
		if i >= 0 {
			return i
		}
	}
	t.Fatal("the listener did not take the marker connection")
	return 0
}

// refused runs a command that must stop with the secret-host refusal:
// exit 6, code SECRET_NOT_FOR_HOST, and no flag that lets it through.
func refused(t *testing.T, args ...string) {
	t.Helper()
	env := runJSON(t, out.ExitPolicy, args...)
	e, _ := env["error"].(map[string]any)
	if e["code"] != "SECRET_NOT_FOR_HOST" {
		t.Fatalf("%v: want code SECRET_NOT_FOR_HOST, got %v", args, env["error"])
	}
	if meta, _ := env["meta"].(map[string]any); meta["would_need"] != nil {
		t.Fatalf("%v: a flag must not let it through: %v", args, meta)
	}
}

func TestSecretSetTakesTheHostItIsFor(t *testing.T) {
	freshCLI(t)
	for _, args := range [][]string{
		{"secret", "set", "a", "--value", "v"},
		{"secret", "set", "a", "--value", "v", "--kind", "mastodon"},
		{"secret", "set", "a", "--value", "v", "--kind", "mastodon", "--target", "http://127.0.0.1:9"},
		{"secret", "set", "a", "--value", "v", "--kind", "mastodon", "--target", "http://localhost:9"},
		{"secret", "set", "a", "--value", "v", "--kind", "telegram", "--target", "https://a.example"},
		{"secret", "set", "a", "--value", "v", "--kind", "bluesky", "--target", "https://a.example"},
		{"secret", "set", "a", "--value", "v", "--kind", "file"},
	} {
		run(t, out.ExitUsage, args...)
	}
	run(t, out.ExitNotFound, "secret", "show", "a") // nothing was stored

	run(t, 0, "secret", "set", "tg", "--value", "v1", "--kind", "telegram")
	run(t, 0, "secret", "set", "m", "--value", "v2", "--kind", "mastodon", "--target", "https://Mastodon.Example/")
	run(t, 0, "secret", "set", "b", "--value", "v3", "--kind", "bluesky")
	env := runJSON(t, 0, "secret", "list")
	got, _ := json.Marshal(env["data"])
	for _, want := range []string{
		`"host":"bsky.social","kind":"bluesky","name":"b"`,
		`"host":"mastodon.example","kind":"mastodon","name":"m"`,
		`"host":"api.telegram.org","kind":"telegram","name":"tg"`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("secret list does not hold %s: %s", want, got)
		}
	}
}

// A destination is saved only with a secret that was set for its kind and
// host, for each kind and through add and edit alike.
func TestDestSaveRefusesASecretSetForAnotherHost(t *testing.T) {
	freshCLI(t)
	run(t, 0, "secret", "set", "tg", "--value", "v1", "--kind", "telegram")
	run(t, 0, "secret", "set", "m", "--value", "v2", "--kind", "mastodon", "--target", "https://a.example")
	run(t, 0, "secret", "set", "b", "--value", "v3", "--kind", "bluesky")

	for _, c := range []struct{ kind, target, secret string }{
		{"mastodon", "https://b.example", "m"},
		{"mastodon", "https://a.example", "tg"},
		{"mastodon", "https://a.example", "b"},
		{"telegram", "1", "m"},
		{"telegram", "1", "b"},
		{"bluesky", "me.bsky.social", "tg"},
		{"bluesky", "me.bsky.social", "m"},
	} {
		refused(t, "dest", "add", "x", "--kind", c.kind, "--target", c.target, "--secret-ref", "secret:"+c.secret)
		refused(t, "dest", "add", "x", "--kind", c.kind, "--target", c.target, "--secret-ref", "secret:"+c.secret, "--yes")
	}
	run(t, out.ExitNotFound, "dest", "show", "x")

	run(t, 0, "dest", "add", "dm", "--kind", "mastodon", "--target", "https://A.example/", "--secret-ref", "secret:m")
	run(t, 0, "dest", "add", "dt", "--kind", "telegram", "--target", "1", "--secret-ref", "secret:tg")
	run(t, 0, "dest", "add", "db", "--kind", "bluesky", "--target", "me.bsky.social", "--secret-ref", "secret:b")

	refused(t, "dest", "edit", "dm", "--target", "https://b.example")
	refused(t, "dest", "edit", "dm", "--secret-ref", "secret:tg")
	refused(t, "dest", "edit", "dt", "--secret-ref", "secret:m")
	refused(t, "dest", "edit", "db", "--secret-ref", "secret:tg", "--yes")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if d := st.Dests["dm"]; d.Target != "https://A.example/" || d.SecretRef != "secret:m" {
		t.Fatalf("a refused edit changed the destination: %+v", d)
	}
	if st.Dests["dt"].SecretRef != "secret:tg" || st.Dests["db"].SecretRef != "secret:b" {
		t.Fatalf("a refused edit changed a destination: %+v %+v", st.Dests["dt"], st.Dests["db"])
	}
}

// A store changed by hand so that a destination points at another host is
// stopped at every command that sends, before the secret is read, and
// nothing reaches that host.
func TestSendRefusesASecretForAnotherHost(t *testing.T) {
	setupJobs(t)
	home, other := newListener(t), newListener(t)
	run(t, 0, "secret", "set", "m", "--value", "MADE-UP-M", "--kind", "mastodon", "--target", home.url())
	run(t, 0, "secret", "set", "tg", "--value", "MADE-UP-TG", "--kind", "telegram")
	run(t, 0, "secret", "set", "b", "--value", "MADE-UP-B", "--kind", "bluesky")
	run(t, 0, "dest", "add", "good", "--kind", "mastodon", "--target", home.url(), "--secret-ref", "secret:m")

	past := time.Now().Add(-time.Minute)
	if err := store.Update(func(s *store.State) error {
		for _, d := range []*store.Dest{
			{Name: "moved", Kind: store.DestMastodon, Target: other.url(), SecretRef: "secret:m"},
			{Name: "tgout", Kind: store.DestMastodon, Target: other.url(), SecretRef: "secret:tg"},
			{Name: "bout", Kind: store.DestMastodon, Target: other.url(), SecretRef: "secret:b"},
		} {
			s.Dests[d.Name] = d
			s.Jobs["j-"+d.Name] = &store.Job{ID: "j-" + d.Name, Post: "n1", Dest: d.Name, At: past, Status: store.JobPending, CreatedAt: past, UpdatedAt: past}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// doctor tests the token of every destination with a pending job
	code, got := runAll(t, "doctor", "-o", "json")
	if code == 0 || strings.Count(got, "SECRET_NOT_FOR_HOST") < 3 {
		t.Errorf("doctor: exit %d: %s", code, got)
	}
	for _, d := range []string{"moved", "tgout", "bout"} {
		refused(t, "dest", "test", d)
		refused(t, "post", "publish", "n1", "--to", d)
		refused(t, "post", "publish", "n1", "--to", d, "--yes")
	}
	// several destinations: nothing is sent when one of them is refused
	refused(t, "post", "publish", "n1", "--to", "good,moved")

	// the scheduler fails the jobs and sends nothing
	run(t, out.ExitError, "post", "status", "--run")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"moved", "tgout", "bout"} {
		j := st.Jobs["j-"+d]
		if j.Status != store.JobFailed || !strings.Contains(j.Result, "SECRET_NOT_FOR_HOST") {
			t.Errorf("job to %s: %s %q", d, j.Status, j.Result)
		}
	}

	if n := other.count(t); n != 0 {
		t.Fatalf("%d connections reached the other host", n)
	}
	if n := home.count(t); n != 0 {
		t.Fatalf("%d connections reached the secret's own host before its destination was used", n)
	}
	// the control: the secret's own destination does connect
	resetOut()
	var buf bytes.Buffer
	out.P.W = &buf
	executeArgs([]string{"dest", "test", "good", "-o", "json"})
	if strings.Contains(buf.String(), "SECRET_NOT_FOR_HOST") || home.count(t) == 0 {
		t.Fatalf("the secret's own host was not tried: %s", buf.String())
	}
}

// Plain http is refused for a Mastodon target, also on this computer, when
// it is saved and when a store changed by hand holds it.
func TestPlainHTTPIsRefusedOnThisComputerToo(t *testing.T) {
	setupJobs(t)
	l := newListener(t)
	plain := "http://" + l.ln.Addr().String()
	run(t, 0, "secret", "set", "m", "--value", "MADE-UP-M", "--kind", "mastodon", "--target", l.url())
	for _, target := range []string{plain, strings.Replace(plain, "127.0.0.1", "localhost", 1)} {
		run(t, out.ExitUsage, "dest", "add", "x", "--kind", "mastodon", "--target", target, "--secret-ref", "secret:m")
	}
	if err := store.Update(func(s *store.State) error {
		s.Dests["x"] = &store.Dest{Name: "x", Kind: store.DestMastodon, Target: plain, SecretRef: "secret:m"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run(t, out.ExitUsage, "dest", "test", "x")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "x")
	if n := l.count(t); n != 0 {
		t.Fatalf("%d connections reached the listener", n)
	}
}
