// Package cli wires every kongkow command.
package cli

import (
	"context"
	"errors"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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
	begun = false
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
	if !begun { // it failed before PersistentPreRunE: an unknown command or flag
		if g.output == "" {
			g.output = outputFlag(args)
		}
		_, _ = begin() // a wrong -o keeps the format from KONGKOW_OUTPUT or the terminal
	}
	name := "kongkow"
	if cmd != nil {
		name = envelopeName(cmd)
	}
	return out.P.Fail(name, toErr(err))
}

// outputFlag is the value of -o or --output in args, read by hand for a
// command that failed before cobra read its flags.
func outputFlag(args []string) string {
	v := ""
	for i, a := range args {
		switch {
		case a == "--":
			return v
		case a == "-o" || a == "--output":
			if i+1 < len(args) {
				v = args[i+1]
			}
		case strings.HasPrefix(a, "--output="):
			v = strings.TrimPrefix(a, "--output=")
		case strings.HasPrefix(a, "-o"):
			v = strings.TrimPrefix(strings.TrimPrefix(a, "-o"), "=")
		}
	}
	return v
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
	var showVersion bool
	root := &cobra.Command{
		Use:           "kongkow",
		Short:         "Draft, schedule and publish your social media posts locally. For you and your AI agent.",
		Long:          "Draft, schedule and publish your social media posts locally. For you and your AI agent.\n\n" + startBlock,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			fromSetting, err := begin()
			if err != nil {
				return err
			}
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
			if showVersion {
				printVersion()
				return nil
			}
			return cmd.Help()
		},
	}
	// the tree is the spec's (docs/design/command-structure-v1.md)
	root.CompletionOptions.DisableDefaultCmd = true
	root.SuggestionsMinimumDistance = 2 // cobra's default, which SuggestionsFor does not apply by itself
	root.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return unknownCommand(cmd, args[0])
		}
		return nil
	}
	root.SetFlagErrorFunc(flagError)
	root.PersistentFlags().StringVarP(&g.output, "output", "o", "", "json|text (default: text at a terminal, json when piped)")
	root.PersistentFlags().BoolVar(&g.pretty, "pretty", false, "indent JSON")
	root.PersistentFlags().BoolVar(&g.dryRun, "dry-run", false, "show what would change or be sent; write and send nothing")
	// every command takes --yes; only those that can need it show it (helpTexts)
	bindYes(root.PersistentFlags())
	root.PersistentFlags().Lookup("yes").Hidden = true
	root.Flags().BoolVar(&showVersion, "version", false, "print the version, the same as kongkow version")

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
		sourceCmd(),
		statusCmd(),
		commentsCmd(),
		agentCmd(),
		auditCmd(),
		doctorCmd(),
	)
	helpTexts(root)
	nouns(root)
	usageOnArgs(root)
	unknownHelp(root)
	return root
}

// unknownHelp makes `kongkow help WORD`, for a word that is no command, the
// same usage error as `kongkow WORD`. cobra's help command tells that only
// when the root has no Args of its own, and the root has (see newRoot).
func unknownHelp(root *cobra.Command) {
	root.InitDefaultHelpCmd()
	for _, c := range root.Commands() {
		if c.Name() != "help" {
			continue
		}
		show := c.Run
		c.Run = nil
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if found, rest, err := cmd.Root().Find(args); err == nil && found == cmd.Root() && len(rest) > 0 {
				return unknownCommand(found, rest[0])
			}
			show(cmd, args)
			return nil
		}
	}
}

// begun is whether begin ran in this run.
var begun bool

