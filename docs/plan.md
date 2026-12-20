# Roadmap

Where kongkow is going, what works today, and what comes next. The
command line in this repository is free and open source. The paid plan
adds the web app, the iPhone and iPad app and the hosted service, which
live in separate, private repositories.

## Goal

The goal: kongkow runs your social media from your own computer. You write
a post once, send it to every network you use, schedule it, and answer the
comments and direct messages that come back. You and your AI agent use the
same command, and the agent can send posts without reading your tokens. It
is meant to do the job people pay hosted schedulers such as Buffer or
Hootsuite for, without handing your accounts to a service.

Today it posts to Telegram, Mastodon and Bluesky and schedules those posts.
Comments, direct messages and more networks are in "Comes next".

| Value | What it means for kongkow |
|---|---|
| Open source, for transparency | The CLI is AGPL. Every path that sends a post is code you can read. |
| Self-hosted, for ownership | Posts, scheduled jobs and the vault live in `~/.kongkow`. The scheduler runs on your machine or your own server. |
| Private, for protection | No telemetry. kongkow talks to a network only to send what you asked for or to test a token. |
| Secure, for trust | Tokens are sealed in a vault. A destination refers to its token by name, so an agent can publish without reading it. |
| Cloud, for convenience | The paid plan will run your schedule while your computer is off. Optional. |
| Commercial, for sustainability | The paid plan and a commercial licence for the CLI pay for the work. |

## Works today

As of v0.3.0.

| Area | What you can do |
|---|---|
| Posts | Write, edit, list and remove drafts (`post draft`), with images and alt text for each image. Group posts in collections and keep links as bookmarks. |
| Networks | Telegram, Mastodon, Bluesky, and a folder on disk (`dest add`, `dest test`). Up to 4 images per post go to Mastodon and Bluesky. Links and mentions in Bluesky posts are clickable. |
| Publish | Send one post to several destinations at once (`post publish NAME --to A,B`). Every destination and the text length (500 on Mastodon, 300 on Bluesky) are checked before anything is sent. `--dry-run` shows what would go out. |
| Proof | `post publish` prints the live link of each destination: a link for Mastodon, Bluesky and a public Telegram channel, the file path for a folder. A scheduled post keeps its link, and `post status` shows it. |
| Schedule | Schedule a post for a time (`post schedule`), or give each destination daily slots and take the next free one (`post queue`). Cancel a job that has not run. |
| Scheduler | `post status --run --every 1m` sends due posts on your own machine. [self-host.md](self-host.md) runs it under launchd or systemd. |
| Health | `doctor` checks the store and the vault, names each secret tied to no host, tests the token of every destination with a scheduled post, and lists jobs that failed in the last 7 days. A failed job writes a `NOTICE` line. |
| Vault | Tokens are stored with AES-256-GCM in `~/.kongkow` (`secret set`, typed at a prompt). A destination refers to its token by name. Each token is set for one host and sent to that host only. |
| Record | `audit` lists what was published or changed, and by whom. |
| Agents | `guide install` writes the kongkow skill for Claude Code, Codex, Cursor and Gemini CLI. Output is JSON when piped (`-o json`). An agent's kongkow refuses to use another data folder. |
| Install | One file for macOS, Linux and Windows (amd64 and arm64), from `install.sh` (macOS, Linux) or the release page (Windows). |

## Comes next

In this order. Each step is one release; a step does not wait for the
paid plan.

| Step | What it adds |
|---|---|
| v0.4.0: one command structure | The same grammar as komando: `kongkow channel PROVIDER VERB NAME` for the networks you connect, `kongkow NOUN VERB` for kongkow's own things (posts, schedules, credentials, groups, bookmarks). A `schema` command that lists every command, `status`, `import` and `export`. One clean cut with a migration of `~/.kongkow`; the skill, AGENTS.md and README change in the same release. Spec: [design/command-structure-v1.md](design/command-structure-v1.md). The `agent mcp` commands in that spec ship with the step "Agents over MCP" below. |
| Comments and direct messages | Read and answer the comments on your posts and your direct messages, on Mastodon and Bluesky first, then Telegram. Saved replies that kongkow sends by itself while your computer is on. A first comment under your own post right after it is published. |
| Agents over MCP | A local MCP server over the same commands. Tokens never go to the agent, and a protected destination still needs a person. |
| Posts that go out with the laptop closed, for free | Mastodon posts handed to the Mastodon server's own schedule. |
| Vault | A vault key that kongkow generates at full strength, never a passphrase a person picks. |
| Releases | Signed checksums that `install.sh` verifies, as komando does. |

Later, each after its network's API rules are checked:

| Item | Note |
|---|---|
| More networks: Threads, LinkedIn, X | One network per release, each after its API access is in place. |
| Bulk import of posts, and posts that go out again | Many posts from one file; a good post sent again later. |
| More agents for the skill installer | Cline, Kiro and Factory beside the four of today. |
| A guided mode in the terminal | For people who do not know the commands yet, after komando has one. |

## Paid plan

The CLI stays complete without an account. The paid plan adds what needs a
server or a phone. It lives in separate, private repositories: one for the
hosted service with the web app, one for the iPhone and iPad app. There is
no desktop app: the web app covers desk work.

| What you get | Where |
|---|---|
| The schedule runs while your computer is off | Cloud |
| Comments and direct messages answered while your computer is off | Cloud |
| Your posts, destinations and schedule on all your devices | Cloud, web app, iPhone and iPad app |
| Write, schedule and watch the queue in a browser | Web app |
| Posts made with the phone camera, notifications of comments and messages, and control of the scheduler on your own machine | iPhone and iPad app |
| A second person approves a post before it goes out | Cloud, iPhone and iPad app |
| A team with roles and one shared inbox for comments and messages | Cloud |
| Tools for the paid features over MCP | Cloud |
| Sign in with your Efolusi account, the same one other Efolusi products use | Efolusi account and billing |

None of the paid plan is built yet. Login and billing come from the shared
Efolusi account and billing service and are never built into kongkow.

## Known limits

| Limit | State |
|---|---|
| Mastodon may still be processing a large image when the post is sent, so the post can fail | open |
| Telegram and folder posts list local file paths, which can show your username | open |
| Signed macOS binaries | put off: needs an Apple Developer ID. Signed checksums are in "Comes next". |

## How this file is kept

An item moves to "Works today" in the release that ships it. An item that
is put off stays here with the reason. The history of this file is in git.
