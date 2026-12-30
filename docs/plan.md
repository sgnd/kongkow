# Roadmap

Where Kongkow is going, what works today, and what is Coming soon. The
command line in this repository is free and open source. The web app and
the iPhone and iPad app (Coming soon) will steer it on your own computer for
free; the paid plan will add the hosted service. The apps and the service
live in separate, private repositories.

## Goal

The goal: Kongkow runs your social media and your job search from your own
computer. You write a post once, send it to every network you use, schedule
it, answer the comments and direct messages that come back, and check the
job boards you follow. You and your AI agent use the
same command, and the agent can send posts without reading your tokens. It
is meant to do the job people pay hosted schedulers such as Buffer or
Hootsuite for, without handing your accounts to a service.

Today it posts to Telegram, Mastodon, Bluesky, Threads, LinkedIn, a Facebook
Page, Instagram and a folder, and schedules those posts. The Threads,
LinkedIn, Facebook Page and Instagram channels have not yet posted to a real
account. It also reads and answers comments on Mastodon and Bluesky, and
direct messages there, on a Facebook Page and on Instagram. X and job boards
are in "Coming soon".

| Value | What it means for Kongkow |
|---|---|
| Open source, for transparency | The CLI is AGPL. Every path that sends a post is code you can read. |
| Self-hosted, for ownership | Posts, scheduled items and the vault live in `~/.kongkow`. The scheduler runs on your machine or your own server. |
| Private, for protection | No telemetry. Kongkow talks to a network only to send what you asked for, to test a token or to read an account. |
| Secure, for trust | Tokens are sealed in a vault. A channel refers to its credential by name, so an agent can publish without reading it. |
| Cloud, for convenience | The paid plan will run your schedule while your computer is off. Optional. |
| Commercial, for sustainability | The paid plan and a commercial licence for the CLI pay for the work. |

## Works today

As of v1.2.0. `kongkow schema` lists every command.

| Area | What you can do |
|---|---|
| Posts | Write, edit, rename, list and remove posts (`post create`), with images and alt text for each image. Group posts and channels (`group`) and keep links as bookmarks. `post show` says where a post has gone. |
| Channels | Telegram, Mastodon, Bluesky, Threads, LinkedIn, a Facebook Page, Instagram, and a folder on disk (`channel PROVIDER add`, `test`; `info` on all but the folder). Up to 4 images per post go to every network but Telegram; Instagram needs at least one. The Threads, LinkedIn, Facebook Page and Instagram channels are built against each network's documented API and tested against fake servers; they have not yet posted to a real account. Links and mentions in Bluesky posts are clickable. |
| Publish | Send one post to several channels at once (`post publish NAME --to A,B` or `--to @GROUP`). Every channel and the text length (500 on Mastodon, 300 on Bluesky, for example) are checked before anything is sent. `--dry-run` shows what would go out. A partial publish exits 5 and says which channels are done. |
| Proof | `post publish` prints the live link of each channel: a link for a network post, the message number for a private Telegram chat, the file path for a folder. `post show` and `schedule list` keep it. |
| Schedule | Publish at a time (`--at`), or give each channel daily slots and take the next free one (`--next-slot`). Move or cancel an item that has not run (`schedule edit`, `schedule remove`). |
| Scheduler | `schedule start` sends due posts on your own machine, one scheduler per data folder; `schedule stop` stops it, `status` shows it. [self-host.md](self-host.md) runs it under launchd or systemd. |
| Health | `doctor` checks the store and the vault, names each credential tied to no host, tests the credential of every channel with a scheduled post, and lists items that failed in the last 7 days. `test` tests every channel. A failed item writes a `NOTICE` line. |
| Vault | Tokens and app passwords are stored with AES-256-GCM in `~/.kongkow` (`credential token add`, typed at a prompt or piped). A channel names its credential. Each credential is added for one host and sent to that host only. |
| Posts from a feed | Turn the new items of an RSS or Atom feed into posts (`source add`, `source pull`), sent by the scheduler or kept with `--no-publish` ([posts-from-feed.md](design/posts-from-feed.md)). |
| Feed | Read the home timeline of a Mastodon or Bluesky channel, the feed of a Facebook Page or an Instagram account's own media as plain text, page by page (`channel PROVIDER feed`). Feed text is cleaned of HTML and control characters and marked untrusted for agents. Built against each network's documented API; live proof waits for an account. Telegram has none: a bot has no home timeline ([read-feed.md](design/read-feed.md)). |
| Direct messages | Read the direct conversations of a Mastodon, Bluesky, Facebook Page or Instagram channel and the messages of one (`channel PROVIDER messages`), and answer in one (`channel PROVIDER reply`). Message text is cleaned like feed text and marked untrusted. A reply follows the rules of a publish: a protected channel needs a person, and an agent cannot reply through one. Built against each network's documented API; live proof waits for an account. Telegram has none: a bot cannot list its private chats ([direct-messages.md](design/direct-messages.md)). |
| Comments | Read the comments on your own recent posts on Mastodon and Bluesky in one list (`comments`), and answer one (`channel PROVIDER reply --comment ID`). Built against each network's documented API; live proof waits for an account ([comments.md](design/comments.md)). |
| Record | `audit list` lists what was published or changed, and under which name; `audit check` checks the chain; `audit export` saves it. |
| Agents | `agent skill install` writes the Kongkow skill for Claude Code, Codex, Cursor and Gemini CLI. Output is JSON when piped (`-o json`). An agent's Kongkow refuses another data folder and the person-only commands (best effort: see SECURITY.md). |
| Install | One file for macOS, Linux and Windows (amd64 and arm64): `install.sh` (macOS, Linux), Homebrew (`brew install sgnd/tap/kongkow`, macOS and Linux), Scoop (Windows: `scoop bucket add sgnd https://github.com/sgnd/scoop-bucket`, then `scoop install sgnd/kongkow`) or the release page. |

