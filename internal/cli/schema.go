package cli

import (
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/sgnd/kongkow/internal/out"
)

// errorCodes is every error code kongkow gives, with its exit code. A test
// reads the source and fails when a code is missing here.
var errorCodes = map[string]int{
	"ERROR":                   out.ExitError,
	"CONNECT_FAILED":          out.ExitConnect,
	"TIMEOUT":                 out.ExitTimeout,
	"REMOTE_REFUSED":          out.ExitRemote,
	"USAGE":                   out.ExitUsage,
	"EXISTS":                  out.ExitConflict,
	"CHANNEL_NOT_FOUND":       out.ExitNotFound,
	"POST_NOT_FOUND":          out.ExitNotFound,
	"GROUP_NOT_FOUND":         out.ExitNotFound,
	"BOOKMARK_NOT_FOUND":      out.ExitNotFound,
	"CREDENTIAL_NOT_FOUND":    out.ExitNotFound,
	"SCHEDULE_NOT_FOUND":      out.ExitNotFound,
	"SOURCE_NOT_FOUND":        out.ExitNotFound,
	"SOURCE_TOO_SOON":         out.ExitConflict,
	"CREDENTIAL_KIND":         out.ExitUsage,
	"CREDENTIAL_IN_USE":       out.ExitConflict,
	"CREDENTIAL_NOT_FOR_HOST": out.ExitPolicy,
	"SCHEDULE_NOT_PENDING":    out.ExitConflict,
	"SCHEDULER_RUNNING":       out.ExitConflict,
	"POST_SCHEDULED":          out.ExitConflict,
	"POST_TOO_LONG":           out.ExitUsage,
	"MEDIA_NOT_ALLOWED":       out.ExitUsage,
	"TOO_MANY_LINKS":          out.ExitUsage,
	"QUOTA_REACHED":           out.ExitRemote,
	"NO_SLOTS":                out.ExitUsage,
	"QUEUE_FULL":              out.ExitConflict,
	"PROTECTED_CHANNEL":       out.ExitPolicy,
	"NEEDS_PERSON":            out.ExitPolicy,
	"REPLY_WINDOW_CLOSED":     out.ExitPolicy,
	"CONFIRM_REQUIRED":        out.ExitPolicy,
	"SAFETY_SETTING":          out.ExitPolicy,
	"OTHER_HOME":              out.ExitPolicy,
	"STORE_NEWER":             out.ExitError,
	"STORE_KEY_CHANGED":       out.ExitError,
	"STATE_CORRUPT":           out.ExitError,
	"VAULT_LOCKED":            out.ExitError,
	"MIGRATION_PENDING":       out.ExitConflict,
	"WRITE_FAILED":            out.ExitError,
	"NO_FOLDER":               out.ExitError,
	"FOLDER_UNUSABLE":         out.ExitError,
}

// exitMeanings are the exit codes and what each means.
var exitMeanings = []schemaExit{
	{out.ExitOK, "ok"},
	{out.ExitError, "error"},
	{out.ExitUsage, "usage: the command, an argument or a flag is wrong"},
	{out.ExitNotFound, "not found"},
	{out.ExitConnect, "could not connect"},
	{out.ExitRemote, "the network refused, or some channels of a publish failed"},
	{out.ExitPolicy, "policy: a person must agree, or do it"},
	{out.ExitTimeout, "timeout"},
	{out.ExitConflict, "conflict: the state is not what the command expected"},
}

type schemaExit struct {
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

type schemaFlag struct {
	Name    string `json:"name"`
	Short   string `json:"short,omitempty"`
	Type    string `json:"type"`
	Default string `json:"default,omitempty"`
	Usage   string `json:"usage"`
}

type schemaCommand struct {
	Path  string       `json:"path"`
	Use   string       `json:"use"`
	Short string       `json:"short"`
	Agent string       `json:"agent"`
	Flags []schemaFlag `json:"flags"`
	Data  []string     `json:"data"`
}

type schemaError struct {
	Code string `json:"code"`
	Exit int    `json:"exit"`
}

type schemaResult struct {
	Contract    int             `json:"contract"`
	Commands    []schemaCommand `json:"commands"`
	GlobalFlags []schemaFlag    `json:"global_flags"`
	Errors      []schemaError   `json:"errors"`
	Exits       []schemaExit    `json:"exits"`
}

func (r schemaResult) Text(w *out.Lines) {
	for _, c := range r.Commands {
		w.Linef("%s  %s", c.Use, c.Short)
	}
}

// flagsOf is the flags of fs but help, and but the hidden ones unless
// hidden is set.
func flagsOf(fs *pflag.FlagSet, hidden bool) []schemaFlag {
	flags := []schemaFlag{}
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden && !hidden || f.Name == "help" {
			return
		}
		flags = append(flags, schemaFlag{Name: f.Name, Short: f.Shorthand, Type: f.Value.Type(), Default: f.DefValue, Usage: f.Usage})
	})
	return flags
}

// schemaOf is every command of root that runs and holds no others, with
// its flags and the fields of its data, every error code and every exit
// code. The global flags hold --yes, which every command takes, though the
// help shows it only where it can be needed.
func schemaOf(root *cobra.Command) schemaResult {
	r := schemaResult{Contract: out.Contract, Commands: []schemaCommand{}, GlobalFlags: flagsOf(root.PersistentFlags(), true)}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			if sub.Runnable() && !sub.HasSubCommands() {
				use := commandLine(sub)
				r.Commands = append(r.Commands, schemaCommand{
					Path: strings.Join(strings.Fields(sub.CommandPath())[1:], " "), Use: string(use),
					Short: sub.Short, Agent: ruleOf(sub), Flags: flagsOf(sub.LocalNonPersistentFlags(), false),
					Data: dataFields(strings.Join(strings.Fields(sub.CommandPath())[1:], " ")),
				})
			}
			walk(sub)
		}
	}
	walk(root)
	sort.Slice(r.Commands, func(i, j int) bool { return r.Commands[i].Path < r.Commands[j].Path })
	for code, exit := range errorCodes {
		r.Errors = append(r.Errors, schemaError{code, exit})
	}
	sort.Slice(r.Errors, func(i, j int) bool { return r.Errors[i].Code < r.Errors[j].Code })
	r.Exits = exitMeanings
	return r
}

func schemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Every command with its flags and data fields, every error code and exit code, machine-readable",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out.P.Print("schema", schemaOf(cmd.Root()), nil)
			return nil
		},
	}
}
