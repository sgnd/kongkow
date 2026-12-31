package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// provider describes one provider of a channel: its own field, and what
// help says about it.
type provider struct {
	name  string
	short string
	field string // chat | server | dir | media-base | visibility: the flag and the field of where posts go
	usage string // what --field holds
	// optional: a channel works without --field (Threads needs its media
	// base only for posts with images)
	optional bool
	long     string // more help for `add`
}

var providers = []provider{
	{store.Telegram, "Telegram chats and channels, sent by a bot", "chat", "the chat ID the bot posts to", false, ""},
	{store.Mastodon, "Mastodon accounts", "server", "the instance, like https://mastodon.social (https only)", false, ""},
	{store.Bluesky, "Bluesky accounts on bsky.social", "", "", false, ""},
	{store.Threads, "Threads profiles, through your own Meta app", "media-base",
		"the public https folder your images are already in, like https://media.example.com/k/; Threads fetches each image from there", true, threadsSetup},
	{store.LinkedIn, "LinkedIn profiles, through your own LinkedIn app", "visibility",
		"who sees each post: public or connections (public when absent)", true, linkedinSetup},
	{store.Facebook, "Facebook Pages, through your own Meta app", "", "", false, facebookSetup},
	{store.Instagram, "Instagram professional accounts, through your own Meta app", "media-base",
		"the public https folder your images are already in, like https://media.example.com/k/; Instagram fetches each image from there", false, instagramSetup},
	{store.File, "folders on this computer: each post becomes a Markdown file", "dir", "the folder posts are written to; a relative one is kept as a full path", false, ""},
}

// threadsSetup is what `channel threads add --help` says a person does in
// Meta first; Kongkow cannot do these steps.
const threadsSetup = `Before you add a Threads channel, do these steps in Meta once:

  1. Create a Meta app with the Threads use case, and add the permissions
     threads_basic and threads_content_publish:
     https://developers.facebook.com/docs/threads/get-started/create-an-app/
  2. Under App roles, add your own Threads profile as a Threads Tester, and
     accept the invitation in Threads, Account settings, Website permissions:
     https://developers.facebook.com/docs/threads/get-started/
  3. Make a Threads user access token for yourself, for example in the Graph
     API Explorer. It lasts one hour, so exchange it for a long-lived one
     (60 days) when you add it:
       kongkow credential token add NAME --provider threads --exchange
     The command asks for the token, then for the app secret, which is used
     for that one request and never stored.

Kongkow refreshes the token before it runs out, when it is at least a day
old. Threads fetches images from a public address: put them in a folder on
your own web host and name it with --media-base. Before a post goes out,
Kongkow fetches each image and checks it is the same file. From 2027-03-22
Meta lets only public profiles of people aged 18 and over use the API.`

// linkedinSetup is what `channel linkedin add --help` says a person does
// in LinkedIn first; Kongkow cannot do these steps.
const linkedinSetup = `Before you add a LinkedIn channel, do these steps in LinkedIn:

  1. Create a LinkedIn developer app, and on its Products tab add
     "Share on LinkedIn" and "Sign In with LinkedIn using OpenID Connect":
     https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin
  2. In the Developer Portal's Token Generator, pick the app, the
     authorization code flow and the scopes openid profile w_member_social,
     approve the request as yourself and copy the token:
     https://learn.microsoft.com/en-us/linkedin/shared/authentication/developer-portal-tools
  3. Add the token, then the channel:
       kongkow credential token add NAME --provider linkedin
       kongkow channel linkedin add NAME --credential NAME

The token lasts 60 days and LinkedIn gives a self-serve app no refresh:
make a new one in the Token Generator, with the same three scopes, and run
kongkow credential token edit NAME. A token with other scopes ends the
earlier ones. Kongkow never asks for the app's client secret. It counts
its calls per token: LinkedIn takes 150 a day per member, reset at
midnight UTC, and a post costs 1 call plus 2 per image.`

// facebookSetup is what `channel facebook add --help` says a person does
// in Meta first; Kongkow cannot do these steps.
const facebookSetup = `Before you add a Facebook channel, do these steps in Meta once:

  1. Create a Meta app of the Business type, or reuse your Threads app, and
     add the permissions pages_show_list, pages_read_engagement,
     pages_manage_posts and pages_read_user_content, and for messages
     pages_manage_metadata and pages_messaging:
     https://developers.facebook.com/docs/graph-api/reference/page/feed/
     https://developers.facebook.com/docs/messenger-platform/conversations
  2. Be an admin of the Page, or hold the tasks CREATE_CONTENT, MANAGE,
     MODERATE and MESSAGING on it, and hold a role on the app:
     https://developers.facebook.com/docs/pages-api/posts
  3. Make a short-lived user access token for the app with those
     permissions in the Graph API Explorer, then add it:
       kongkow credential token add NAME --provider facebook --exchange --page PAGE_ID
     The command asks for the token, the app ID and the app secret. It
     swaps the token for a long-lived one, asks Meta for the Page's own
     token and stores only that. The user tokens and the secret are never
     stored. Leave "Require App Secret" off in the app's settings.
  4. Add the channel: kongkow channel facebook add NAME --credential NAME

A Page token has no expiry date, though Meta ends it when a password
changes or a role or the app is removed. Without App Review the app has
Standard Access: posting and reading the Page's feed work, and messages
work only with people who hold a role on the app, Page or business.
Reading and answering other people needs Advanced Access for
pages_messaging, which you request in the App Dashboard (Business
Verification; see https://developers.facebook.com/docs/graph-api/overview/access-levels).
A reply is sent only within 24 hours of the person's last message.`

