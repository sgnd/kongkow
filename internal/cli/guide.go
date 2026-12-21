package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
)

const guideText = `kongkow: draft, schedule and publish your social media posts, locally

kongkow keeps content and destination credentials on this computer
(~/.kongkow by default). It is not a thin client of efolusi.com.
Server and DevOps work belongs in komando, not here.

Start
  kongkow list                 posts, destinations, collections, bookmarks
  kongkow doctor               check the store and vault
  kongkow guide                this playbook
  kongkow guide install        teach Claude Code, Codex, Cursor and Gemini CLI to use kongkow

Posts
  kongkow post draft NAME --title T --body '...' [--media a,b [--alt TEXT]...] [--collection C]
  kongkow post compose NAME    same as draft
  kongkow post list | show NAME | edit NAME | rm NAME
  kongkow post publish NAME --to DEST[,DEST...]   all are checked before any is sent
  kongkow post schedule NAME --to DEST[,DEST...] --at '2006-01-02 15:04'
  kongkow post queue NAME --to DEST[,DEST...]   at the next free slot of each destination
  kongkow post cancel JOB
  kongkow post status [--run]  list jobs; --run publishes due ones
  kongkow post status --run --every 1m   keep running as a scheduler (docs/self-host.md)

Collections and bookmarks
  kongkow collection add NAME [--title T]
  kongkow collection list | show NAME | rm NAME
  kongkow bookmark add NAME --url URL [--title T]
  kongkow bookmark list | show NAME | rm NAME

Destinations
  kongkow dest add NAME --kind file --target DIR
  kongkow dest add NAME --kind telegram --target CHAT_ID --secret-ref secret:TOKEN
  kongkow dest add NAME --kind mastodon --target https://INSTANCE --secret-ref secret:TOKEN
  kongkow dest add NAME --kind bluesky --target HANDLE --secret-ref secret:APP_PASSWORD
  Text limits: Mastodon 500, Bluesky 300 characters; checked before sending.
  Images (--media): up to 4 JPEG, PNG, GIF or WebP files are uploaded to
  Mastodon and Bluesky (Bluesky: 1 MB each); other destinations list the paths.
  --alt describes each image for screen readers, once per image, in order.
  kongkow dest list | show NAME | edit NAME | rm NAME | test NAME
  kongkow dest edit NAME --slots 09:00,13:00,18:00   daily times for post queue
  Never put bot tokens on the command line: store them with secret set first.
  A --protected destination needs --yes to edit, remove or publish.

Secrets
  kongkow secret set NAME --kind telegram|bluesky
  kongkow secret set NAME --kind mastodon --target https://INSTANCE
  A secret goes only to the host it was set for; to use it with another
  host, a person sets it again. SECRET_NOT_FOR_HOST (exit 6) means stop.
  kongkow secret list          names and the host each is for
  kongkow secret show NAME   whether it is there and when it was set; no command prints a value
  kongkow secret rm NAME

Audit
  kongkow audit [--limit N]    local sealed audit log of mutations

Agents
  Prefer -o json when branching on errors; -o text to read prose.
  Never add --yes on your own. Exit 6 means stop and ask.
  Do not read ~/.kongkow, store.key or .env, and do not change KONGKOW_HOME.
  Dry-run publishes with: kongkow post publish NAME --to DEST --dry-run

Future (not in this open-source CLI)
  Paid sync and team features may appear later as optional extensions.
  This binary stays local-first; there is no efolusi.com API client here.

License
  AGPL-3.0; a commercial license is also available (COMMERCIAL_LICENSE.md).
`

type guideResult struct {
	TextBody string `json:"text"`
}

// Text writes the playbook; TextBody holds it for JSON.
func (g guideResult) Text(w *out.Lines) { w.Fixed(guideText) }

func guideCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "guide",
		Short: "Print the kongkow playbook for people and agents",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			body := guideText
			if len(args) == 1 {
				topic := strings.ToLower(args[0])
				if !strings.Contains(strings.ToLower(guideText), topic) {
					return out.Usage("unknown guide topic %s; try `kongkow guide`", out.Quote(args[0]))
				}
			}
			out.P.Print("guide", guideResult{TextBody: body}, nil)
			return nil
		},
	}
	c.AddCommand(guideInstallCmd())
	return c
}
