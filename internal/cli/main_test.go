package cli

import (
	"context"
	"os"
	"testing"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

// Tests keep their data in a fresh KONGKOW_HOME each, which the agent
// guard stops when the tests themselves run under an AI agent. Agent
// detection is off here; guard_home_test.go turns it on where it tests it.
// A dry run of post publish tests each channel; here that test passes and
// reaches no network, unless a test (dry_run_test.go) says otherwise.
func TestMain(m *testing.M) {
	agentVars = nil
	dryTest = func(context.Context, *store.Channel) (*dest.Result, error) {
		return &dest.Result{Detail: "the test stand-in checks nothing"}, nil
	}
	os.Exit(m.Run())
}
