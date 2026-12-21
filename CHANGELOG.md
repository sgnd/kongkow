# Changelog

All notable changes to kongkow. Each release has a section `## vX.Y.Z - YYYY-MM-DD`;
the release workflow takes its notes from that section.

## v0.3.0 - 2026-12-20

Update now: this release has security fixes. `secret show` no longer prints a secret's value; it says whether the secret is in the vault and when it was set. The `--reveal` flag is gone. To change a value, set it again with `secret set`.

- Each secret is set for one kind of destination and its host, and kongkow sends it to that host only: `secret set NAME --kind telegram`, `--kind bluesky`, or `--kind mastodon --target https://INSTANCE`. `secret list` and `secret show` say which host each secret is for.
- After the update, restart the scheduler if it runs under launchd or systemd ([docs/self-host.md](docs/self-host.md)). A scheduler that was started before the update keeps running the old version: until it restarts, it still sends secrets by the old rules and writes to your store.
- The first run of v0.3.0 upgrades your store. It ties a stored secret to its host only when it can be sure: a Telegram bot token used only by Telegram destinations, and a Bluesky app password used only by Bluesky destinations. Every other secret, each Mastodon token included, is tied to no host, and kongkow sends it nowhere until you set it again. That run names those secrets once; `secret list` and `doctor` keep showing them. Set each again with `secret set NAME --kind telegram`, `--kind bluesky`, or `--kind mastodon --target https://INSTANCE`.
- v0.2.0 and older refuse the upgraded store: they say it was made by a newer kongkow (code `STORE_NEWER`, or `ERROR` from `secret list` and `secret set`). The store as it was before the upgrade stays in `~/.kongkow/store-before-v0.3.0.db` (a second upgrade of another copy of the store gets `-2`, `-3` and so on): to go back to v0.2.0, put that file in place of `store.db`. Going back brings back the weaknesses this release fixes, and loses every change made since the upgrade. The file still holds every old value, so delete it once kongkow works for you.
- If the upgrade cannot write that file (no free disk space, no right to write in `~/.kongkow`), it changes nothing and says what to do (`WRITE_FAILED`).
- A Mastodon instance address must use https. kongkow follows no redirect: an address that answers with a redirect (for example a bare domain that sends the API to `www.`) now fails with "the service answered with a redirect". Give the address your instance answers on, in the destination and in `secret set --target`.
- A name you choose (a secret, a destination, a post, a collection, a bookmark) is 1 to 64 characters of `a-z`, `0-9`, `-` and `_`, starting with a letter or digit. A name stored by an earlier version keeps working wherever you name something that exists: you can use, show, edit and remove it, set a secret of that name again, and `--secret-ref` takes it. When it breaks the rule, output shows it in quotes, with any character that could read as a command or a line break escaped.
- Text output, errors, hints and notices show stored text (a target, a title, a path, a job's result) and text from a service as one value: a value of letters, digits and `._-/:@%+=,~` as it is, any other value (one with a space included) in double quotes with control characters, backticks, `$` and `!` escaped. A quoted value longer than 38 columns is cut, its start and end kept, with its length after it: `"mkdir /home/me/pos…: not a directory" (120 characters)`. At a terminal, lines wrap at its width (at most 80 columns) and never inside a quoted value, so on a terminal 40 columns wide or wider each quoted value opens and closes on one row. `dest show`, `post show`, `collection show` and `bookmark show` write a long field whole, on rows of its own that each start with `  | `. JSON keeps the exact value and writes invisible and control characters as `\u` escapes. A saved job result and an audit entry hold the service's own text with the secret taken out, and text output quotes it once. A new name, target, title, path, tag, URL or note that holds a control character is refused with `USAGE`; a post's body keeps its line breaks and tabs, and `post show` marks each line of it with `  | `.
- A wrong or unknown flag is now a usage error (exit 2) on every command.

## v0.2.0 - 2026-12-19

Update now. Earlier versions could save and print your Telegram bot token when a send failed with a network error. This version keeps it out of saved jobs, the audit log and every error message. Entries an earlier version saved are cleaned the first time you run `post status`, `audit` or `doctor`, and stderr says so when they could not be cleaned. If any Telegram send ever failed, rotate the bot token with BotFather, and delete older kongkow backups and the log file of your scheduler.

- `guide install`: teaches Claude Code (`~/.claude/skills`), Codex, Cursor and Gemini CLI (`~/.agents/skills`) to use kongkow. `--project` installs into the current folder, `--dry-run` shows the plan, and a changed file is kept as `.bak`. It writes those two files and sends nothing anywhere. It adds no guard hook: kongkow protects `~/.kongkow` itself.
- Publish proof: `post publish` and `post status` show the live link of each post (Mastodon, Bluesky, a public Telegram channel) or the file path. A private Telegram chat shows the message number. The link is stored on the job.
- `doctor` tests the token of every destination that has a scheduled post, so a dead token shows up before the post is due (`--offline` skips it), and lists jobs that failed in the last 7 days.
- A scheduled job that fails writes a `NOTICE` line to stderr when `post status --run` finds it.
- `skills/kongkow/SKILL.md`, `AGENTS.md` and the README list exactly the commands the binary has; a test fails when they drift. The skill no longer says "when releases exist".
- Release headings are `## vX.Y.Z` and the release title is the tag.

## v0.1.1 - 2026-11-18

Please update. In v0.1.0, setting `HOME` could move an AI agent's store
past the `KONGKOW_HOME` guard. v0.1.1 fixes it.

- An AI agent's kongkow now also stops when a changed `HOME` would move
  its data folder away from `~/.kongkow`. Before, only `KONGKOW_HOME` was
  checked.
- `--media` takes regular files only, so a device or folder cannot hang a
  publish.
- A file destination never replaces a post it wrote before. Two posts in
  the same second used to share one name; the second now gets `_2`.
- CI runs the built binary through its main commands (`scripts/smoke.sh`).

## v0.1.0 - 2026-11-18

- Images in `--media` are uploaded to Mastodon and Bluesky (up to 4 JPEG,
  PNG, GIF or WebP files; 1 MB each on Bluesky). Every file is checked
  before anything is sent.
- `--alt` gives each image a description for screen readers, on Mastodon
  and Bluesky.
- Links and @mentions in Bluesky posts are clickable. A mention whose
  handle cannot be found stays plain text.
- Queue slots: `dest edit NAME --slots 09:00,18:00` sets daily times, and
  `post queue NAME --to DEST` takes the next free one.
- An AI agent's kongkow stops when `KONGKOW_HOME` names another folder
  than `~/.kongkow`. Any agent variable that is set counts, even empty.

## v0.0.1 - 2026-11-18

- Publish to Mastodon (instance + access token) and Bluesky (handle + app
  password). Text limits (500 and 300 characters) are checked before
  anything is sent or scheduled.
- `post publish` and `post schedule` take `--to A,B`. Every destination
  is checked before anything is sent.
- `post status --run --every 1m` keeps running as a local scheduler;
  see docs/self-host.md for launchd and systemd.
- Local posts, collections, bookmarks and destinations in a sealed store.
- Publish to Telegram and a file sink; dry-run first.
- Secrets in a sealed vault, referenced as `secret:NAME`.
- Local scheduled publishes: `post schedule`, `post status --run`, `post cancel`.
  A due job is claimed before it is sent, so it is never sent twice.
- `doctor` warns about a job stuck running.
- `post status --run` exits 1 when a job fails.
- Sealed audit log of every change.
