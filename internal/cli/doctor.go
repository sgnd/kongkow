package cli

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

type doctorCheck struct {
	Name   out.Said `json:"name"`
	OK     bool     `json:"ok"`
	Detail out.Said `json:"detail"`
	warn   bool     // not OK, but a warning: doctor still exits 0
}

type doctorReport struct {
	Checks   []doctorCheck `json:"checks"`
	optional map[string]bool
}

func (r doctorReport) Text(w *out.Lines) {
	fails, warns := 0, 0
	for _, c := range r.Checks {
		var mark out.Said = "✓"
		switch {
		case c.OK:
		case r.optional[string(c.Name)]:
			warns++
			mark = "!"
		default:
			fails++
			mark = "✗"
		}
		if c.Detail == "" {
			w.Linef("%s %s", out.Mark(mark), c.Name)
			continue
		}
		w.Linef("%s %s: %s", out.Mark(mark), c.Name, c.Detail)
	}
	switch {
	case fails == 0 && warns == 0:
		w.Fixed("\nAll good: Kongkow is ready.\n")
	default:
		w.Linef("\n%s to fix, %s.", countOf(fails, "problem"), countOf(warns, "warning"))
	}
}

const (
	tokenTestTimeout = 15 * time.Second
	failedJobsWindow = 7 * 24 * time.Hour
)

// credentialChecks tests the credential of every channel that has a
// pending item, once each, so a dead credential shows up before the item
// is due and not as a silent failure at the hour of the post.
func credentialChecks(ctx context.Context, st *store.State) []doctorCheck {
	seen := map[string]bool{}
	var names []string
	for _, it := range st.Items {
		if it.Status == store.Pending && !seen[it.Channel] {
			seen[it.Channel] = true
			names = append(names, it.Channel)
		}
	}
	if len(names) == 0 {
		return []doctorCheck{{Name: "credentials of scheduled channels", OK: true, Detail: "no scheduled items to check"}}
	}
	sort.Strings(names)
	var checks []doctorCheck
	for _, n := range names {
		c := st.Channels[n]
		name := "channel " + store.ShowName(n)
		if c == nil {
			checks = append(checks, doctorCheck{Name: name, OK: false, Detail: out.Sayf("a scheduled item names the channel %s, which no longer exists; cancel the item with `kongkow schedule remove ID`", store.ShowName(n))})
			continue
		}
		err := checkChannel(c)
		var res *dest.Result
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, tokenTestTimeout)
			res, err = testChannel(cctx, c)
			cancel()
		}
		if err != nil {
			var hint out.Said = "a person fixes the credential with `kongkow credential KIND edit NAME`, then runs doctor again"
			switch {
			case toErr(err).Code == "FOLDER_UNUSABLE": // a file channel has no credential
				hint = "make that a folder Kongkow can write to, or a person gives the channel another with `kongkow channel file edit NAME --dir DIR --yes`, then runs doctor again"
			case errors.Is(err, dest.ErrUnreachable):
				hint = "the service gave no answer, so the credential was not tested; check the network and run doctor again, or skip the test with `kongkow doctor --offline`"
			}
			checks = append(checks, doctorCheck{Name: name, OK: false, Detail: out.Sayf("%s: %s", dest.Redact(out.Plain(err)), hint)})
			continue
		}
		if res.Missing {
			checks = append(checks, doctorCheck{Name: name, OK: false, Detail: out.Sayf("%s", res.Detail), warn: true})
			continue
		}
		why := threadsExpiry(res.TokenExpiresAt, res.DataAccessExpiresAt, time.Now())
		switch c.Provider {
		case store.LinkedIn:
			why = linkedinExpiry(res.TokenExpiresAt, time.Now())
		case store.Facebook:
			why = facebookExpiry(res.DataAccessExpiresAt, time.Now())
		case store.Instagram:
			why = instagramExpiry(res.TokenExpiresAt, time.Now())
		}
		if why != "" {
			checks = append(checks, doctorCheck{Name: name, OK: false, Detail: why, warn: true})
			continue
		}
		checks = append(checks, doctorCheck{Name: name, OK: true, Detail: out.Sayf("%s", res.Detail)})
	}
	return checks
}