## Coming soon

In this order. Each step is one release; a step does not wait for the
paid plan.

| Step | What it adds |
|---|---|
| Comments and direct messages | Comments on Threads, Facebook and Instagram, each with a token that has the network's comment permission. Saved replies that Kongkow sends by itself while your computer is on. A first comment under your own post right after it is published. |
| Agents over MCP | `agent mcp start` and `stop`: a local MCP server over the same commands. Tokens never go to the agent, and a protected channel still needs a person. |
| Posts that go out with the laptop closed, for free | Mastodon posts handed to the Mastodon server's own schedule (`held_by: server`). |
| Vault | A vault key that Kongkow generates at full strength, never a passphrase a person picks: `config vault passphrase`, and `export` and `import` sealed with a generated key. `config vault keychain` once Kongkow can reach the OS keychain without cgo. |
| Updates | `update`, which installs a newer release, checked the same way as `install.sh` checks it. |

Then, each after its network's or board's API rules are checked:

| Item | Note |
|---|---|
| More networks: X | After its API access is in place. |
| Job boards: Glints, Jobseeker and more | Check new listings that match what you look for, from the command line. One board per release, each after its API access is in place. |
| A Bluesky service other than bsky.social | `channel bluesky --server`, with the credential tied to that service. |
| Bulk import of posts, and posts that go out again | Many posts from one file; a good post sent again later. |
| More agents for the skill installer | Cline, Kiro and Factory beside the four of today. |
| A guided mode in the terminal | For people who do not know the commands yet, after Komando has one. |

## Apps and the paid plan

The CLI stays complete without an account. The web app and the iPhone and
iPad app will also watch and steer the Kongkow on your own computer for free,
through a small link program you run beside it. The paid plan
adds what needs our server. The apps and the service live in separate, private repositories: one for the
hosted service with the web app, one for the iPhone and iPad app. There is
no desktop app: the web app covers desk work.

| What you get | Where |
|---|---|
| The schedule runs while your computer is off | Cloud |
| Comments and direct messages answered while your computer is off | Cloud |
| Your posts, channels and schedule on all your devices | Cloud, web app, iPhone and iPad app |
| Write, schedule and watch the queue in a browser, for the Kongkow on your own computer | Web app, free |
| Posts made with the phone camera, notifications of comments and messages, and control of the scheduler on your own machine | iPhone and iPad app, free |
| A second person approves a post before it goes out | Cloud, iPhone and iPad app |
| A team with roles and one shared inbox for comments and messages | Cloud |
| Tools for the paid features over MCP | Cloud |
| Sign in with Efolusi ID, the same sign-in other Efolusi products use | Efolusi ID and billing |

The web app, the iPhone and iPad app and the paid plan are Coming soon.
Login and billing come from Efolusi ID and the shared billing service
and are never built into Kongkow.

## Known limits

| Limit | State |
|---|---|
| Mastodon may still be processing a large image when the post is sent, so the post can fail | open |
| Telegram and folder posts list local file paths, which can show your username | open |
| `post publish` checks Kongkow's own limits (Mastodon: 500 characters, 4 images; Bluesky: 300 characters, 4 images), not the ones a Mastodon server reports; `channel mastodon info` shows both | open |
| Signed macOS binaries | put off: needs an Apple Developer ID. Releases already carry signed checksums that `install.sh` checks. |

## How this file is kept

An item moves to "Works today" in the release that ships it. An item that
is put off stays here with the reason. The history of this file is in git.