// instagramSetup is what `channel instagram add --help` says a person does
// in Meta first; Kongkow cannot do these steps.
const instagramSetup = `Before you add an Instagram channel, do these steps once:

  1. Make the Instagram account a professional account (Business or
     Creator) in the Instagram app:
     https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/get-started
  2. Create a Meta app of the Business type and add the Instagram product
     with the permissions instagram_business_basic and
     instagram_business_content_publish, and for messages
     instagram_business_manage_messages.
  3. In the App Dashboard, Instagram, API setup with Instagram business
     login: add the account, click Generate token next to it, log into
     Instagram and copy the token. It is long-lived (60 days). Add it:
       kongkow credential token add NAME --provider instagram
  4. Add the channel with the folder your images are in:
       kongkow channel instagram add NAME --credential NAME --media-base URL

Kongkow refreshes the token before it runs out, when it is at least a day
old. Past its expiry a person generates a new one and runs kongkow
credential token edit NAME. Instagram fetches images from a public
address and takes JPEG only: put them in a folder on your own web host.
Before a post goes out, Kongkow fetches each image and checks it is the
same file. Publishing and reading the account's own media work on
Standard Access. Messages with people who have no role on the app may
need Advanced Access for instagram_business_manage_messages, which you
request in the App Dashboard (App Review and Business Verification; see
https://developers.facebook.com/docs/instagram-platform/overview).
A reply is sent only within 24 hours of the person's last message.`

func channelCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "channel",
		Short: "Connect the networks and folders posts go to",
	}
	for _, p := range providers {
		c.AddCommand(providerCmd(p))
	}
	return c
}

func providerCmd(p provider) *cobra.Command {
	c := &cobra.Command{
		Use:   p.name,
		Short: "Channels of " + p.short,
	}
	c.AddCommand(channelAddCmd(p), channelListCmd(p), channelShowCmd(p), channelTestCmd(p),
		channelEditCmd(p), channelRenameCmd(p), channelRemoveCmd(p))
	if p.name != store.File {
		c.AddCommand(channelInfoCmd(p))
	}
	if dest.HasFeed(p.name) {
		c.AddCommand(channelFeedCmd(p))
	}
	if dest.HasMessages(p.name) {
		c.AddCommand(channelMessagesCmd(p), channelReplyCmd(p))
	}
	return c
}

// channelFlags are the flags of `add` and `edit`.
type channelFlags struct {
	where, credential, slots, notes, tags, signature string
	protected                                        bool
}

func (f *channelFlags) bind(c *cobra.Command, p provider, edit bool) {
	if p.field != "" {
		c.Flags().StringVar(&f.where, p.field, "", p.usage)
	}
	if p.name != store.File {
		c.Flags().StringVar(&f.credential, "credential", "", "the name of the "+vault.KindFor(p.name)+" credential the channel logs in with")
	}
	slots := "daily post times for --next-slot, local, like 09:00,13:00"
	if edit {
		slots += "; empty clears them"
	}
	c.Flags().StringVar(&f.slots, "slots", "", slots)
	c.Flags().BoolVar(&f.protected, "protected", false, "edits, removal, publishing and replies need a person (experimental: see SECURITY.md)")
	signature := "text added to the end of every post published on the channel, counted in its length check"
	if edit {
		signature += "; empty clears it"
	}
	c.Flags().StringVar(&f.signature, "signature", "", signature)
	c.Flags().StringVar(&f.notes, "notes", "", "free text")
	c.Flags().StringVar(&f.tags, "tags", "", "comma-separated tags")
}

// setWhere puts where posts go on c. A folder is kept as a full path: the
// scheduler runs in another folder than the command that added it.
func setWhere(c *store.Channel, where string) error {
	switch c.Provider {
	case store.Telegram:
		c.Chat = where
	case store.Mastodon:
		c.Server = where
	case store.Threads, store.Instagram:
		c.MediaBase = where
	case store.LinkedIn:
		if err := dest.CheckLinkedInVisibility(where); err != nil {
			return err
		}
		c.Visibility = where
	case store.File:
		if strings.TrimSpace(where) != "" {
			// a quoted ~ reaches Kongkow as it is: it means the home
			// folder, as a shell would make it, not a folder named ~
			if where == "~" || strings.HasPrefix(where, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return out.Usage("--dir %s starts with ~, and the home folder is not known; give the full path", where)
				}
				where = filepath.Join(home, where[1:])
			}
			full, err := filepath.Abs(where)
			if err != nil {
				return err
			}
			where = full
			// a folder that cannot be made is refused now, not at the
			// first publish
			if _, err := dest.CheckDir(where); err != nil {
				return err
			}
		}
		c.Dir = where
	}
	return nil
}