// threadsWarnBefore is how long before a Threads token or its grant runs
// out doctor warns.
const threadsWarnBefore = 7 * 24 * time.Hour

// threadsExpiry says why a Threads token needs a person soon: the token
// or the 90-day permission grant of a private profile ends within 7 days.
// Kongkow cannot fix either; "" when neither.
func threadsExpiry(token, grant, now time.Time) out.Said {
	const fix = "a person grants the app again in Meta and runs `kongkow credential token edit NAME --exchange`"
	switch {
	case !token.IsZero() && token.Sub(now) < threadsWarnBefore:
		return out.Sayf("the Threads token expires %s; %s", out.Time(token, "2006-01-02"), fix)
	case !grant.IsZero() && grant.Sub(now) < threadsWarnBefore:
		return out.Sayf("Meta's permission grant for the Threads token ends %s; %s", out.Time(grant, "2006-01-02"), fix)
	}
	return ""
}

// facebookExpiry says why a Facebook Page token needs a person soon:
// Meta's data access for it ends within 7 days; "" when not.
func facebookExpiry(grant, now time.Time) out.Said {
	if !grant.IsZero() && grant.Sub(now) < threadsWarnBefore {
		return out.Sayf("Meta's data access for the Facebook token ends %s; a person makes a new user token in the Graph API Explorer and runs `kongkow credential token edit NAME --exchange --page PAGE_ID`",
			out.Time(grant, "2006-01-02"))
	}
	return ""
}

// instagramFix is what a person does about an Instagram token that ends:
// past its expiry Kongkow cannot refresh it.
const instagramFix out.Said = "a person generates a new token in Meta's App Dashboard and runs `kongkow credential token edit NAME`"

// instagramExpiry says why an Instagram token needs a person soon: it
// ends within 7 days; "" when not.
func instagramExpiry(token, now time.Time) out.Said {
	if !token.IsZero() && token.Sub(now) < threadsWarnBefore {
		return out.Sayf("the Instagram token expires %s; %s", out.Time(token, "2006-01-02"), instagramFix)
	}
	return ""
}

// instagramTokensCheck warns about Instagram tokens in the vault that
// expire within 7 days, without the network.
func instagramTokensCheck(list []vault.Info, now time.Time) (doctorCheck, bool) {
	var soon []string
	for _, i := range list {
		if i.Provider == store.Instagram && instagramExpiry(i.ExpiresAt, now) != "" {
			soon = append(soon, i.Name)
		}
	}
	if len(soon) == 0 {
		return doctorCheck{}, false
	}
	return doctorCheck{Name: "instagram tokens", OK: false, warn: true,
		Detail: out.Sayf("%s expire within 7 days (%s); %s", countOf(len(soon), "token"), out.List(soon), instagramFix)}, true
}

// linkedinFix is what a person does about a LinkedIn token that ends.
const linkedinFix = "a person makes a new token in LinkedIn's Token Generator and runs `kongkow credential token edit NAME`"

// linkedinExpiry says why a LinkedIn token needs a person soon: it ends
// within 7 days by the bound Kongkow keeps; "" when not.
func linkedinExpiry(token, now time.Time) out.Said {
	if !token.IsZero() && token.Sub(now) < threadsWarnBefore {
		return out.Sayf("the LinkedIn token expires by %s; %s", out.Time(token, "2006-01-02"), linkedinFix)
	}
	return ""
}

// linkedinTokensCheck warns about LinkedIn tokens in the vault that expire
// within 7 days, without the network.
func linkedinTokensCheck(list []vault.Info, now time.Time) (doctorCheck, bool) {
	var soon []string
	for _, i := range list {
		if i.Provider == store.LinkedIn && linkedinExpiry(i.ExpiresAt, now) != "" {
			soon = append(soon, i.Name)
		}
	}
	if len(soon) == 0 {
		return doctorCheck{}, false
	}
	return doctorCheck{Name: "linkedin tokens", OK: false, warn: true,
		Detail: out.Sayf("%s expire within 7 days (%s); %s", countOf(len(soon), "token"), out.List(soon), linkedinFix)}, true
}

