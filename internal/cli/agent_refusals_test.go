package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// codeOf runs args with no marker check of its own and returns the error
// code, "" when the command printed no error.
func codeOf(t *testing.T, args ...string) string {
	t.Helper()
	resetOut()
	var buf bytes.Buffer
	out.P.W = &buf
	executeArgs(append(args, "-o", "json"))
	env := map[string]any{}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("%v: not JSON: %q", args, buf.String())
	}
	return errorCode(env)
}

// An agent's --resume of a reply is NEEDS_PERSON; the same call without
// the marker passes that stop.
func TestAnAgentsReplyResumeNeedsAPerson(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	resume := []string{"channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "x", "--resume"}
	asAgent(t, os.Getenv("KONGKOW_HOME"))
	needsPersonRun(t, resume...)
	if n.sends != 0 {
		t.Fatalf("%d sends", n.sends)
	}
	agentVars = nil // a person
	if code := codeOf(t, resume...); code == "NEEDS_PERSON" {
		t.Fatal("a person's --resume got NEEDS_PERSON")
	}
}

// Moving or cancelling an item of a protected channel: an agent gets
// NEEDS_PERSON with --yes; a person's same call goes through.
func TestAnAgentCannotMoveOrCancelAProtectedItem(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	t.Setenv("KONGKOW_HOME", usual)
	store.Close()
	t.Cleanup(store.Close)
	run(t, 0, "channel", "file", "add", "safe", "--dir", t.TempDir(), "--protected")
	run(t, 0, "post", "create", "p", "--body", "hi")
	id := runJSON(t, 0, "post", "publish", "p", "--to", "safe", "--at", "2031-01-01 09:00", "--yes")["data"].(map[string]any)["results"].([]any)[0].(map[string]any)["id"].(string)
	move := []string{"schedule", "edit", id, "--at", "2031-02-01 09:00", "--yes"}
	cancel := []string{"schedule", "remove", id, "--yes"}

	asAgent(t, usual)
	needsPersonRun(t, move...)
	needsPersonRun(t, cancel...)
	if it := onlyItem(t); it.Status != store.Pending {
		t.Fatalf("a refused call changed the item: %+v", it)
	}
	agentVars = nil // a person
	run(t, 0, move...)
	run(t, 0, cancel...)
	if it := onlyItem(t); it.Status != store.Cancelled {
		t.Fatalf("item %+v", it)
	}
}

// After a lost answer, an agent's --yes does not send a changed post as a
// new one: it stays CONFIRM_REQUIRED and sends nothing. A person's --yes
// sends it.
func TestAnAgentsYesDoesNotSendAChangedPost(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	asAgent(t, store.Home())
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot", "--yes"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("agent: %v", env["error"])
	}
	if len(s.sent) != 1 {
		t.Fatalf("an agent's --yes sent: %d sends", len(s.sent))
	}
	agentVars = nil // a person
	run(t, 0, "post", "publish", "n1", "--to", "toot", "--yes")
	if len(s.sent) != 2 {
		t.Fatalf("a person's --yes: %d sends", len(s.sent))
	}
}
