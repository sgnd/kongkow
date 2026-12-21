// Package cli wires every kongkow command.
package cli

import (
	"errors"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

var Version = "dev"

type globalFlags struct {
	output string
	pretty bool
	dryRun bool
	yes    bool
}

var g globalFlags

type exitCode int

func (e exitCode) Error() string { return "exit " + strconv.Itoa(int(e)) }

func Execute() int {
	vault.TakeUnlockEnv()
	return executeArgs(os.Args[1:])
}

func executeArgs(args []string) int {
	defer store.Close()
	if Version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && isRelease(bi.Main.Version) {
			Version = bi.Main.Version
		}
	}
	out.P.Version = Version
	if f, ok := outputFormat(os.Getenv("KONGKOW_OUTPUT")); ok {
		out.P.Format = f
	}
	root := newRoot()
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	var ec exitCode
	if errors.As(err, &ec) {
		return int(ec)
	}
	var oe *out.Error
	if !errors.As(err, &oe) && strings.HasPrefix(err.Error(), "unknown command") {
		err = out.Usage("%v", err) // a command that is not in the tree, a removed one included
	}
	name := "kongkow"
	if cmd != nil {
		name = envelopeName(cmd)
	}
	return out.P.Fail(name, toErr(err))
}

func isRelease(v string) bool {
	return v != "" && v != "(devel)" && !strings.HasPrefix(v, "v0.0.0-")
}

func outputFormat(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json":
		return "json", true
	case "text":
		return "text", true
	}
	return "", false
}

func envelopeName(cmd *cobra.Command) string {
	parts := strings.Fields(cmd.CommandPath())
	if len(parts) <= 1 {
		return "kongkow"
	}
	return strings.Join(parts[1:], " ")
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "kongkow",
		Short:         "Draft, schedule and publish your social media posts locally. For you and your AI agent.",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			out.P.Reset()
			out.P.Start = time.Now()
			out.P.Version = Version
			out.P.DryRun = g.dryRun
			store.DryRun = g.dryRun
			fromSetting := false
			switch {
			case g.output != "":
				f, ok := outputFormat(g.output)
				if !ok {
					return out.Usage("-o is json or text, not %s", out.Quote(g.output))
				}
				out.P.Format = f
			default:
				if f, ok := outputFormat(os.Getenv("KONGKOW_OUTPUT")); ok {
					out.P.Format = f
				} else {
					fromSetting = true
					if term.IsTerminal(int(os.Stdout.Fd())) {
						out.P.Format = "text"
					} else {
						out.P.Format = "json"
					}
				}
			}
			out.P.Pretty = g.pretty
			if err := guardHome(cmd); err != nil {
				return err
			}
			if err := guardPerson(cmd); err != nil {
				return err
			}
			if fromSetting && !readsNoData(cmd) {
				applyOutputSetting()
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	// the tree is the spec's (docs/design/command-structure-v1.md)
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return out.Usage("%v", err)
	})
	root.PersistentFlags().StringVarP(&g.output, "output", "o", "", "json|text (default: text at a terminal, json when piped)")
	root.PersistentFlags().BoolVar(&g.pretty, "pretty", false, "indent JSON")
	root.PersistentFlags().BoolVar(&g.dryRun, "dry-run", false, "show what would change or be sent; write and send nothing")
	root.PersistentFlags().BoolVar(&g.yes, "yes", false, "a person confirmed an action that needs one")

	root.AddCommand(
		listCmd(),
		testCmd(),
		configCmd(),
		versionCmd(),
		schemaCmd(),
		channelCmd(),
		postCmd(),
		scheduleCmd(),
		credentialCmd(),
		groupCmd(),
		bookmarkCmd(),
		statusCmd(),
		agentCmd(),
		auditCmd(),
		doctorCmd(),
	)
	nouns(root)
	return root
}

// nouns gives every command that holds others, below root, a run that
// refuses words it does not know: `kongkow post bogus` is a usage error, not
// the help of post with exit 0. With no words it prints its help.
func nouns(c *cobra.Command) {
	for _, sub := range c.Commands() {
		if sub.HasSubCommands() {
			sub.Args = cobra.ArbitraryArgs
			sub.RunE = func(cmd *cobra.Command, args []string) error {
				if len(args) > 0 {
					return out.Usage("unknown command %s for %s", out.Quote(args[0]), commandLine(cmd))
				}
				return cmd.Help()
			}
			nouns(sub)
		}
	}
}

// applyOutputSetting takes the format from the setting `output`, when the
// store is there and has one. A store that cannot be read is left to the
// command, which says why.
func applyOutputSetting() {
	if _, err := os.Stat(store.DBPath()); err != nil {
		return
	}
	st, err := store.Load()
	if err != nil {
		return
	}
	if f, ok := outputFormat(st.Settings.Output); ok {
		out.P.Format = f
	}
}

// toErr is what every failed command prints, as text and as JSON. It hides
// tokens whatever the error is and wherever it came from, so a call that
// forgot to clean its own error does not show one.
func toErr(err error) *out.Error {
	var e *out.Error
	if !errors.As(err, &e) {
		e = out.Errf(out.ExitError, "ERROR", "read the message; `kongkow doctor` checks this computer's setup", "%v", err)
	}
	return e.Map(dest.Redact)
}

func countOf(n int, singular string) out.Said {
	if n == 1 {
		return out.Sayf("1 %s", singular)
	}
	return out.Sayf("%d %ss", n, singular)
}