// threadsTokensCheck warns about Threads tokens in the vault that expire
// within 7 days, without the network.
func threadsTokensCheck(list []vault.Info, now time.Time) (doctorCheck, bool) {
	var soon []string
	for _, i := range list {
		if i.Provider == store.Threads && !i.ExpiresAt.IsZero() && i.ExpiresAt.Sub(now) < threadsWarnBefore {
			soon = append(soon, i.Name)
		}
	}
	if len(soon) == 0 {
		return doctorCheck{}, false
	}
	return doctorCheck{Name: "threads tokens", OK: false, warn: true,
		Detail: out.Sayf("%s expire within 7 days (%s); a person grants the app again in Meta and runs `kongkow credential token edit NAME --exchange`",
			countOf(len(soon), "token"), out.List(soon))}, true
}

// credentialsCheck lists the credentials tied to no host (stored by kongkow
// v0.2.0 and not tied by the upgrade) and the passwords without a user:
// kongkow sends them nowhere until a person adds them again.
func credentialsCheck() doctorCheck {
	list, err := vault.List()
	if err != nil {
		return doctorCheck{Name: "credentials", OK: false, Detail: out.Sayf("%s", err)}
	}
	return looseCredentialsCheck(list)
}

// looseCredentialsCheck is the credentials check of list.
func looseCredentialsCheck(list []vault.Info) doctorCheck {
	var loose, noUser []out.Said
	for _, c := range list {
		switch {
		case c.Provider == "":
			loose = append(loose, store.ShowName(c.Name))
		case c.Kind == vault.Password && c.User == "":
			noUser = append(noUser, store.ShowName(c.Name))
		}
	}
	switch {
	case len(loose) > 0:
		return doctorCheck{Name: "credentials", OK: false, Detail: out.Sayf("%s tied to no host, so Kongkow sends %s nowhere: %s; a person who knows each value adds it again with `kongkow credential token edit NAME --provider telegram`, `--provider mastodon --server https://INSTANCE`, or `kongkow credential password edit NAME --user HANDLE`",
			countOf(len(loose), "credential"), map[bool]string{true: "it", false: "them"}[len(loose) == 1], out.Join(loose, ", "))}
	case len(noUser) > 0:
		return doctorCheck{Name: "credentials", OK: false, Detail: out.Sayf("%s without a user name: %s; a person sets it with `kongkow credential password edit NAME --user HANDLE`",
			countOf(len(noUser), "password"), out.Join(noUser, ", "))}
	}
	return doctorCheck{Name: "credentials", OK: true, Detail: out.Sayf("%s, each tied to its host", emptyOrCount(len(list), "credential"))}
}

// failedItemsCheck lists the items that failed in the last week, so a
// failure seen only in a scheduler's log is still there when the person
// looks.
func failedItemsCheck(st *store.State, now time.Time) doctorCheck {
	var failed []out.Said
	for _, it := range st.SortedItems() {
		if it.Status == store.Failed && now.Sub(it.UpdatedAt) < failedJobsWindow {
			failed = append(failed, out.Sayf("%s (%s)", it.ID, dest.Redact(it.Result)))
		}
	}
	if len(failed) == 0 {
		return doctorCheck{Name: "failed items", OK: true, Detail: "none in the last 7 days"}
	}
	return doctorCheck{Name: "failed items", OK: false, Detail: out.Sayf("%s failed in the last 7 days: %s; see `kongkow schedule list --status failed`", countOf(len(failed), "item"), out.Join(failed, ", "))}
}

// printNotices writes one line to stderr for every item that failed in a run.
func printNotices(ran []*store.Item) {
	for _, it := range ran {
		if it.Status == store.Waiting {
			out.Notef(os.Stderr, "NOTICE: scheduled item %s (%s to %s) waits: %s. The scheduler sends it after the wait; `kongkow schedule remove ID` gives up.",
				it.ID, store.ShowName(it.Post), store.ShowName(it.Channel), dest.Redact(it.Result))
		}
		if it.Status == store.Failed {
			out.Notef(os.Stderr, "NOTICE: scheduled item %s (%s to %s) failed: %s. See `kongkow schedule show ID`, fix it, and publish the post again.",
				it.ID, store.ShowName(it.Post), store.ShowName(it.Channel), dest.Redact(it.Result))
		}
	}
}

