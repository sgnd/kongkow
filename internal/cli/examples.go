package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// startBlock is what the root help shows a newcomer first: the README's
// first commands, which need no account.
const startBlock = `Start here (the channel is a folder, so you need no account):
  kongkow channel file add local --dir ~/kongkow-out
  kongkow post create hello --title Hi --body 'Hello from kongkow'
  kongkow post publish hello --to local --dry-run   # checks the channel, sends nothing
  kongkow post publish hello --to local

Then connect a network: kongkow channel telegram add --help
For your AI agent: kongkow agent skill install`

// examples are the examples in the help of the commands, by path. A
// test reads each line with the command it is for.
var examples = map[string]string{
	"post create": `  kongkow post create launch --title Launch --body 'We are live'
  kongkow post create photo --body-file text.md --media a.jpg,b.jpg --alt 'The team' --alt 'The office'`,
	"post edit": `  kongkow post edit launch --body 'We are live today'
  kongkow post edit launch --for news --body 'A longer text for one channel'`,
	"post publish": `  kongkow post publish launch --to news --dry-run              # check, send nothing
  kongkow post publish launch --to news,blog                   # send now
  kongkow post publish launch --to @team --at '2027-01-15 09:00'
  kongkow post publish launch --to news --next-slot
  kongkow post publish launch --to official --yes              # a person's yes for a protected channel`,
	"schedule list": `  kongkow schedule list --status pending
  kongkow schedule list --channel news -o json`,
	"schedule edit": `  kongkow schedule edit ID --at '2027-01-15 09:00'
  kongkow schedule edit ID --next-slot`,
	"schedule start": `  kongkow schedule start              # until Ctrl-C or kongkow schedule stop
  kongkow schedule start --every 30s
  kongkow schedule start --once       # one round, for cron`,
	"channel telegram add": `  kongkow credential token add bot --provider telegram
  kongkow channel telegram add news --chat CHAT_ID --credential bot`,
	"channel mastodon add": `  kongkow credential token add masto --provider mastodon --server https://mastodon.social
  kongkow channel mastodon add news --server https://mastodon.social --credential masto`,
	"channel bluesky add": `  kongkow credential password add bsky --user me.bsky.social
  kongkow channel bluesky add news --credential bsky`,
	"channel threads add":   `  kongkow channel threads add news --credential threads --media-base https://media.example.com/k/`,
	"channel linkedin add":  `  kongkow channel linkedin add me --credential linkedin --visibility connections`,
	"channel facebook add":  `  kongkow channel facebook add page --credential page`,
	"channel instagram add": `  kongkow channel instagram add photos --credential insta --media-base https://media.example.com/k/`,
	"channel file add": `  kongkow channel file add local --dir ~/kongkow-out
  kongkow channel file add blog --dir ~/blog/posts --slots 09:00,17:00`,
	"credential token add": `  kongkow credential token add bot --provider telegram    # asks for the token, hidden
  kongkow credential token add masto --provider mastodon --server https://mastodon.social
  kongkow credential token add threads --provider threads --exchange`,
	"credential password add": `  kongkow credential password add bsky --user me.bsky.social    # asks for the app password, hidden`,
	"group create":            `  kongkow group create team --title Team`,
	"group edit": `  kongkow group edit team --add news,blog,launch
  kongkow group edit team --remove blog`,
	"bookmark add": `  kongkow bookmark add docs --url https://example.com/docs --tags read`,
	"source add": `  kongkow source add blog --url https://example.com/feed.xml --to news
  kongkow source add ideas --url https://example.com/feed.xml --to news --no-publish    # keep the posts, send nothing`,
	"comments": `  kongkow comments --since 2d
  kongkow comments --from news,blog --limit 50`,
	"config set": `  kongkow config set output json
  kongkow config set audit false --yes    # a safety setting needs a person's yes`,
	"test": `  kongkow test              # every channel
  kongkow test news @team`,
	"doctor": `  kongkow doctor
  kongkow doctor --offline    # no network`,
	"audit list": `  kongkow audit list --limit 50
  kongkow audit list --since 2027-01-15 -o json    # every value whole`,
	"audit export": `  kongkow audit export --file audit.jsonl`,
}

// needsYes says whether the command at path can stop for want of a person's
// --yes: a protected channel, a change of where a channel sends, a safety
// setting, or a send whose answer was lost.
func needsYes(path string) bool {
	switch path {
	case "post publish", "schedule edit", "schedule remove", "schedule retry", "source add", "config set":
		return true
	}
	w := strings.Fields(path)
	if len(w) != 3 || w[0] != "channel" {
		return false
	}
	switch w[2] {
	case "edit", "rename", "remove", "reply":
		return true
	}
	return false
}

// helpTexts puts the examples and the --yes flag in the help of the commands
// they belong to. Every command takes --yes, as the root's flag; that one is
// hidden, and a command that can need it gets a flag of its own for the same
// value, which its help and `kongkow schema` list.
func helpTexts(root *cobra.Command) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			path := strings.Join(strings.Fields(sub.CommandPath())[1:], " ")
			if e := examples[path]; e != "" {
				sub.Example = e
			}
			if needsYes(path) {
				bindYes(sub.Flags())
			}
			walk(sub)
		}
	}
	walk(root)
}

func bindYes(fs *pflag.FlagSet) {
	fs.BoolVar(&g.yes, "yes", false, "a person confirmed an action that needs one")
}