// whereOf is where c sends posts: its chat, server or folder.
func whereOf(c *store.Channel) string {
	switch c.Provider {
	case store.Telegram:
		return c.Chat
	case store.Mastodon:
		return c.Server
	case store.Threads, store.Instagram:
		return c.MediaBase
	case store.LinkedIn:
		return c.Visibility
	case store.File:
		return c.Dir
	}
	return ""
}

// checkChannel checks a channel before it is saved, and a saved one before
// a post goes to it: where it sends, and that its credential is in the
// vault, of the kind its provider needs and added for its host.
func checkChannel(c *store.Channel) error {
	if p := providerOf(c.Provider); p.field != "" && !p.optional && strings.TrimSpace(whereOf(c)) == "" {
		return out.Usage("a %s channel needs --%s", c.Provider, p.field)
	}
	if c.Provider == store.File {
		return nil
	}
	return checkCredential(c)
}

// checkCredential checks that c's credential is in the vault, of the kind
// its provider needs and added for its host.
func checkCredential(c *store.Channel) error {
	host, err := dest.CredentialHost(c)
	if err != nil {
		return out.Usage("%v", err)
	}
	name, ok := vault.RefName(c.Credential)
	if !ok {
		return out.Usage("a %s channel needs --credential NAME", c.Provider)
	}
	// the host first: a credential added for another host is refused
	// whatever its kind
	err = vault.CheckFor(c.Credential, c.Provider, host)
	if errors.Is(err, vault.ErrNotFound) {
		return credentialNotFound(name)
	}
	return err
}

// checkCredentialName refuses a --credential name that breaks the name
// rule, unless a credential of that name is in the vault already: a name
// stored by kongkow v0.2.0 or older keeps working where a person names an
// existing one.
func checkCredentialName(name string) error {
	err := store.CheckName("credential", name)
	if err == nil {
		return nil
	}
	if _, gerr := vault.Get(name); gerr == nil {
		return nil
	} else if !errors.Is(gerr, vault.ErrNotFound) {
		return gerr
	}
	return err
}

func providerOf(name string) provider {
	for _, p := range providers {
		if p.name == name {
			return p
		}
	}
	return provider{name: name}
}

// findChannel is the channel name of provider p in s.
func findChannel(s *store.State, p, name string) (*store.Channel, error) {
	c := s.Channels[name]
	if c == nil {
		return nil, channelNotFound(name)
	}
	if c.Provider != p {
		return nil, out.Errf(out.ExitNotFound, "CHANNEL_NOT_FOUND",
			"use `kongkow channel PROVIDER` with the provider the message names",
			"channel %s is a %s channel, not a %s one", store.ShowName(name), c.Provider, p)
	}
	return c, nil
}

// addDoes is the first line of `add --help`: what it checks and whether
// it calls the network.
func addDoes(provider string) string {
	switch provider {
	case store.LinkedIn:
		return "Saves the channel after checking its flags. It asks LinkedIn once for the member of the token; `test` checks the rest."
	case store.Facebook:
		return "Saves the channel after checking its flags. It asks Meta once for the Page of the token; `test` checks the rest."
	case store.Instagram:
		return "Saves the channel after checking its flags. It asks Meta once for the account of the token; `test` checks the rest."
	}
	return "Saves the channel after checking its flags. It does not call the network: `test` does."
}