func doctorCmd() *cobra.Command {
	var offline bool
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Check the setup, the store, the vault, and the credential of every channel with a pending item",
		Long:  `Checks Kongkow's setup and store, names each credential that is tied to no host (Kongkow sends it nowhere until a person adds it again), and tests the credential of every channel that has a pending scheduled item, so a dead one shows up before the post is due. That test asks each channel's network, so it needs the network; --offline skips it. An item that failed in the last 7 days is listed too.`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := doctorReport{optional: map[string]bool{
				"credentials": true, "posts": true, "channels": true, "groups": true, "bookmarks": true, "scheduled items": true, "failed items": true,
			}}
			add := func(name out.Said, ok bool, detail out.Said) {
				r.Checks = append(r.Checks, doctorCheck{Name: name, OK: ok, Detail: detail})
			}
			scrubSavedResults()
			st, err := store.Load()
			add("state", err == nil, out.Sayf("%s", store.Home()))
			if err != nil {
				out.P.Print("doctor", r, toErr(err))
				return exitCode(1)
			}
			if _, err := store.DB(true); err != nil {
				add("store", false, out.Sayf("%s", err))
				out.P.Print("doctor", r, nil)
				return exitCode(1)
			}
			add("store", true, out.Sayf("%s", store.Path(store.StoreFile)))
			str, err := vault.Check()
			switch {
			case err != nil:
				add("vault", false, out.Sayf("%s", err))
			case str.NoVaultYet:
				add("vault", true, "no credentials yet")
			default:
				detail := out.Sayf("mode %s", str.Mode)
				ok := true
				if str.ShortPass && str.Mode == "passphrase" {
					detail += " (passphrase shorter than 15 characters)"
					ok = false
					r.optional["vault"] = true
				}
				add("vault", ok, detail)
			}
			cc := credentialsCheck()
			add(cc.Name, cc.OK, cc.Detail)
			if list, err := vault.List(); err == nil {
				for _, check := range []func([]vault.Info, time.Time) (doctorCheck, bool){threadsTokensCheck, linkedinTokensCheck, instagramTokensCheck} {
					if tc, ok := check(list, time.Now()); ok {
						r.optional[string(tc.Name)] = true
						add(tc.Name, tc.OK, tc.Detail)
					}
				}
			}
			add("posts", true, emptyOrCount(len(st.Posts), "post"))
			add("channels", true, emptyOrCount(len(st.Channels), "channel"))
			add("groups", true, emptyOrCount(len(st.Groups), "group"))
			add("bookmarks", true, emptyOrCount(len(st.Bookmarks), "bookmark"))
			if stale := staleItems(st); len(stale) > 0 {
				add("scheduled items", false, out.Sayf("%s stuck running (%s): a run stopped mid-publish; "+
					"check the channel, then `kongkow schedule remove ID` and publish again if it was not sent",
					countOf(len(stale), "item"), out.List(stale)))
			} else {
				add("scheduled items", true, "none stuck")
			}
			add("platform", true, out.Sayf("%s/%s", runtime.GOOS, runtime.GOARCH))
			fc := failedItemsCheck(st, time.Now())
			add(fc.Name, fc.OK, fc.Detail)
			if offline {
				add("credentials of scheduled channels", true, "not tested (--offline)")
			} else {
				for _, tc := range credentialChecks(cmd.Context(), st) {
					if tc.warn {
						r.optional[string(tc.Name)] = true
					}
					add(tc.Name, tc.OK, tc.Detail)
				}
			}
			fails := 0
			for _, c := range r.Checks {
				if !c.OK && !r.optional[string(c.Name)] {
					fails++
				}
			}
			out.P.Print("doctor", r, nil)
			if fails > 0 {
				return exitCode(1)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&offline, "offline", false, "do not test credentials (no network)")
	return c
}

func emptyOrCount(n int, singular string) out.Said {
	if n == 0 {
		return "none yet"
	}
	return countOf(n, singular)
}
