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

// refused runs a command that must stop with the credential-host refusal:
// exit 6, code CREDENTIAL_NOT_FOR_HOST, and no flag that lets it through.
func refused(t *testing.T, args ...string) {
	t.Helper()
	env := runJSON(t, out.ExitPolicy, args...)
	e, _ := env["error"].(map[string]any)
	if e["code"] != "CREDENTIAL_NOT_FOR_HOST" {
		t.Fatalf("%v: want code CREDENTIAL_NOT_FOR_HOST, got %v", args, env["error"])
	}
	if meta, _ := env["meta"].(map[string]any); meta["would_need"] != nil {
		t.Fatalf("%v: a flag must not let it through: %v", args, meta)
	}
}

func TestCredentialAddTakesTheHostItIsFor(t *testing.T) {
	freshCLI(t)
	old := readValue
	readValue = func() (string, error) { return "v", nil }
	for _, args := range [][]string{
		{"credential", "token", "add", "a"},
		{"credential", "token", "add", "a", "--provider", "mastodon"},
		{"credential", "token", "add", "a", "--provider", "mastodon", "--server", "http://127.0.0.1:9"},
		{"credential", "token", "add", "a", "--provider", "mastodon", "--server", "http://localhost:9"},
		{"credential", "token", "add", "a", "--provider", "telegram", "--server", "https://a.example"},
		{"credential", "token", "add", "a", "--provider", "bluesky"},
		{"credential", "token", "add", "a", "--provider", "file"},
		{"credential", "password", "add", "a"},
		{"credential", "password", "add", "a", "--provider", "bluesky", "--user", "me"},
	} {
		run(t, out.ExitUsage, args...)
	}
	readValue = func() (string, error) { return "", nil }
	run(t, out.ExitUsage, "credential", "token", "add", "a", "--provider", "telegram") // an empty value
	readValue = old
	run(t, out.ExitNotFound, "credential", "token", "show", "a") // nothing was stored

	setCred(t, "tg", "v1", "telegram")
	setCred(t, "m", "v2", "mastodon", "https://Mastodon.Example/")
	setCred(t, "b", "v3", "bluesky")
	run(t, out.ExitConflict, "credential", "token", "add", "tg", "--provider", "telegram")
	env := runJSON(t, 0, "credential", "list")
	got, _ := json.Marshal(env["data"])
	for _, want := range []string{
		`"host":"bsky.social","kind":"password","name":"b","provider":"bluesky"`,
		`"user":"me.bsky.social"`,
		`"host":"mastodon.example","kind":"token","name":"m","provider":"mastodon"`,
		`"host":"api.telegram.org","kind":"token","name":"tg","provider":"telegram"`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("credential list does not hold %s: %s", want, got)
		}
	}
}

// A channel is saved only with a credential that was added for its
// provider and host, for each provider and through add and edit alike.
func TestChannelSaveRefusesACredentialForAnotherHost(t *testing.T) {
	freshCLI(t)
	setCred(t, "tg", "v1", "telegram")
	setCred(t, "m", "v2", "mastodon", "https://a.example")
	setCred(t, "b", "v3", "bluesky")

	for _, c := range []struct{ provider, flag, where, credential string }{
		{"mastodon", "--server", "https://b.example", "m"},
		{"mastodon", "--server", "https://a.example", "tg"},
		{"mastodon", "--server", "https://a.example", "b"},
		{"telegram", "--chat", "1", "m"},
		{"telegram", "--chat", "1", "b"},
		{"bluesky", "", "", "tg"},
		{"bluesky", "", "", "m"},
	} {
		args := []string{"channel", c.provider, "add", "x", "--credential", c.credential}
		if c.flag != "" {
			args = append(args, c.flag, c.where)
		}
		refused(t, args...)
		refused(t, append(args, "--yes")...)
	}
	run(t, out.ExitNotFound, "channel", "mastodon", "show", "x")
	run(t, out.ExitNotFound, "channel", "telegram", "add", "x", "--chat", "1", "--credential", "nope")

	run(t, 0, "channel", "mastodon", "add", "dm", "--server", "https://A.example/", "--credential", "m")
	run(t, 0, "channel", "telegram", "add", "dt", "--chat", "1", "--credential", "tg")
	run(t, 0, "channel", "bluesky", "add", "db", "--credential", "b")

	refused(t, "channel", "mastodon", "edit", "dm", "--server", "https://b.example", "--yes")
	refused(t, "channel", "mastodon", "edit", "dm", "--credential", "tg", "--yes")
	refused(t, "channel", "telegram", "edit", "dt", "--credential", "m", "--yes")
	refused(t, "channel", "bluesky", "edit", "db", "--credential", "tg", "--yes")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Channels["dm"]; c.Server != "https://A.example/" || c.Credential != "credential:m" {
		t.Fatalf("a refused edit changed the channel: %+v", c)
	}
	if st.Channels["dt"].Credential != "credential:tg" || st.Channels["db"].Credential != "credential:b" {
		t.Fatalf("a refused edit changed a channel: %+v %+v", st.Channels["dt"], st.Channels["db"])
	}
}