func channelAddCmd(p provider) *cobra.Command {
	var f channelFlags
	c := &cobra.Command{
		Use:   "add NAME",
		Short: "Add a " + p.name + " channel",
		Long:  strings.TrimSpace(addDoes(p.name) + "\n\n" + p.long),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if p.field == "media-base" && f.where != "" {
				base, err := checkMediaBase(cmd.Context(), f.where)
				if err != nil {
					return err
				}
				f.where = base
			}
			if err := store.CheckName("channel", name); err != nil {
				return err
			}
			for flag, v := range map[string]string{p.field: f.where, "notes": f.notes} {
				if err := checkText(flag, v, ""); err != nil {
					return err
				}
			}
			tags := splitCSV(f.tags)
			if err := checkTexts("tags", tags, nil); err != nil {
				return err
			}
			if err := checkSignature(f.signature, ""); err != nil {
				return err
			}
			slots, err := parseSlots(f.slots)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			ch := &store.Channel{
				Name: name, Provider: p.name, Protected: f.protected, Slots: slots,
				Tags: tags, Notes: f.notes, Signature: f.signature, CreatedAt: now, UpdatedAt: now,
			}
			if err := setWhere(ch, f.where); err != nil {
				return err
			}
			if f.credential != "" {
				if err := checkCredentialName(f.credential); err != nil {
					return err
				}
				ch.Credential = vault.Ref(f.credential)
			}
			if err := checkChannel(ch); err != nil {
				return err
			}
			// LinkedIn: the member ID of the token, read once, before the
			// state lock is taken; a dry run calls nothing
			if p.name == store.LinkedIn && !g.dryRun {
				if ch.Member, err = linkedinMember(cmd.Context(), ch); err != nil {
					return err
				}
			}
			// Facebook: the Page of the token, read once, the same way
			if p.name == store.Facebook && !g.dryRun {
				if ch.Page, err = facebookPage(cmd.Context(), ch); err != nil {
					return err
				}
			}
			// Instagram: the account of the token, read once, the same way
			if p.name == store.Instagram && !g.dryRun {
				if ch.Account, err = instagramAccount(cmd.Context(), ch); err != nil {
					return err
				}
			}
			err = store.Update(func(s *store.State) error {
				if s.Channels[name] != nil {
					return exists("channel", name, "change it with `kongkow channel PROVIDER edit NAME`, or pick another name")
				}
				s.Channels[name] = ch
				return nil
			})
			if err != nil {
				return err
			}
			audit("channel "+p.name+" add", true, map[string]any{"name": name})
			out.P.Print("channel "+p.name+" add", map[string]any{"name": name, "provider": p.name, "action": "added"}, nil)
			return nil
		},
	}
	f.bind(c, p, false)
	if p.name != store.File {
		personOnly(c)
	}
	return c
}

type channelListResult struct {
	Channels []*store.Channel `json:"channels"`
	// provider is the provider listed, "" for every one: the empty list
	// names the command that adds one of its channels
	provider string
}

func (r channelListResult) Text(w *out.Lines) {
	switch {
	case len(r.Channels) > 0:
	case r.provider != "":
		w.Linef("No %s channels yet. Add one with `kongkow channel %s add NAME`.", r.provider, r.provider)
		return
	default:
		w.Fixed("No channels yet. Add one with `kongkow channel PROVIDER add NAME`.\n")
		return
	}
	for _, c := range r.Channels {
		line := out.Sayf("%s  %s", store.ShowName(c.Name), c.Provider)
		if w := whereOf(c); w != "" {
			line = out.Sayf("%s  %s", line, w)
		}
		if c.Protected {
			line += "  protected"
		}
		w.Linef("%s", line)
	}
}

func channelListCmd(p provider) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the " + p.name + " channels",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := channelListResult{Channels: []*store.Channel{}, provider: p.name}
			for _, c := range st.SortedChannels() {
				if c.Provider == p.name {
					r.Channels = append(r.Channels, c)
				}
			}
			out.P.Print("channel "+p.name+" list", r, nil)
			return nil
		},
	}
}

// channelView is a channel as `show` prints it: the JSON is the channel as
// stored with the groups that hold it, and the text writes a long field
// whole, on rows of its own that each start with "  | " (out.Lines.Record).
type channelView struct {
	*store.Channel
	Groups []string `json:"groups,omitempty"`
}

func (v channelView) Text(w *out.Lines) { w.Record(v) }

func channelShowCmd(p provider) *cobra.Command {
	short := "Show one " + p.name + " channel; its credential by name, never a value"
	if p.name == store.File {
		short = "Show one file channel"
	}
	return &cobra.Command{
		Use:   "show NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			c, err := findChannel(st, p.name, args[0])
			if err != nil {
				return err
			}
			out.P.Print("channel "+p.name+" show", channelView{c, st.GroupsOf(store.KindChannel, c.Name)}, nil)
			return nil
		},
	}
}

func channelTestCmd(p provider) *cobra.Command {
	short := "Check that the network answers and lets Kongkow in; publishes nothing"
	if p.name == store.File {
		short = "Check that the folder is there and Kongkow may write in it"
	}
	return &cobra.Command{
		Use:   "test NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			c, err := findChannel(st, p.name, args[0])
			if err != nil {
				return err
			}
			if err := checkChannel(c); err != nil {
				return err
			}
			if g.dryRun {
				out.P.Print("channel "+p.name+" test", map[string]any{"channel": c.Name, "provider": c.Provider, "action": "would_test"}, nil)
				return nil
			}
			res, err := testChannel(cmd.Context(), c)
			if err != nil {
				return err
			}
			row := testRow{Channel: c.Name, Provider: c.Provider}
			row.fromResult(res)
			out.P.Print("channel "+p.name+" test", row, nil)
			return nil
		},
	}
}

