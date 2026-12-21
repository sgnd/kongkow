package cli

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

func credentialCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "credential",
		Short: "Keep what channels log in with, sealed in the vault",
		Long: `A credential is what a channel logs in with: a token (Telegram, Mastodon)
or a password with a user name (Bluesky). Its value is sealed in the vault,
never printed and never given on the command line; a person types it at a
terminal or pipes it on stdin. Each credential is tied to the one provider
and host it was added for, and kongkow sends it nowhere else.`,
	}
	c.AddCommand(credentialListCmd(""))
	for _, kind := range vault.Kinds {
		k := &cobra.Command{Use: kind, Short: kindShort[kind]}
		k.AddCommand(credentialAddCmd(kind), credentialEditCmd(kind), credentialListCmd(kind),
			credentialShowCmd(kind), credentialRenameCmd(kind), credentialRemoveCmd(kind))
		c.AddCommand(k)
	}
	return c
}

var kindShort = map[string]string{
	vault.Token:    "Tokens: one value, for Telegram and Mastodon",
	vault.Password: "Passwords: a user name and a value, for Bluesky",
}

// credentialFlags are the flags of `add` and `edit`.
type credentialFlags struct {
	provider, server, user string
}

func (f *credentialFlags) bind(c *cobra.Command, kind string) {
	if kind == vault.Token {
		c.Flags().StringVar(&f.provider, "provider", "", "the provider it is for: telegram or mastodon")
		c.Flags().StringVar(&f.server, "server", "", "mastodon: the instance it is for, like https://mastodon.social")
		return
	}
	c.Flags().StringVar(&f.user, "user", "", "the user name, for Bluesky the handle")
}

// binding is the provider and host a credential of kind is for. A token
// names its provider, and a Mastodon token its instance; a password is for
// Bluesky.
func binding(kind string, f *credentialFlags) (provider, host string, err error) {
	provider = store.Bluesky
	if kind == vault.Token {
		provider = f.provider
		switch provider {
		case store.Telegram:
			if f.server != "" {
				return "", "", out.Usage("--server is for mastodon only: a telegram token goes to telegram's own service")
			}
		case store.Mastodon:
			if f.server == "" {
				return "", "", out.Usage("a mastodon token needs --server https://INSTANCE, the instance it is for")
			}
			if err := checkText("server", f.server, ""); err != nil {
				return "", "", err
			}
		case "":
			return "", "", out.Usage("a token needs the provider it is for: --provider telegram, or --provider mastodon --server https://INSTANCE")
		default:
			return "", "", out.Usage("provider %s takes no token; use telegram or mastodon", out.Quote(provider))
		}
	}
	host, err = dest.CredentialHost(&store.Channel{Provider: provider, Server: f.server})
	if err != nil {
		return "", "", out.Usage("%v", err)
	}
	return provider, host, nil
}

