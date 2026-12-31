# Kongkow

[![CI](https://github.com/sgnd/kongkow/actions/workflows/ci.yml/badge.svg)](https://github.com/sgnd/kongkow/actions/workflows/ci.yml)
[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)

**One local command line to draft, schedule and publish your social media posts. For you and your AI agent.**

You may write a post in one app, schedule it in another and keep the
tokens for each network somewhere else again. Kongkow keeps all of it on
your own computer, behind one command that you and an AI agent (Claude
Code, Codex, Cursor, Gemini CLI, your own bot) can both use safely:

- **One place** for posts, channels, groups, bookmarks and the web feeds that become posts.
- **Write once, send to many.** Telegram, Mastodon, Bluesky, Threads,
  LinkedIn, a Facebook Page, Instagram and a file folder, with images on all
  but Telegram and the folder. Dry-run first, then publish.
- **Your own schedule.** Daily post times per channel, and a scheduler
  that runs on your machine.
- **Tokens stay in an encrypted vault** in `~/.kongkow`, sealed with a
  key on this computer. No Kongkow command prints a stored token.
  By default the vault key is a file beside the vault, so keep no real token in it on a computer where an AI agent runs as your user.
- **Readable text for you, JSON for an agent.**
- **A record of what was published or changed**, with the name each command ran under (`KONGKOW_ACTOR`, else the `USER` variable, else `unknown`). A person can turn it off with `config set audit false --yes`.
- **One file to install**, no account, no telemetry.

Not proven live yet, as of v1.2.0: the Threads, LinkedIn, Facebook Page and
Instagram channels have not yet posted to a real account. On Mastodon and
Bluesky, posting is proven, but `feed`, `messages`, `comments`, `reply`,
thread chains and the check after a lost send are tested only against fake
servers. So are waiting and `schedule retry` after a slow-down (on Telegram
too), the Bluesky link card and the web feeds of `source`.

*Kongkow* is Indonesian for a relaxed chat with friends.

## Install

On macOS or Linux, open a terminal and paste:

```bash
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/kongkow/main/install.sh | sh
```

With Homebrew, on macOS or Linux:

```bash
brew install sgnd/tap/kongkow
```

With Go: `go install github.com/sgnd/kongkow/cmd/kongkow@latest`.

On Windows, with [Scoop](https://scoop.sh):

```powershell
scoop bucket add sgnd https://github.com/sgnd/scoop-bucket
scoop install sgnd/kongkow
```

Or download `kongkow_windows_amd64.zip` (or `_arm64`) from
[Releases](https://github.com/sgnd/kongkow/releases) and put `kongkow.exe`
in a folder on your `PATH`.

Check that it works:

```bash
kongkow version
```

To build from a clone instead: `make build`, then `./bin/kongkow version`.

To check a download by hand before you run it, see
[SECURITY.md](SECURITY.md#check-a-download-by-hand).

## Uninstall

First take the agent skill out, as it lives outside Kongkow's folders:
`kongkow agent skill uninstall` (and `kongkow agent skill uninstall
--project` in each folder where you installed it with `--project`). It
also removes the `kongkow`, `skills` and agent folders above that file,
each only while it is empty (since v1.2.1). If you run the scheduler under launchd or systemd, stop and
remove that service ([docs/self-host.md](docs/self-host.md)). Then remove
the binary the way you installed it:

| Installed with | Remove with |
|---|---|
| `install.sh` | `rm "$(command -v kongkow)"`: the one file it wrote, in `/usr/local/bin`, `~/.local/bin` or your `KONGKOW_INSTALL_DIR` |
| The archive from Releases | Delete the `kongkow` (`kongkow.exe` on Windows) you put on your `PATH` |
| Homebrew | `brew uninstall kongkow`; `brew untap sgnd/tap` if you added the tap only for Kongkow |
| Scoop | `scoop uninstall kongkow`; `scoop bucket rm sgnd` if you added the bucket only for Kongkow |
| `go install` | `rm "$(go env GOPATH)/bin/kongkow"` (in `$(go env GOBIN)` when that is set) |

None of these touches your data. `~/.kongkow` (or your `KONGKOW_HOME`) stays,
so a new install finds everything again. It holds:

- `store.db`: your channels, posts, schedule, the encrypted vault with your
  credentials, and the audit log;
- `store.key`: the key of the store and the vault, unless
  `KONGKOW_VAULT_PASS` seals them;
- small lock and state files: `.store.lock`, `.scheduler.lock`,
  `.scheduler.live`, `.scheduler.last` and `.scheduler.stop`;
- the backup that an upgrade from an old version kept, if there was one.

A folder a file channel writes to (`--dir`) stays too.

To delete the data for good, stop the scheduler, save `kongkow audit export`
if you want the log, then remove the folder yourself: `rm -rf ~/.kongkow`.
That cannot be undone.

## First commands

Install Kongkow, add a channel, write a post, try a dry run, publish. The
channel here is a folder on your computer, so you need no account and no
token:

```bash
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/kongkow/main/install.sh | sh
kongkow version
kongkow doctor
kongkow channel file add local --dir ~/kongkow-out
kongkow post create hello --title Hi --body 'Hello from kongkow'
kongkow post publish hello --to local --dry-run   # checks the channel, sends nothing
kongkow post publish hello --to local
kongkow audit list --limit 10
```

The first line is for macOS and Linux. On Windows, or to install another
way, use a line from [Install](#install) and go on from `kongkow version`.

Text output writes `!`, `$` and a backtick inside a quoted value as `\x21`,
`\x24` and `\x60`: a title `Hello!` shows as `"Hello\x21"`. This way a line
you copy into a shell runs no command from the value and expands nothing
from the shell's history. The post is stored and sent as you wrote it, and
the data of `-o json` has it unescaped.

## Connect a network

By default the vault key is a file beside the vault, so keep no real token in it on a computer where an AI agent runs as your user.

[docs/credentials.md](docs/credentials.md) says step by step where the
Telegram bot token and chat ID, the Mastodon access token and the Bluesky
app password come from.

Telegram (the token in the vault, never on the command line):

```bash
kongkow credential token add tg_bot --provider telegram   # paste the bot token at the prompt
kongkow channel telegram add tg --chat CHAT_ID --credential tg_bot
kongkow channel telegram test tg
kongkow post publish hello --to tg
```

Mastodon (an access token with `profile` and `write:statuses`, and
`write:media` for images) and Bluesky (an app password):

```bash
kongkow credential token add masto --provider mastodon --server https://mastodon.social
kongkow channel mastodon add masto --server https://mastodon.social --credential masto
kongkow credential password add bsky --user you.bsky.social
kongkow channel bluesky add bsky --credential bsky
kongkow post publish hello --to masto,bsky --dry-run  # tests each channel (Bluesky logs in), sends nothing
```

Threads (since v1.2.0; through your own Meta app, with yourself as a Threads Tester;
`kongkow channel threads add --help` lists the steps in Meta):

```bash
kongkow credential token add th --provider threads --exchange   # the short-lived token, then the app secret
kongkow channel threads add th --credential th --media-base https://media.example.com/k/
kongkow channel threads test th
```

Kongkow exchanges the one-hour token for a long-lived one (60 days), stores
only that, and refreshes it before it runs out. Threads fetches images from
a public address, so name the folder your images are already in with
`--media-base`; before a post goes out, Kongkow fetches each image and
checks it is the same file. Threads posts are scheduled on this computer,
like the others. From 2027-03-22 Meta lets only public profiles of people
aged 18 and over use its API.

LinkedIn (since v1.2.0; your own profile, through your own LinkedIn app;
`kongkow channel linkedin add --help` lists the steps in LinkedIn):

```bash
kongkow credential token add li --provider linkedin   # the token from the Token Generator
kongkow channel linkedin add li --credential li       # --visibility connections for connections only
kongkow channel linkedin test li
```

LinkedIn tokens last 60 days and a self-serve app gets no refresh, so you
make a new token every 60 days and run `kongkow credential token edit li`;
`kongkow doctor` warns a week before. Kongkow never asks for the app's
client secret. LinkedIn takes 150 calls a day per member; Kongkow counts
its own calls per token and refuses a post that would pass the limit. A
post whose answer never came is not sent again: look at your profile first.

Facebook (since v1.2.0; a Page you manage, through your own Meta app;
`kongkow channel facebook add --help` lists the steps in Meta):

```bash
kongkow credential token add fb --provider facebook --exchange --page PAGE_ID   # the short-lived token, the app ID, then the app secret
kongkow channel facebook add fb --credential fb
kongkow channel facebook test fb
```

Kongkow swaps the short-lived user token for the Page's own token and
stores only that; the user tokens and the app secret are never stored.
A Page token has no expiry date. Without App Review your app reads and
answers Messenger only with people who hold a role on the app or the
Page; other people need Advanced Access, which you request in Meta's App
Dashboard. A reply goes out only within 24 hours of the person's last
message. A post whose answer never came is not sent again: read the
Page's feed first.

Instagram (since v1.2.0; a professional account, through your own Meta app;
`kongkow channel instagram add --help` lists the steps in Meta):

```bash
kongkow credential token add ig --provider instagram   # the token generated in the App Dashboard
kongkow channel instagram add ig --credential ig --media-base https://media.example.com/k/
kongkow channel instagram test ig
```

Every Instagram post needs at least one JPEG image, which Instagram
fetches from your `--media-base`; Kongkow checks first that the address
serves the same file. The token lasts 60 days and Kongkow refreshes it
when it is at least a day old. A reply goes out only within 24 hours of
the person's last message. A post whose answer never came is not sent
again: read the account's feed first.

A credential is added for one provider and its host: Telegram's, Bluesky's,
Threads', LinkedIn's, Facebook's and Instagram's own service, or your Mastodon instance (https only). Kongkow
sends it to that host and nowhere else. To use a value with another host,
add it again under a name of its own.

The grammar: `kongkow channel PROVIDER VERB NAME` for what you connect,
`kongkow NOUN VERB [NAME]` for Kongkow's own things, `kongkow VERB` for the
rest. `kongkow schema` lists every command with its flags and the fields of its
`data`, and every error code and exit code.
Coming from v0.3.0? The [CHANGELOG](CHANGELOG.md) has the table of old to
new commands.

## Commands

| Command | What it does |
|---|---|
| `channel telegram add / list / show / test / edit / rename / remove / info` | Telegram chats and channels, sent by a bot |
| `channel mastodon add / list / show / test / edit / rename / remove / info / feed / messages / reply` | Mastodon accounts (https only); `feed` reads the home timeline, `messages` and `reply` read and answer direct messages, and `reply --comment ID` answers a comment under an own post |
| `channel bluesky add / list / show / test / edit / rename / remove / info / feed / messages / reply` | Bluesky accounts on bsky.social; `feed`, `messages`, `reply` and `reply --comment` as for Mastodon |
| `channel threads add / list / show / test / edit / rename / remove / info` | Threads profiles through your own Meta app: text, links and up to 4 images fetched from `--media-base`; `info` shows the posts left in Meta's daily quota |
| `channel linkedin add / list / show / test / edit / rename / remove / info` | Your LinkedIn profile through your own LinkedIn app: text and up to 4 uploaded images, public or to connections only; `info` shows the calls left today |
| `channel facebook add / list / show / test / edit / rename / remove / info / feed / messages / reply` | A Facebook Page you manage, through your own Meta app: text, a link and up to 4 uploaded images; `feed` reads the Page's feed, `messages` and `reply` its Messenger conversations within Meta's 24-hour window; `info` shows Meta's call usage |
| `channel instagram add / list / show / test / edit / rename / remove / info / feed / messages / reply` | An Instagram professional account through your own Meta app: a caption and 1 to 4 JPEG images fetched from `--media-base`; `feed` reads the account's own media, `messages` and `reply` its direct conversations within Meta's 24-hour window; `info` shows the posts left in Meta's daily limit |
| `channel file add / list / show / test / edit / rename / remove` | A folder on this computer: each post becomes a Markdown file |
| `post create / edit / list / show / rename / remove` | Write and keep posts, with images and alt text; `--media` takes only a JPEG, PNG, GIF or WebP image, by its content (comes with v1.2.2); `show` says where a post has gone. `edit --for CHANNEL --body TEXT` gives one channel its own text, and `edit --for CHANNEL --media A,B --alt TEXT` its own images and alt text (`--no-media`: none) |
| `post publish` | Send a post now, at `--at TIME`, or at each channel's `--next-slot`; prints the live link of each. A channel's `--signature` goes at the end of the post (`--no-signature` leaves it out). A Bluesky post with an https link gets a link card with the page's title, description and image (`--no-card` leaves it out). `--thread` sends a long post to Bluesky, Mastodon or Threads as a reply chain (`--no-counter`, `--break TEXT`); a person's `--resume` goes on with a stopped chain. After a send whose answer was lost, publishing the same single post again within 24 hours first checks whether it is live, by its saved handle or by reading the account's own posts, and stops with `CONFIRM_REQUIRED` when Kongkow cannot tell. Of two runs that send the same post to the same channel at the same moment, the second stops with `SCHEDULE_NOT_PENDING` (comes with v1.2.2) |
| `schedule list / show / edit / remove` | The scheduled items: one post to one channel at one time |
| `schedule retry` | Send a waiting item again once the network's wait has passed |
| `schedule start / stop` | Run the scheduler (`--once` for one round), and stop it |
| `credential token add / edit / list / show / rename / remove` | Tokens for Telegram, Mastodon, Threads, LinkedIn, Facebook and Instagram, sealed in the vault; `--exchange` swaps a short-lived Threads token for a long-lived one, and a short-lived Facebook user token for a Page's token (`--page PAGE_ID`) |
| `credential password add / edit / list / show / rename / remove` | Bluesky app passwords with their handle, sealed in the vault |
| `credential list` | Every credential: kind, host, when it changed, the channels that use it; never a value |
| `group create / edit / list / show / rename / remove` | Group posts and channels; `--to @GROUP` publishes to a group's channels |
| `bookmark add / edit / list / show / rename / remove` | Keep links |
| `source add / list / show / pull / remove` | Turn the new items of an RSS or Atom feed into posts, sent by the scheduler or kept with `--no-publish`; the first read posts nothing |
| `list` | Everything, one line each |
| `test` | Test every channel, or those named |
| `status` | Whether the scheduler runs, what is next, what failed |
| `comments` | The comments and replies on the account's own recent posts, from every Mastodon and Bluesky channel, newest first; reads only. Answer one with `channel PROVIDER reply NAME --comment ID --text TEXT`: only under the channel's own post, never sent twice after a lost answer. Threads, Facebook and Instagram wait for a later build and a token with the comment permission; LinkedIn has no comments Kongkow can read |
| `doctor` | Check the store, the vault (and name each credential tied to no host) and the credential of every channel with a scheduled post (`--offline` skips the network) |
| `config get / set / show` | Kongkow's own settings |
| `audit list / check / export` | The local record of what was published or changed, its chain check, and a copy as JSON lines |
| `agent skill install / uninstall` | Teach Claude Code, Codex, Cursor and Gemini CLI to use Kongkow; Factory, Cline and Kiro come with v1.2.2 |
| `version` | Version, output contract and home folder |
| `schema` | Every command with its flags and data fields, every error code and exit code, machine-readable |

`kongkow --help` starts with the first commands, the help of the main
commands has examples, and `--yes` shows only on the commands that can need
it (comes with v1.2.2). Text output shows warnings, errors and
reasons whole (comes with v1.2.2). It cuts another long value, and then says
that `-o json` shows it whole (comes with v1.2.2).

## Run the scheduler

`kongkow schedule start` sends scheduled posts on time (`--every 1m` by
default, at least `10s`; `--once` for cron). Run it under launchd or systemd on your own
machine: [docs/self-host.md](docs/self-host.md). `kongkow schedule stop`
stops it; `kongkow status` says whether it runs.

`post publish` prints the proof of each post: the live link (Mastodon,
Bluesky, Threads, a public Telegram channel), the file path, or the message number
for a private Telegram chat. A scheduled post keeps its proof, and
`schedule list` and `post show` show it. When a network asks to slow
down (an HTTP 429, a `Retry-After`, Telegram's `retry_after`, Meta's
throttles), nothing was posted: the item is `waiting` with the time the
network gave, and the scheduler sends it then, or `kongkow schedule retry
ID` after that time; while it waits, nothing else goes to that channel or
to a channel with the same credential. After 5 slow-downs in a row it
fails. An item that fails writes a
`NOTICE` line to stderr, with the reason whole up to 4096 bytes (comes with v1.2.2), and
`kongkow doctor` lists failures of the last 7 days and tests the credential of every channel that has a scheduled post,
so a dead one shows up before the post is due.

## Privacy

No telemetry. Kongkow talks to a service only for the publishes you ask for and to test a credential or read an account: `channel PROVIDER test`, `channel PROVIDER info`, `channel PROVIDER feed`, `channel PROVIDER messages`, the replies you send with `channel PROVIDER reply`, `comments`, `test`, the scheduler before each round, the web feeds of `source` (read by the scheduler at most every 15 minutes, and by `source pull`), and `doctor` for each channel that has a scheduled post (`doctor --offline` sends nothing).

## Agents

```bash
kongkow agent skill install            # Claude Code, Codex, Cursor, Gemini CLI
kongkow agent skill install --project  # only for the folder you are in
kongkow agent skill install --dry-run  # show where it would write
kongkow agent skill uninstall          # remove what install wrote
```

It writes the Kongkow skill to `~/.claude/skills/kongkow/SKILL.md` (Claude
Code) and `~/.agents/skills/kongkow/SKILL.md` (Codex, Cursor, Gemini CLI and
others), and nothing else; each file it lists names the agents that read
it (since v1.2.1). Three more agents come with v1.2.2: Factory, which reads
`~/.agents/skills`, and Cline (`~/.cline/skills`) and Kiro
(`~/.kiro/skills`). Cline and Kiro get the skill only where their own folder
(`.cline`, `.kiro`) is there already, in your home folder or, with
`--project`, the current one; else the output says they were skipped, and
`kongkow agent skill install --agent kiro` adds one by name. In a project,
one whose folder is or holds a link is skipped too. It sends nothing
anywhere. Unlike Komando's installer it adds no guard hook. Kongkow stops
an AI agent's command when
its data folder is not your usual `~/.kongkow` (`OTHER_HOME`, exit 6, and no
flag lets it through). `version`, `schema` and the `--help` of a command
still answer there. So do
`kongkow --version`, a command group without a verb (such as `kongkow post`)
or with one it does not know, and the skill commands' `--dry-run` (since
v1.2.1). Run the install again after an update: a changed file is kept
as `.bak`.

Some commands are a person's only: adding a credential or a networked
channel, changing where a channel sends, renaming or removing a channel,
publishing to a protected channel, a safety setting, the home-wide skill
install. An AI agent gets `NEEDS_PERSON` (exit 6) with the command for you
to run, and `--yes` from an agent does not count.

These stops, and protected channels with them, are experimental and best
effort. Kongkow knows an AI agent only by the variables its tool sets
(`KONGKOW_AGENT`, `CLAUDECODE`, `CODEX_THREAD_ID`, `CURSOR_AGENT`,
`GEMINI_CLI`). An agent that removes them counts as a person. So the stops
catch an agent's mistake, not an agent that sets out to get past them.

What Kongkow does not stop: an AI agent runs as your user, so it can read
your files, `~/.kongkow` and its `store.key` included. Kongkow has no
command that shows a stored credential, and it sends a credential only to
the host it was added for (exit 6, and no flag lets it through); a person
who needs a value, or wants it for another host, adds it again.

See [AGENTS.md](AGENTS.md) and `skills/kongkow/SKILL.md`. Prefer `-o json`,
never add `--yes` on your own, and do not read `~/.kongkow`.

## Stability

Since 1.0.0 the commands, flags, error codes, exit codes and JSON fields that `kongkow schema` lists stay the same until 2.0.0. A minor release may add a command, a flag, a code or a field; none is removed or renamed before 2.0.0. The stops for an AI agent are experimental and best effort ([SECURITY.md](SECURITY.md)).

## License

Kongkow is free and open source under the
[GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0). You can use it
for any purpose, at home or at work. If you change Kongkow and give it to
others, or let them use it over a network, you must share the source code
of your version under the same license.

Want to build Kongkow into a closed-source product, or does your company
not allow AGPL software? A [commercial license](COMMERCIAL_LICENSE.md) is
available. Contributors sign a short
[Contributor License Agreement](CLA.md) once.

© Sugeng Agung Suganda

## Related

- Product site: [kongkow.efolusi.com](https://kongkow.efolusi.com).
- Roadmap, with the apps and what the paid plan adds: [docs/plan.md](docs/plan.md).
- Server and DevOps work belongs in [Komando](https://github.com/sgnd/komando),
  not here.
- Earlier sketches of sync and team features:
  [docs/design/extensions.md](docs/design/extensions.md). None of it is built.