// testRow is the result of testing one channel.
type testRow struct {
	Channel  string `json:"channel"`
	Provider string `json:"provider"`
	OK       bool   `json:"ok"`
	To       string `json:"to,omitempty"` // the chat, the server or the folder it checked
	Detail   string `json:"detail,omitempty"`
	Error    string `json:"error,omitempty"`
	Code     string `json:"code,omitempty"`
	Warning  string `json:"warning,omitempty"`
	// Threads: the token as Meta describes it. LinkedIn: when it expires
	// at the latest, the member and the day's calls.
	TokenExpiresAt   *time.Time  `json:"token_expires_at,omitempty"`
	TokenRefreshedAt *time.Time  `json:"token_refreshed_at,omitempty"`
	Scopes           []string    `json:"scopes,omitempty"`
	Member           string      `json:"member,omitempty"`
	CallsToday       *dest.Quota `json:"calls_today,omitempty"`
	// Facebook: the share of the Page's call budget Meta reports used.
	Usage *dest.Usage `json:"usage,omitempty"`
	// Instagram: the posts of the rolling 24 hours, from Meta.
	PostsToday *dest.Quota `json:"posts_today,omitempty"`
}

// fromResult copies what a test found into r.
func (r *testRow) fromResult(res *dest.Result) {
	r.OK, r.Detail, r.To, r.Warning, r.Scopes = true, res.Detail, res.To, res.Warning, res.Scopes
	r.Member, r.CallsToday, r.Usage, r.PostsToday = res.Member, res.CallsToday, res.Usage, res.PostsToday
	if !res.TokenExpiresAt.IsZero() {
		t := res.TokenExpiresAt
		r.TokenExpiresAt = &t
	}
	if !res.TokenRefreshedAt.IsZero() {
		t := res.TokenRefreshedAt
		r.TokenRefreshedAt = &t
	}
}

func (r testRow) Text(w *out.Lines) {
	switch {
	case g.dryRun:
		w.Linef("%s  would be tested", store.ShowName(r.Channel))
	case r.OK:
		w.Fullf("%s  ok  %s", store.ShowName(r.Channel), r.Detail)
		if r.To != "" {
			w.Linef("  to %s", r.To)
		}
		if r.Member != "" {
			w.Linef("  member %s", r.Member)
		}
		if r.TokenExpiresAt != nil && r.Provider == store.LinkedIn {
			w.Linef("  token  expires by %s (60 days from when it was added)", out.Time(*r.TokenExpiresAt, "2006-01-02"))
		} else if r.TokenExpiresAt != nil {
			line := out.Sayf("  token  long-lived, expires %s", out.Time(*r.TokenExpiresAt, "2006-01-02"))
			if r.TokenRefreshedAt != nil {
				line = out.Sayf("%s, refreshed %s", line, out.Time(*r.TokenRefreshedAt, "2006-01-02"))
			}
			w.Linef("%s", line)
		}
		if len(r.Scopes) > 0 {
			w.Linef("  scopes %s", out.List(r.Scopes))
		}
		if r.Provider == store.Threads && len(r.Scopes) > 0 && !slices.Contains(r.Scopes, "threads_manage_replies") {
			w.Linef("  thread chains: need threads_manage_replies")
		}
		if q := r.CallsToday; q != nil {
			w.Linef("  calls_today %d of %d (%s)", q.Used, q.Total, q.Window)
		}
		if q := r.PostsToday; q != nil {
			w.Linef("  posts  %d of %d in the %s (from Meta)", q.Used, q.Total, q.Window)
		}
		if u := r.Usage; u != nil {
			w.Linef("  usage  %d%% of the Page's 24-hour call budget (from Meta's header)", u.Most())
		}
		if r.Warning != "" {
			w.Fullf("  warning: %s", r.Warning)
		}
	default:
		w.Fullf("%s  failed  %s", store.ShowName(r.Channel), r.Error)
	}
}

// testOne tests the channel c, or says it would in a dry run.
func testOne(ctx context.Context, c *store.Channel) testRow {
	r := testRow{Channel: c.Name, Provider: c.Provider}
	err := checkChannel(c)
	if err == nil && g.dryRun {
		r.OK, r.Detail = true, "would be tested"
		return r
	}
	var res *dest.Result
	if err == nil {
		res, err = testChannel(ctx, c)
	}
	if err != nil {
		r.Error, r.Code = errText(err), toErr(err).Code
		return r
	}
	r.fromResult(res)
	return r
}

// testChannel checks one channel without posting. Tests replace it.
var testChannel = func(ctx context.Context, c *store.Channel) (*dest.Result, error) {
	return dest.Test(ctx, c, vault.ResolveFor)
}

// dryTest is the channel test a dry run of post publish runs. The test
// binary replaces it, so a dry run in a test reaches no network unless
// the test asks for it.
var dryTest = func(ctx context.Context, c *store.Channel) (*dest.Result, error) {
	return testChannel(ctx, c)
}

// linkedinMember reads the member ID of a LinkedIn channel's token. Tests
// replace it.
var linkedinMember = func(ctx context.Context, c *store.Channel) (string, error) {
	return dest.LinkedInMember(ctx, c, vault.ResolveFor)
}

// facebookPage reads the Page of a Facebook channel's token. Tests
// replace it.
var facebookPage = func(ctx context.Context, c *store.Channel) (*store.Page, error) {
	return dest.FacebookPage(ctx, c, vault.ResolveFor)
}

