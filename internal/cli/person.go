package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Who may run a command: every command carries one of these as its
// annotation agentKey (docs/design/command-structure-v1.md, section 6).
// A command without one is allowed.
const (
	agentKey = "kongkow/agent"

	// agentAllowed: an AI agent and a person run it alike.
	agentAllowed = "allowed"
	// agentRefused: a person only. An AI agent gets NEEDS_PERSON before the
	// command does anything, whatever flags it gives.
	agentRefused = "refused"
	// agentDepends: the command itself refuses an AI agent for some flags
	// or some channels, and names them in its help.
	agentDepends = "depends"
)

// personOnly marks c as a command for a person only.
func personOnly(c *cobra.Command) *cobra.Command { return withRule(c, agentRefused) }

// depends marks c as a command that refuses an AI agent in some cases.
func depends(c *cobra.Command) *cobra.Command { return withRule(c, agentDepends) }

func withRule(c *cobra.Command, rule string) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[agentKey] = rule
	return c
}

// ruleOf is who may run c.
func ruleOf(c *cobra.Command) string {
	if r := c.Annotations[agentKey]; r != "" {
		return r
	}
	return agentAllowed
}

// guardPerson stops an AI agent at a command for a person only.
func guardPerson(cmd *cobra.Command) error {
	if ruleOf(cmd) != agentRefused || !isAgent() {
		return nil
	}
	return needsPerson(cmd, "this command")
}

// needsPerson is the refusal of what an AI agent may not do: it names the
// command for the person to run, in kongkow's own words with placeholders,
// and no flag lets it through.
func needsPerson(cmd *cobra.Command, what out.Said) error {
	return out.Errf(out.ExitPolicy, "NEEDS_PERSON",
		out.Sayf("stop and ask the person to run `%s` with the same arguments at their terminal; --yes from an AI agent does not count", commandLine(cmd)),
		"%s needs a person: an AI agent cannot run %s", what, commandLine(cmd)).NoFlag()
}

// commandLine is the command line of cmd with the placeholders of its
// arguments, as `kongkow channel telegram add NAME`. Each word is one of
// kongkow's own, shown bare.
func commandLine(cmd *cobra.Command) out.Said {
	parts := strings.Fields(cmd.CommandPath())
	if use := strings.Fields(cmd.Use); len(use) > 1 {
		parts = append(parts, use[1:]...)
	}
	return ownWords(parts)
}

// commandPath is the command line of cmd without placeholders, as
// `kongkow post list`.
func commandPath(cmd *cobra.Command) out.Said {
	return ownWords(strings.Fields(cmd.CommandPath()))
}

// ownWords joins words that are kongkow's own, each shown bare.
func ownWords(parts []string) out.Said {
	words := make([]out.Said, len(parts))
	for i, p := range parts {
		words[i] = out.Sayf("%s", p)
	}
	return out.Join(words, " ")
}

// channelNotFound is the error for a channel name no channel has.
func channelNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "CHANNEL_NOT_FOUND",
		"check the name; `kongkow channel PROVIDER list` or `kongkow list` shows channels",
		"channel %s is not in the store", store.ShowName(name))
}

func postNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
		"check the name; `kongkow post list` shows posts",
		"post %s is not in the store", store.ShowName(name))
}

func groupNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "GROUP_NOT_FOUND",
		"check the name; `kongkow group list` shows groups",
		"group %s is not in the store", store.ShowName(name))
}

func bookmarkNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "BOOKMARK_NOT_FOUND",
		"check the name; `kongkow bookmark list` shows bookmarks",
		"bookmark %s is not in the store", store.ShowName(name))
}

func credentialNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "CREDENTIAL_NOT_FOUND",
		"check the name; `kongkow credential list` shows credentials",
		"credential %s is not in the vault", store.ShowName(name))
}

func itemNotFound(id string) error {
	return out.Errf(out.ExitNotFound, "SCHEDULE_NOT_FOUND",
		"check the ID; `kongkow schedule list` shows scheduled items",
		"scheduled item %s is not in the store", store.ShowName(id))
}

// exists is the error for a new name that is taken.
func exists(noun out.Said, name string, hint out.Said) error {
	return out.Errf(out.ExitConflict, "EXISTS", hint, "%s %s already exists", noun, store.ShowName(name))
}