// begin sets up the printer for one run: the time, the dry-run mode and the
// output format. fromSetting is true when neither -o nor KONGKOW_OUTPUT chose
// the format, so the store's setting may.
func begin() (fromSetting bool, err error) {
	begun = true
	out.P.Reset()
	out.P.Start = time.Now()
	out.P.Version = Version
	out.P.DryRun = g.dryRun
	store.DryRun = g.dryRun
	// a dry run asks Meta for no new token: it could not keep it
	dest.SaveRefreshed = saveRefreshed
	dest.LinkedInCalls = storeCalls{}
	if g.dryRun {
		dest.SaveRefreshed = nil
	}
	out.P.Pretty = g.pretty
	if g.output != "" {
		f, ok := outputFormat(g.output)
		if !ok {
			return false, out.Usage("-o is json or text, not %s", out.Quote(g.output))
		}
		out.P.Format = f
		return false, nil
	}
	if f, ok := outputFormat(os.Getenv("KONGKOW_OUTPUT")); ok {
		out.P.Format = f
		return false, nil
	}
	if term.IsTerminal(int(os.Stdout.Fd())) {
		out.P.Format = "text"
	} else {
		out.P.Format = "json"
	}
	return true, nil
}

// usageOnArgs makes a wrong number of arguments a usage error, exit 2, in
// the format -o asked for. cobra checks the count before PersistentPreRunE,
// so begin runs here first.
func usageOnArgs(c *cobra.Command) {
	for _, sub := range c.Commands() {
		if check := sub.Args; check != nil {
			sub.Args = func(cmd *cobra.Command, args []string) error {
				if check(cmd, args) == nil {
					return nil
				}
				if _, err := begin(); err != nil {
					return err
				}
				return out.Usage("wrong number of arguments (%d) for %s", len(args), commandLine(cmd))
			}
		}
		usageOnArgs(sub)
	}
}

// unknownCommand is the usage error for word, which is no command of
// parent. The word is outside text, quoted; a command it is close to is
// named in the hint.
func unknownCommand(parent *cobra.Command, word string) error {
	hint := out.Said(out.UsageHint)
	// every name starts with "", so an empty word gets no suggestion
	if near := parent.SuggestionsFor(word); word != "" && len(near) > 0 {
		hint = out.Sayf("did you mean `%s %s`? %s", commandLine(parent), near[0], hint)
	}
	return out.Errf(out.ExitUsage, "USAGE", hint, "unknown command %s for %s", out.Quote(word), commandLine(parent))
}

// flagError is the usage error for a flag that cobra could not read. Each
// flag the person typed is outside text, quoted; a flag kongkow defines is
// its own word.
func flagError(cmd *cobra.Command, err error) error {
	var (
		notExist *pflag.NotExistError
		noValue  *pflag.ValueRequiredError
		badValue *pflag.InvalidValueError
		syntax   *pflag.InvalidSyntaxError
	)
	switch {
	case errors.As(err, &notExist):
		if group := notExist.GetSpecifiedShortnames(); group != "" {
			flag := "-" + notExist.GetSpecifiedName()
			if "-"+group == flag {
				return out.Usage("unknown flag %s for %s", out.Quote(flag), commandPath(cmd))
			}
			return out.Usage("unknown flag %s in %s for %s", out.Quote(flag), out.Quote("-"+group), commandPath(cmd))
		}
		return out.Usage("unknown flag %s for %s", out.Quote("--"+notExist.GetSpecifiedName()), commandPath(cmd))
	case errors.As(err, &noValue):
		return out.Usage("flag %s needs a value", flagName(noValue.GetFlag(), noValue.GetSpecifiedShortnames() != ""))
	case errors.As(err, &badValue):
		f := badValue.GetFlag()
		return out.Usage("invalid value %s for flag %s: want %s", out.Quote(badValue.GetValue()), flagName(f, false), out.Sayf("%s", f.Value.Type()))
	case errors.As(err, &syntax):
		return out.Usage("bad flag syntax %s for %s", out.Quote(syntax.GetSpecifiedFlag()), commandPath(cmd))
	}
	return out.Usage("%v", err)
}