// readValue reads a credential's value: hidden at a terminal, or from
// stdin when it is piped. Tests replace it.
var readValue = func() (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		out.Prompt("Value: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		out.Prompt("\n")
		return string(b), err
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, maxValue+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxValue {
		return "", out.Usage("the value on stdin is longer than %d bytes", maxValue)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

// maxValue is the longest value a credential takes.
const maxValue = 64 << 10

// value reads a value and refuses an empty one.
func value() (string, error) {
	v, err := readValue()
	if err != nil {
		return "", err
	}
	if v == "" {
		return "", out.Usage("the value is empty; type it at the prompt, or pipe it on stdin")
	}
	return v, nil
}

func credentialAddCmd(kind string) *cobra.Command {
	var f credentialFlags
	c := &cobra.Command{
		Use:   "add NAME",
		Short: "Add a " + kind + ": typed hidden at a terminal, or piped on stdin",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := store.CheckName("credential", name); err != nil {
				return err
			}
			provider, host, err := binding(kind, &f)
			if err != nil {
				return err
			}
			if kind == vault.Password {
				if f.user == "" {
					return out.Usage("a password needs --user, the user name it logs in with")
				}
				if err := checkText("user", f.user, ""); err != nil {
					return err
				}
			}
			if _, err := vault.Get(name); err == nil {
				return exists("credential", name, "replace its value with `kongkow credential KIND edit NAME`, or pick another name")
			} else if !errors.Is(err, vault.ErrNotFound) {
				return err
			}
			if g.dryRun {
				out.P.Print("credential "+kind+" add", map[string]any{"name": name, "kind": kind, "provider": provider, "host": host, "action": "would_add"}, nil)
				return nil
			}
			v, err := value()
			if err != nil {
				return err
			}
			if err := vault.Set(name, v, kind, f.user, provider, host); err != nil {
				return err
			}
			audit("credential "+kind+" add", true, map[string]any{"name": name, "provider": provider, "host": host})
			out.P.Print("credential "+kind+" add", map[string]any{"name": name, "kind": kind, "provider": provider, "host": host, "action": "added"}, nil)
			return nil
		},
	}
	f.bind(c, kind)
	return personOnly(c)
}

func credentialEditCmd(kind string) *cobra.Command {
	var f credentialFlags
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Replace the value of a " + kind + ", the same way as add; every channel using it follows",
		Long: "Replaces the value, typed hidden at a terminal or piped on stdin. Without --provider (token) " +
			"or --user (password) the credential keeps what it had; one tied to no host needs them.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			info, err := findCredential(name, kind)
			if err != nil {
				return err
			}
			if kind == vault.Token && !cmd.Flags().Changed("provider") {
				f.provider = info.Provider
				if f.provider == store.Mastodon && !cmd.Flags().Changed("server") {
					f.server = "https://" + info.Host
				}
			}
			provider, host, err := binding(kind, &f)
			if err != nil {
				return err
			}
			user := info.User
			if kind == vault.Password {
				if cmd.Flags().Changed("user") {
					if err := checkText("user", f.user, info.User); err != nil {
						return err
					}
					user = f.user
				}
				if user == "" {
					return out.Usage("a password needs --user, the user name it logs in with")
				}
			}
			if g.dryRun {
				out.P.Print("credential "+kind+" edit", map[string]any{"name": name, "kind": kind, "provider": provider, "host": host, "action": "would_change"}, nil)
				return nil
			}
			v, err := value()
			if err != nil {
				return err
			}
			if err := vault.Set(name, v, kind, user, provider, host); err != nil {
				return err
			}
			audit("credential "+kind+" edit", true, map[string]any{"name": name, "provider": provider, "host": host})
			out.P.Print("credential "+kind+" edit", map[string]any{"name": name, "kind": kind, "provider": provider, "host": host, "action": "changed"}, nil)
			return nil
		},
	}
	f.bind(c, kind)
	return personOnly(c)
}

// findCredential is the credential name of kind.
func findCredential(name, kind string) (vault.Info, error) {
	info, err := vault.Get(name)
	if errors.Is(err, vault.ErrNotFound) {
		return info, credentialNotFound(name)
	}
	if err != nil {
		return info, err
	}
	if info.Kind != kind {
		return info, out.Errf(out.ExitNotFound, "CREDENTIAL_NOT_FOUND",
			"use `kongkow credential KIND` with the kind the message names",
			"credential %s is a %s, not a %s", store.ShowName(name), info.Kind, kind)
	}
	return info, nil
}

// credentialRow is a credential as the list and show commands give it:
// never its value.
type credentialRow struct {
	vault.Info
	UsedBy []string `json:"used_by"`
}

type credentialListResult struct {
	Credentials []credentialRow `json:"credentials"`
}

// forWhat says where a credential may be sent.
func forWhat(i vault.Info) out.Said {
	if i.Provider == "" {
		return "tied to no host, so kongkow sends it nowhere: a person adds it again with edit"
	}
	return out.Sayf("for %s at %s", i.Provider, i.Host)
}

func credentialLine(r credentialRow) out.Said {
	line := out.Sayf("%s  %s  %s", store.ShowName(r.Name), r.Kind, forWhat(r.Info))
	if r.User != "" {
		line = out.Sayf("%s  user %s", line, r.User)
	}
	if !r.UpdatedAt.IsZero() {
		line = out.Sayf("%s  changed %s", line, out.Time(r.UpdatedAt, "2006-01-02 15:04"))
	}
	if len(r.UsedBy) > 0 {
		line = out.Sayf("%s  used by %s", line, out.List(r.UsedBy))
	}
	return line
}

