package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

func secretCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "secret",
		Short: "Manage the local vault",
	}
	c.AddCommand(secretSetCmd(), secretListCmd(), secretShowCmd(), secretRmCmd())
	return c
}

// secretHelp says which flags tie a secret to its host.
const secretHelp out.Said = "--kind telegram, --kind bluesky, or --kind mastodon --target https://INSTANCE"

func secretSetCmd() *cobra.Command {
	var value, kind, target string
	c := &cobra.Command{
		Use:   "set NAME",
		Short: "Store a secret in the vault for one kind of destination and its host",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := checkSecretName(name); err != nil {
				return err
			}
			host, err := secretHost(kind, target)
			if err != nil {
				return err
			}
			if value == "" {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return out.Errf(out.ExitPolicy, "NEEDS_PERSON",
						"run the same `kongkow secret set` at your terminal, or pass --value",
						"a secret value needs a person at a terminal or --value")
				}
				out.Prompt("Value: ")
				b, err := term.ReadPassword(int(os.Stdin.Fd()))
				out.Prompt("\n")
				if err != nil {
					return err
				}
				value = string(b)
			}
			if err := vault.Set(name, value, kind, host); err != nil {
				return err
			}
			st, _ := store.Load()
			audit(st, "secret set", true, map[string]any{"name": name, "kind": kind, "host": host})
			out.P.Print("secret set", map[string]any{"name": name, "kind": kind, "host": host, "action": "set"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&value, "value", "", "secret value (prefer prompting at a terminal)")
	c.Flags().StringVar(&kind, "kind", "", "the kind of destination the secret is for: telegram|mastodon|bluesky")
	c.Flags().StringVar(&target, "target", "", "instance URL (mastodon only), like https://mastodon.social")
	return c
}

// checkSecretName refuses a secret name that breaks the name rule, unless
// a secret of that name is in the vault already: a name stored by kongkow
// v0.2.0 or older keeps working where a person names an existing secret,
// to set it again (how a secret tied to no host is repaired) or to point a
// destination at it.
func checkSecretName(name string) error {
	err := store.CheckName("secret", name)
	if err == nil {
		return nil
	}
	has, herr := vault.Has(name)
	if herr != nil {
		return herr
	}
	if has {
		return nil
	}
	return err
}

// secretHost is the host a secret of kind is sent to: the fixed service
// of telegram and bluesky, the instance of mastodon. kongkow sends the
// secret to that host only.
func secretHost(kind, target string) (string, error) {
	switch kind {
	case store.DestTelegram, store.DestBluesky:
		if target != "" {
			return "", out.Usage("--target is for mastodon only: a %s secret goes to %s's own service", kind, kind)
		}
	case store.DestMastodon:
		if target == "" {
			return "", out.Usage("a mastodon secret needs --target https://INSTANCE, the instance it is for")
		}
		if err := checkText("target", target, ""); err != nil {
			return "", err
		}
	case "":
		return "", out.Usage("secret set needs the destination the secret is for: %s", secretHelp)
	default:
		return "", out.Usage("kind %s has no secret; use %s", out.Quote(kind), secretHelp)
	}
	host, err := dest.SecretHost(&store.Dest{Kind: kind, Target: target})
	if err != nil {
		return "", out.Usage("%v", err)
	}
	return host, nil
}

type secretListResult struct {
	Secrets []vault.Info `json:"secrets"`
}

// forWhat says where a secret may be sent.
func forWhat(i vault.Info) out.Said {
	if i.Kind == "" {
		return "tied to no host, so kongkow sends it nowhere: set it again"
	}
	return out.Sayf("for %s at %s", i.Kind, i.Host)
}

func (r secretListResult) Text(w *out.Lines) {
	if len(r.Secrets) == 0 {
		w.Linef("No secrets yet. Add one with `kongkow secret set NAME` and %s", secretHelp)
		return
	}
	for _, s := range r.Secrets {
		w.Linef("%s  %s", store.ShowName(s.Name), forWhat(s))
	}
}

func secretListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List secret names in the vault and the host each is for",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			list, err := vault.List()
			if err != nil {
				return err
			}
			out.P.Print("secret list", secretListResult{Secrets: list}, nil)
			return nil
		},
	}
}

type secretShowResult struct {
	vault.Info
}

func (r secretShowResult) Text(w *out.Lines) {
	if r.UpdatedAt.IsZero() {
		w.Linef("%s is in the vault, %s", store.ShowName(r.Name), forWhat(r.Info))
		return
	}
	w.Linef("%s is in the vault, %s, set %s", store.ShowName(r.Name), forWhat(r.Info), out.Time(r.UpdatedAt, "2006-01-02 15:04"))
}

// secretShowCmd says that a secret exists, where it may be sent and when it
// was set. No command prints a stored value: to change one, set it again.
func secretShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Say whether a secret is in the vault, its host and when it was set",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			list, err := vault.List()
			if err != nil {
				return err
			}
			for _, s := range list {
				if s.Name == args[0] {
					out.P.Print("secret show", secretShowResult{s}, nil)
					return nil
				}
			}
			return out.Errf(out.ExitNotFound, "SECRET_NOT_FOUND",
				"check the name; `kongkow secret list` shows secrets",
				"secret %s is not in the vault", out.Quote(args[0]))
		},
	}
}

func secretRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a secret from the vault",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := vault.Delete(args[0]); err != nil {
				if errors.Is(err, vault.ErrNotFound) {
					return out.Errf(out.ExitNotFound, "SECRET_NOT_FOUND",
						"check the name; `kongkow secret list` shows secrets",
						"secret %s is not in the vault", out.Quote(args[0]))
				}
				return err
			}
			st, _ := store.Load()
			audit(st, "secret rm", true, map[string]any{"name": args[0]})
			out.P.Print("secret rm", map[string]any{"name": args[0], "action": "removed"}, nil)
			return nil
		},
	}
}