// flagName is the name of f as kongkow writes it, -o when short, else --output.
func flagName(f *pflag.Flag, short bool) out.Said {
	if short && f.Shorthand != "" {
		return out.Sayf("-%s", f.Shorthand)
	}
	return out.Sayf("--%s", f.Name)
}

// onlyGroupKey marks a group whose only run is the one nouns gave it.
const onlyGroupKey = "kongkow.only-group"

// setKey sets m[k] = v, making m when it is nil.
func setKey(m map[string]string, k, v string) map[string]string {
	if m == nil {
		m = map[string]string{}
	}
	m[k] = v
	return m
}

// nouns gives every command that holds others, below root, a run that
// refuses words it does not know: `kongkow post bogus` is a usage error, not
// the help of post with exit 0, and names a close command (`post creat`
// suggests `kongkow post create`). With no words it prints its help.
func nouns(c *cobra.Command) {
	for _, sub := range c.Commands() {
		if sub.HasSubCommands() {
			sub.SuggestionsMinimumDistance = c.Root().SuggestionsMinimumDistance
			if !sub.Runnable() { // a group with a run of its own keeps it
				sub.Args = cobra.ArbitraryArgs
				sub.RunE = func(cmd *cobra.Command, args []string) error {
					if len(args) > 0 {
						return unknownCommand(cmd, args[0])
					}
					return cmd.Help()
				}
				sub.Annotations = setKey(sub.Annotations, onlyGroupKey, "yes")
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
// forgot to clean its own error does not show one. Each text is then cut
// to maxErrText bytes, so a service that answers with a huge body cannot
// flood the output.
func toErr(err error) *out.Error {
	return typedErr(err).Map(dest.Redact).Map(capText)
}

// errText is err as one row of a result shows it: tokens hidden, then cut
// as toErr cuts it.
func errText(err error) string { return capText(dest.Redact(out.Plain(err))) }

// withWarning is err with warning before its hint: a command that fails
// prints no result row, which would show it.
func withWarning(err error, warning out.Said) error {
	if warning == "" {
		return err
	}
	return typedErr(err).Warn(warning)
}

// typedErr is err as an *out.Error, with the code its kind has.
func typedErr(err error) *out.Error {
	var e *out.Error
	switch {
	case errors.As(err, &e):
	case errors.Is(err, dest.ErrTimeout):
		e = out.Errf(out.ExitTimeout, "TIMEOUT", "the service did not answer in time; try again later", "%v", err)
	case errors.Is(err, dest.ErrUnreachable) && !errors.Is(err, context.Canceled):
		e = out.Errf(out.ExitConnect, "CONNECT_FAILED", "check the network and the channel's address, then try again", "%v", err)
	case errors.Is(err, dest.ErrRefused):
		e = out.Errf(out.ExitRemote, "REMOTE_REFUSED", "read the service's message: a refused credential is fixed by a person with `kongkow credential KIND edit NAME`; a rate limit or a server error passes with time", "%v", err)
	default:
		e = out.Errf(out.ExitError, "ERROR", "read the message; `kongkow doctor` checks this computer's setup", "%v", err)
	}
	return e
}

// maxErrText is the most bytes of one error text that kongkow prints.
const maxErrText = 4096

// capText keeps the start of s, at most maxErrText bytes cut on a whole
// character, and says how much was left out.
func capText(s string) string {
	if len(s) <= maxErrText {
		return s
	}
	n := maxErrText
	// step back to the start of the character the cut would split
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + " [cut: " + strconv.Itoa(len(s)-n) + " more bytes]"
}

// noticeText is a stored reason as a NOTICE line or a row of text shows it: tokens hidden, then cut
// as an error is (toErr), as a stored answer of a service can be huge.
func noticeText(s string) string { return capText(dest.Redact(s)) }

func countOf(n int, singular string) out.Said {
	if n == 1 {
		return out.Sayf("1 %s", singular)
	}
	return out.Sayf("%d %ss", n, singular)
}