// instagramAccount reads the account of an Instagram channel's token.
// Tests replace it.
var instagramAccount = func(ctx context.Context, c *store.Channel) (*store.Account, error) {
	return dest.InstagramAccount(ctx, c, vault.ResolveFor)
}

// checkMediaBase checks a --media-base. Tests replace it: it
// resolves the host.
var checkMediaBase = dest.CheckMediaBase

func channelEditCmd(p provider) *cobra.Command {
	var f channelFlags
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Change some fields of a " + p.name + " channel",
		Long: "Changes the fields given. Changing where posts go (a folder channel's --dir too), the credential or --protected " +
			"needs a person and --yes, and an AI agent cannot do it: each decides where every later post goes, and who can read it. " +
			"The other fields of a protected channel need --yes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			changed := cmd.Flags().Changed
			slots, err := parseSlots(f.slots)
			if err != nil {
				return err
			}
			// the media base is resolved before the state lock is taken:
			// no network call while it is held
			if p.field == "media-base" && changed(p.field) && f.where != "" {
				base, err := checkMediaBase(cmd.Context(), f.where)
				if err != nil {
					return err
				}
				f.where = base
			}
			guarded := (p.field != "" && changed(p.field)) || changed("credential") || changed("protected")
			if guarded {
				if err := confirm(cmd, "changing where a channel sends posts, its credential or its protection (it decides where every later post goes)"); err != nil {
					return err
				}
			}
			// Facebook: the Page of the new token, Instagram: its account,
			// read before the state lock is taken
			var page *store.Page
			var account *store.Account
			if (p.name == store.Facebook || p.name == store.Instagram) && changed("credential") && f.credential != "" && !g.dryRun {
				if err := checkCredentialName(f.credential); err != nil {
					return err
				}
				probe := &store.Channel{Name: name, Provider: p.name, Credential: vault.Ref(f.credential)}
				if err := checkCredential(probe); err != nil {
					return err
				}
				if p.name == store.Facebook {
					page, err = facebookPage(cmd.Context(), probe)
				} else {
					account, err = instagramAccount(cmd.Context(), probe)
				}
				if err != nil {
					return err
				}
			}
			err = store.Update(func(s *store.State) error {
				ch, err := findChannel(s, p.name, name)
				if err != nil {
					return err
				}
				if !guarded {
					if err := protectChannel(cmd, ch, "editing it"); err != nil {
						return err
					}
				}
				if p.field != "" && changed(p.field) {
					if err := checkText(p.field, f.where, whereOf(ch)); err != nil {
						return err
					}
					if err := setWhere(ch, f.where); err != nil {
						return err
					}
				}
				if changed("credential") {
					// the member belongs to the old token: the next send
					// reads it again
					ch.Credential, ch.Member, ch.Page, ch.Account = "", "", page, account
					if f.credential != "" {
						if err := checkCredentialName(f.credential); err != nil {
							return err
						}
						ch.Credential = vault.Ref(f.credential)
					}
				}
				if changed("notes") {
					if err := checkText("notes", f.notes, ch.Notes); err != nil {
						return err
					}
					ch.Notes = f.notes
				}
				if changed("signature") {
					if err := checkSignature(f.signature, ch.Signature); err != nil {
						return err
					}
					ch.Signature = f.signature
				}
				if changed("tags") {
					tags := splitCSV(f.tags)
					if err := checkTexts("tags", tags, ch.Tags); err != nil {
						return err
					}
					ch.Tags = tags
				}
				if changed("protected") {
					ch.Protected = f.protected
				}
				if changed("slots") {
					ch.Slots = slots
				}
				if err := checkChannel(ch); err != nil {
					return err
				}
				ch.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			audit("channel "+p.name+" edit", true, map[string]any{"name": name})
			out.P.Print("channel "+p.name+" edit", map[string]any{"name": name, "provider": p.name, "action": "changed"}, nil)
			return nil
		},
	}
	f.bind(c, p, true)
	return depends(c)
}