func (r credentialListResult) Text(w *out.Lines) {
	if len(r.Credentials) == 0 {
		w.Fixed("No credentials yet. A person adds one with `kongkow credential token add NAME --provider telegram`.\n")
		return
	}
	for _, c := range r.Credentials {
		w.Linef("%s", credentialLine(c))
	}
}

// credentialRows is every credential of kind ("": every kind) with the
// channels that use it.
func credentialRows(kind string) ([]credentialRow, error) {
	list, err := vault.List()
	if err != nil {
		return nil, err
	}
	st, err := store.Load()
	if err != nil {
		return nil, err
	}
	rows := []credentialRow{}
	for _, i := range list {
		if kind != "" && i.Kind != kind {
			continue
		}
		rows = append(rows, credentialRow{Info: i, UsedBy: usedBy(st, i.Name)})
	}
	return rows, nil
}

// usedBy is the names of the channels that log in with credential name.
func usedBy(st *store.State, name string) []string {
	users := []string{}
	for _, c := range st.SortedChannels() {
		if c.Credential == vault.Ref(name) {
			users = append(users, c.Name)
		}
	}
	return users
}

func credentialListCmd(kind string) *cobra.Command {
	short, command := "List every credential: name, kind, host, when it changed and the channels that use it", "credential list"
	if kind != "" {
		short, command = "List the "+kind+"s", "credential "+kind+" list"
	}
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   short,
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			rows, err := credentialRows(kind)
			if err != nil {
				return err
			}
			out.P.Print(command, credentialListResult{Credentials: rows}, nil)
			return nil
		},
	}
}

func (r credentialRow) Text(w *out.Lines) { w.Linef("%s", credentialLine(r)) }

func credentialShowCmd(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show one " + kind + ": no value, no part of it",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			info, err := findCredential(args[0], kind)
			if err != nil {
				return err
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			out.P.Print("credential "+kind+" show", credentialRow{Info: info, UsedBy: usedBy(st, info.Name)}, nil)
			return nil
		},
	}
}

func credentialRenameCmd(kind string) *cobra.Command {
	return personOnly(&cobra.Command{
		Use:     "rename NAME NEW",
		Aliases: []string{"mv"},
		Short:   "Rename a " + kind + " in every channel",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, to := args[0], args[1]
			if err := store.CheckName("credential", to); err != nil {
				return err
			}
			if _, err := findCredential(name, kind); err != nil {
				return err
			}
			if _, err := vault.Get(to); err == nil {
				return exists("credential", to, "pick another name")
			}
			if g.dryRun {
				out.P.Print("credential "+kind+" rename", map[string]any{"name": name, "new": to, "action": "would_rename"}, nil)
				return nil
			}
			if err := vault.Rename(name, to); err != nil {
				return err
			}
			// the vault and the channels are two write steps: a stop
			// between them leaves channels naming the old name, which
			// `kongkow doctor` shows and `channel PROVIDER edit` fixes
			err := store.Update(func(s *store.State) error {
				for _, c := range s.Channels {
					if c.Credential == vault.Ref(name) {
						c.Credential = vault.Ref(to)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("credential "+kind+" rename", true, map[string]any{"name": name, "new": to})
			out.P.Print("credential "+kind+" rename", map[string]any{"name": name, "new": to, "action": "renamed"}, nil)
			return nil
		},
	})
}

func credentialRemoveCmd(kind string) *cobra.Command {
	return personOnly(&cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a " + kind + "; refused while a channel uses it",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if _, err := findCredential(name, kind); err != nil {
				return err
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			if users := usedBy(st, name); len(users) > 0 {
				return out.Errf(out.ExitConflict, "CREDENTIAL_IN_USE",
					"give those channels another credential with `kongkow channel PROVIDER edit NAME --credential OTHER`, or remove them, first",
					"credential %s is used by %s", store.ShowName(name), out.List(users))
			}
			if g.dryRun {
				out.P.Print("credential "+kind+" remove", map[string]any{"name": name, "action": "would_remove"}, nil)
				return nil
			}
			if err := vault.Delete(name); err != nil {
				return err
			}
			audit("credential "+kind+" remove", true, map[string]any{"name": name})
			out.P.Print("credential "+kind+" remove", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	})
}