// A store changed by hand so that a channel points at another host is
// stopped at every command that sends, before the credential is read, and
// nothing reaches that host.
func TestSendRefusesACredentialForAnotherHost(t *testing.T) {
	setupJobs(t)
	home, other := newListener(t), newListener(t)
	setCred(t, "m", "MADE-UP-M", "mastodon", home.url())
	setCred(t, "tg", "MADE-UP-TG", "telegram")
	setCred(t, "b", "MADE-UP-B", "bluesky")
	run(t, 0, "channel", "mastodon", "add", "good", "--server", home.url(), "--credential", "m")

	past := time.Now().Add(-time.Minute)
	if err := store.Update(func(s *store.State) error {
		for _, c := range []*store.Channel{
			{Name: "moved", Provider: store.Mastodon, Server: other.url(), Credential: "credential:m"},
			{Name: "tgout", Provider: store.Mastodon, Server: other.url(), Credential: "credential:tg"},
			{Name: "bout", Provider: store.Mastodon, Server: other.url(), Credential: "credential:b"},
		} {
			s.Channels[c.Name] = c
			s.Items["j-"+c.Name] = &store.Item{ID: "j-" + c.Name, Post: "n1", Channel: c.Name, At: past, Status: store.Pending, HeldBy: store.HeldLocal, CreatedAt: past, UpdatedAt: past}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// doctor tests the credential of every channel with a pending item
	code, got := runAll(t, "doctor", "-o", "json")
	if code == 0 || strings.Count(got, "CREDENTIAL_NOT_FOR_HOST") < 3 {
		t.Errorf("doctor: exit %d: %s", code, got)
	}
	for _, d := range []string{"moved", "tgout", "bout"} {
		refused(t, "channel", "mastodon", "test", d)
		refused(t, "channel", "mastodon", "info", d)
		refused(t, "post", "publish", "n1", "--to", d)
		refused(t, "post", "publish", "n1", "--to", d, "--yes")
		refused(t, "post", "publish", "n1", "--to", d, "--at", "2031-01-01 09:00")
	}
	if code, got := runAll(t, "test", "moved", "tgout", "bout", "-o", "json"); code == 0 || strings.Count(got, `"code":"CREDENTIAL_NOT_FOR_HOST"`) != 3 {
		t.Errorf("test: exit %d: %s", code, got)
	}
	// several channels: nothing is sent when one of them is refused
	refused(t, "post", "publish", "n1", "--to", "good,moved")

	// the scheduler fails the items and sends nothing
	run(t, out.ExitError, "schedule", "start", "--once")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"moved", "tgout", "bout"} {
		j := st.Items["j-"+d]
		if j.Status != store.Failed || !strings.Contains(j.Result, "CREDENTIAL_NOT_FOR_HOST") {
			t.Errorf("item to %s: %s %q", d, j.Status, j.Result)
		}
	}

	if n := other.count(t); n != 0 {
		t.Fatalf("%d connections reached the other host", n)
	}
	if n := home.count(t); n != 0 {
		t.Fatalf("%d connections reached the credential's own host before its channel was used", n)
	}
	// the control: the credential's own channel does connect
	resetOut()
	var buf bytes.Buffer
	out.P.W = &buf
	executeArgs([]string{"channel", "mastodon", "test", "good", "-o", "json"})
	if strings.Contains(buf.String(), "CREDENTIAL_NOT_FOR_HOST") || home.count(t) == 0 {
		t.Fatalf("the credential's own host was not tried: %s", buf.String())
	}
}

// Plain http is refused for a Mastodon server, also on this computer, when
// it is saved and when a store changed by hand holds it.
func TestPlainHTTPIsRefusedOnThisComputerToo(t *testing.T) {
	setupJobs(t)
	l := newListener(t)
	plain := "http://" + l.ln.Addr().String()
	setCred(t, "m", "MADE-UP-M", "mastodon", l.url())
	for _, target := range []string{plain, strings.Replace(plain, "127.0.0.1", "localhost", 1)} {
		run(t, out.ExitUsage, "channel", "mastodon", "add", "x", "--server", target, "--credential", "m")
	}
	if err := store.Update(func(s *store.State) error {
		s.Channels["x"] = &store.Channel{Name: "x", Provider: store.Mastodon, Server: plain, Credential: "credential:m"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run(t, out.ExitUsage, "channel", "mastodon", "test", "x")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "x")
	if n := l.count(t); n != 0 {
		t.Fatalf("%d connections reached the listener", n)
	}
}