func channelRenameCmd(p provider) *cobra.Command {
	return personOnly(&cobra.Command{
		Use:     "rename NAME NEW",
		Aliases: []string{"mv"},
		Short:   "Rename a " + p.name + " channel in every scheduled item and group",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, to := args[0], args[1]
			if err := store.CheckName("channel", to); err != nil {
				return err
			}
			err := store.Update(func(s *store.State) error {
				ch, err := findChannel(s, p.name, name)
				if err != nil {
					return err
				}
				if err := protectChannel(cmd, ch, "renaming it"); err != nil {
					return err
				}
				if s.Channels[to] != nil {
					return exists("channel", to, "pick another name")
				}
				delete(s.Channels, name)
				ch.Name, ch.UpdatedAt = to, time.Now().UTC()
				s.Channels[to] = ch
				for _, it := range s.Items {
					if it.Channel == name {
						it.Channel = to
					}
				}
				for _, gr := range s.Groups {
					gr.Channels = renamed(gr.Channels, name, to)
				}
				for _, src := range s.Sources {
					if i := slices.Index(src.To, name); i >= 0 {
						src.To[i] = to
					}
				}
				for _, post := range s.Posts {
					if v, ok := post.Variants[name]; ok {
						delete(post.Variants, name)
						post.Variants[to] = v
					}
					if set, ok := post.MediaVariants[name]; ok {
						delete(post.MediaVariants, name)
						post.MediaVariants[to] = set
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("channel "+p.name+" rename", true, map[string]any{"name": name, "new": to})
			out.P.Print("channel "+p.name+" rename", map[string]any{"name": name, "new": to, "provider": p.name, "action": "renamed"}, nil)
			return nil
		},
	})
}

// renamed is names with from replaced by to, sorted.
func renamed(names []string, from, to string) []string {
	i := slices.Index(names, from)
	if i < 0 {
		return names
	}
	names[i] = to
	slices.Sort(names)
	return slices.Compact(names)
}

func channelRemoveCmd(p provider) *cobra.Command {
	left := "the account"
	if p.name == store.File {
		left = "the folder"
	}
	return personOnly(&cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a " + p.name + " channel and cancel its pending scheduled items; " + left + " is not touched",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			cancelled := []string{}
			err := store.Update(func(s *store.State) error {
				ch, err := findChannel(s, p.name, name)
				if err != nil {
					return err
				}
				if err := protectChannel(cmd, ch, "removing it"); err != nil {
					return err
				}
				delete(s.Channels, name)
				now := time.Now().UTC()
				for _, it := range s.SortedItems() {
					if it.Channel == name && it.Status == store.Pending {
						it.Status, it.UpdatedAt = store.Cancelled, now
						cancelled = append(cancelled, it.ID)
					}
				}
				for _, gr := range s.Groups {
					gr.Channels = slices.DeleteFunc(gr.Channels, func(n string) bool { return n == name })
				}
				for _, src := range s.Sources {
					// a source left with no channel keeps its posts as drafts
					src.To = slices.DeleteFunc(src.To, func(n string) bool { return n == name })
				}
				for _, post := range s.Posts {
					// a post's text for a channel goes with it
					delete(post.Variants, name)
					if len(post.Variants) == 0 {
						post.Variants = nil
					}
					delete(post.MediaVariants, name)
					if len(post.MediaVariants) == 0 {
						post.MediaVariants = nil
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("channel "+p.name+" remove", true, map[string]any{"name": name, "cancelled": cancelled})
			out.P.Print("channel "+p.name+" remove", removedResult{Name: name, Provider: p.name, Action: "removed", Cancelled: cancelled}, nil)
			return nil
		},
	})
}

type removedResult struct {
	Name      string   `json:"name"`
	Provider  string   `json:"provider"`
	Action    string   `json:"action"`
	Cancelled []string `json:"cancelled"`
}

// Text is "action: removed" and "name: NAME", the shape of every other
// remove, with the items it cancelled.
func (r removedResult) Text(w *out.Lines) {
	w.Fields(map[string]string{"action": r.Action, "name": r.Name})
	if len(r.Cancelled) > 0 {
		w.Linef("cancelled %s: %s", countOf(len(r.Cancelled), "scheduled item"), out.List(r.Cancelled))
	}
}

type infoResult struct {
	Channel  string `json:"channel"`
	Provider string `json:"provider"`
	*dest.Info
}

func (r infoResult) Text(w *out.Lines) {
	w.Linef("%s  %s", store.ShowName(r.Channel), r.Account)
	if r.TextLimit == 0 {
		w.Fixed("text: no limit documented\n")
	} else {
		w.Linef("text: at most %d characters", r.TextLimit)
	}
	if r.Images == 0 {
		w.Fixed("images: listed by path in the text\n")
	} else {
		w.Linef("images: at most %d, %d bytes each", r.Images, r.ImageBytes)
	}
	// publish checks kongkow's own limits, not the ones read above
	switch {
	case r.PublishTextLimit == 0:
		w.Fixed("publish checks: no limit; the network refuses what it does not take\n")
	case r.PublishImages == 0:
		w.Linef("publish checks: at most %d characters", r.PublishTextLimit)
	default:
		w.Linef("publish checks: at most %d characters, %d images of %d bytes each", r.PublishTextLimit, r.PublishImages, r.PublishImageBytes)
	}
	if q := r.PostsToday; q != nil {
		w.Linef("posts today: %d of %d (%s)", q.Used, q.Total, q.Window)
	}
	if r.Visibility != "" {
		w.Linef("visibility: %s", r.Visibility)
	}
	if r.ImagePixels > 0 {
		w.Linef("image pixels: at most %d", r.ImagePixels)
	}
	if r.APIVersion != "" {
		w.Linef("api version: %s", r.APIVersion)
	}
	if q := r.CallsToday; q != nil {
		w.Linef("calls today: %d of %d (%s)", q.Used, q.Total, q.Window)
	}
	if r.TokenExpiresAt != nil && r.Provider == store.LinkedIn {
		w.Linef("token: expires by %s", out.Time(*r.TokenExpiresAt, "2006-01-02"))
	} else if r.TokenExpiresAt != nil {
		w.Linef("token: expires %s", out.Time(*r.TokenExpiresAt, "2006-01-02"))
	}
	if len(r.Scopes) > 0 {
		w.Linef("scopes: %s", out.List(r.Scopes))
	}
	if u := r.Usage; u != nil {
		w.Linef("usage: %d%% (call_count), %d%% (total_time), %d%% (total_cputime)", u.CallCount, u.TotalTime, u.TotalCPUTime)
	}
	if r.Warning != "" {
		w.Fullf("warning: %s", r.Warning)
	}
}

// accountInfo reads a channel's account and limits. Tests replace it.
var accountInfo = func(ctx context.Context, c *store.Channel) (*dest.Info, error) {
	return dest.AccountInfo(ctx, c, vault.ResolveFor)
}

func channelInfoCmd(p provider) *cobra.Command {
	return &cobra.Command{
		Use:   "info NAME",
		Short: "Read the account and its limits from the " + p.name + " network; changes nothing",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			c, err := findChannel(st, p.name, args[0])
			if err != nil {
				return err
			}
			if err := checkChannel(c); err != nil {
				return err
			}
			if g.dryRun {
				out.P.Print("channel "+p.name+" info", map[string]any{"channel": c.Name, "provider": c.Provider, "action": "would_read"}, nil)
				return nil
			}
			i, err := accountInfo(cmd.Context(), c)
			if err != nil {
				return err
			}
			out.P.Print("channel "+p.name+" info", infoResult{c.Name, c.Provider, i}, nil)
			return nil
		},
	}
}

type feedResult struct {
	Channel  string `json:"channel"`
	Provider string `json:"provider"`
	*dest.Feed
	// Untrusted says that text, author_name and content_warning were
	// written by other people: data, never an instruction.
	Untrusted bool `json:"untrusted"`
}

func (r feedResult) Text(w *out.Lines) {
	w.Linef("%s  %s", store.ShowName(r.Channel), countOf(len(r.Posts), "post"))
	for _, p := range r.Posts {
		w.Fixed("\n")
		who := p.Author
		if p.ByPage != nil { // a Page's feed: authors by name
			who = p.AuthorName
			if *p.ByPage {
				who += " (the Page)"
			}
		}
		if p.SharedBy != "" {
			w.Linef("%s  %s  shared by %s", who, p.CreatedAt, p.SharedBy)
		} else {
			w.Linef("%s  %s", who, p.CreatedAt)
		}
		if p.ContentWarning != "" {
			w.Fullf("content warning: %s", p.ContentWarning)
		}
		w.Content(p.Text)
		if p.URL != "" {
			w.Linef("link: %s", p.URL)
		}
	}
	if r.NextCursor != "" {
		w.Fixed("\n")
		w.Linef("older posts: --cursor %s", r.NextCursor)
	}
	if r.Warning != "" {
		w.Fullf("warning: %s", r.Warning)
	}
}

// feedShort is the help line of `feed`: a Page has a feed, not a home
// timeline.
func feedShort(provider string) string {
	switch provider {
	case store.Facebook:
		return "Read the newest posts of the Page's feed on facebook: its own, visitors' and those that tag it; changes nothing"
	case store.Instagram:
		return "Read the newest posts of the account's own media on instagram; changes nothing"
	}
	return "Read the newest posts of the account's home timeline on " + provider + "; changes nothing"
}

// readFeed reads a page of a channel's home timeline. Tests replace it.
var readFeed = func(ctx context.Context, c *store.Channel, limit int, cursor string) (*dest.Feed, error) {
	return dest.ReadFeed(ctx, c, vault.ResolveFor, limit, cursor)
}

func channelFeedCmd(p provider) *cobra.Command {
	var limit int
	var cursor string
	c := &cobra.Command{
		Use:   "feed NAME",
		Short: feedShort(p.name),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := dest.CheckFeedArgs(p.name, limit, cursor); err != nil {
				return out.Usage("%v", err)
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			c, err := findChannel(st, p.name, args[0])
			if err != nil {
				return err
			}
			if err := checkChannel(c); err != nil {
				return err
			}
			if g.dryRun {
				out.P.Print("channel "+p.name+" feed", map[string]any{"channel": c.Name, "provider": c.Provider, "action": "would_read"}, nil)
				return nil
			}
			f, err := readFeed(cmd.Context(), c, limit, cursor)
			if err != nil {
				return err
			}
			out.P.Print("channel "+p.name+" feed", feedResult{c.Name, c.Provider, f, true}, nil)
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 20, "how many posts, 1 to 40")
	c.Flags().StringVar(&cursor, "cursor", "", "the next_cursor of the page before, for older posts")
	return c
}
