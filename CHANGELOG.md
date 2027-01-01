# Changelog

All notable changes to Kongkow. Each release has a section `## vX.Y.Z - YYYY-MM-DD`;
the release workflow takes its notes from that section.

## v1.2.2 - 2027-01-02

Two commands can no longer send the same post to the same channel at once, and a Mastodon post whose answer was lost is checked again before a new send. Text output shows every warning and error whole, up to 4096 bytes. The help starts with the first commands, and the agent skill reaches three more agents. No new command, no new error code, and the store stays as it is.

Added:

- `kongkow --help` starts with the first commands, and the main commands have examples.
- `agent skill install` and `uninstall` take `--agent factory`, `cline` and `kiro`. Cline and Kiro get the skill only where their own folder is there already, or when `--agent` names them. `install` lists the agents left out in the field `skipped`, with the reason; `uninstall` lists one only when a link is in the way.
- `channel instagram feed` shows its warning in text output too.
- When the container of a Threads or Instagram post cannot be saved before the post goes out, the result has a warning. A chain's result carries the warnings of its parts.

Changed:

- `--yes` shows in the help only on the commands that can need it. Every command still takes it.
- `post create` and `post edit`, also with `--for`, refuse a `--media` file that is not a JPEG, PNG, GIF or WebP image by its content (`USAGE`, exit 2). Before, a file channel took any file and listed its path. A post stored before with another file can stay.
- Text output shows warnings, errors, details and reasons whole, up to 4096 bytes. When it cuts another long value, it says that `-o json` shows it whole.
- An error in `results[]`, the reason of a channel that `comments` skipped and the error of a failed test in `doctor` are cut at 4096 bytes too, after tokens are hidden.
- A send that was stopped in the middle now holds its post back for 15 minutes. `doctor` calls the item stuck, and `schedule remove` can cancel it, after 15 minutes, not 10.
- `doctor` and the LinkedIn and file channel errors say more exactly what is wrong: a folder that cannot be made, a broken link higher up in the path, a token of another LinkedIn member.

Fixed:

- Mastodon: when the answer of a send was lost and its repeat was told to slow down, the post went out a second time later if the first one was live. Now the item is `failed`, the scheduler does not send it again, and the next `post publish` checks first.
- Two commands that send the same post to the same channel at the same moment both sent it. Now one sends, and the other stops with `SCHEDULE_NOT_PENDING` and a hint. This covers `post publish`, also to several channels and with `--thread` or `--resume`, `schedule retry` and replies to comments. `post publish` also stops while the scheduler sends the post.
- `post publish --yes` of a post changed after a lost answer warns that the text sent before may be live too.

Known limits: a scheduled item that comes due while `post publish` sends the same post still goes out. Two identical `reply --conversation` commands at the same moment both go out. A Mastodon item that an older version left waiting after a lost answer and a slow-down still goes out without a check.

Maintainers: the release check installs the tag with `go install` too, and the secret scan reads files that git calls binary.

Not proven live yet: the same as for v1.2.0 below.

Rollback: install v1.2.1 (`KONGKOW_VERSION=v1.2.1` with install.sh; with Homebrew or Scoop, uninstall that copy first). The store format is the same.

## v1.2.1 - 2026-12-31

Clearer answers from a newcomer's walk of the command line, and a guide that says where each secret comes from. No new command, no new error code, and the store stays as it is.

Added:

- `kongkow --version` prints the same as `kongkow version`.
- A mistyped subcommand names the close one: `kongkow post creat` says "did you mean `kongkow post create`?".
- `agent skill install` and `uninstall` name the agents that read each file: `files[].agents` in JSON, `(read by ...)` in text.
- [docs/credentials.md](docs/credentials.md) says step by step where a Telegram bot token and chat ID, a Mastodon access token and a Bluesky app password come from.
- After a send, `post publish` warns when the post had already gone to that channel. A dry run and a thread chain of two or more parts do not say so.

Changed:

- `post create` refuses a post with no title, no text and no image, and `post edit` refuses an edit that would leave one so, or that names nothing to change (`USAGE`, exit 2).
- `bookmark add` and `bookmark edit` take only `http` and `https` links with a host (`USAGE`, exit 2). A link stored before can stay.
- A person's `post publish --dry-run` to a protected channel goes on without `--yes`, and the output says that the send needs it. An AI agent is stopped as before.
- The error of a failed command is cut at 4096 bytes, after tokens are hidden, and says how much was left out. An error in `results[]` is not cut.
- `agent skill uninstall` also removes the `kongkow`, `skills` and agent folders above the file (such as `.agents`), each only while it is empty. It stops at a linked folder.
- `schedule show` text writes times in local time, as `schedule list` does, and leaves out `held_by` when it is `local`. JSON is the same.
- `channel PROVIDER remove` text prints the fields `action` and `name`, where it printed `removed NAME`. JSON is the same.
- `channel file add` and `channel file edit` read a quoted `~` or `~/x` in `--dir` as the home folder.

Fixed:

- For an AI agent in another data folder, a command group without a verb, a mistyped subcommand, and the skill commands' `--dry-run` answered `OTHER_HOME`. They now give help, a usage error and the dry run.
- A failed row of `post publish`, and the meanings in `config show`, are shown whole instead of cut in the middle.
- An empty `channel PROVIDER list` or `credential KIND list` names its own add command, and `audit check` says "45 entries".
- The README named too few scopes for a Mastodon token: it also needs `profile`, and `write:media` for images.

Maintainers: CI checks the size of each archive and the start time, scans every change for secrets, and the mutation workflow is gone, as mutation testing runs outside this public repository.

Not proven live yet: the same as for v1.2.0 below.

Rollback: install v1.2.0 (`KONGKOW_VERSION=v1.2.0` with install.sh; with Homebrew or Scoop, uninstall that copy first). The store format is the same.

## v1.2.0 - 2026-12-30

Four new networks, posts as thread chains, a post that is never sent twice, waiting after a slow-down, images and text per channel, and one list of comments. The store moves from format 3 to 4 on the first command; nothing is renamed or removed from the output. One error code is corrected: a slow-down (HTTP 429) from Telegram, Mastodon or Bluesky was reported as `REMOTE_REFUSED` and is now `QUOTA_REACHED` (see Changed).

Added:

- Threads channel: `channel threads add` with your own Meta app and token, and `credential token add --provider threads [--exchange]`. Posts with text, one image or up to 4 images, now or scheduled. Images are read from the public https folder you name with `--media-base`. The token is refreshed before it ends.
- LinkedIn channel: posts to your own LinkedIn profile through your own LinkedIn app, with `--visibility public|connections`, text and up to 4 images. Kongkow counts its calls per day and refuses a send that would pass the day's limit.
- Facebook Page channel: posts to a Page you manage through your own Meta app (`credential token add --provider facebook --exchange --page PAGE_ID`), with images and a link preview (`--no-card` leaves it out). `feed`, `messages` and `reply` read the Page's posts and answer a Messenger conversation.
- Instagram channel: posts to an Instagram professional account through your own Meta app, with one image or a carousel of 2 to 4, and `feed`, `messages` and `reply`.
- Thread chains: `post publish --thread` sends a long post to Bluesky, Mastodon or Threads as a chain of replies, now or scheduled. `--no-counter` leaves out the "1/4" counter at the end of each part, `--break TEXT` marks where a part must end, and `--resume` (a person only) goes on from the first part not sent. `--dry-run` lists each part.
- A post is never sent twice after a lost answer. When the answer to a send is lost, a later publish of the same post, `--resume` or the scheduler first checks whether the post is live, and sends again only when the network says it is not there. When it cannot tell, Kongkow asks a person (`CONFIRM_REQUIRED`). `post show` lists such sends under `lost_sends`.
- Wait after a slow-down: when a network says "slow down", the item gets the status `waiting` and is sent again at the time the network gave. `schedule retry ID` sends a waiting or failed item again. `status` lists waiting items, and `schedule list --status waiting` shows them.
- Images and alt text per channel: `post edit NAME --for CHANNEL --media PATHS --alt TEXT` gives one channel its own images, and `--no-media` sends that channel none. Other channels keep the post's images.
- Text per channel: `post edit NAME --for CHANNEL --body TEXT` sends that channel its own text instead of the body.
- Signature per channel: `channel PROVIDER add|edit --signature TEXT` adds a line to every post published there; `post publish --no-signature` leaves it out.
- `kongkow comments` lists the comments on your own recent posts across Mastodon and Bluesky channels, newest first. `channel PROVIDER reply NAME --comment ID` answers one, only under a post of the channel's own account.
- `channel mastodon|bluesky feed NAME` reads the home timeline.
- `channel mastodon|bluesky messages NAME` lists direct conversations, and `reply NAME --conversation ID` answers one.
- Bluesky link card: a post with an https link and no images gets a preview card of the first link. `post publish --no-card` turns it off.
- Posts from a feed: `source add NAME --url URL --to CHANNELS` reads an RSS or Atom feed, and the scheduler turns each new item into a post. `source pull`, `source list`, `source show` and `source remove` manage it.
- New error codes: `TOO_MANY_LINKS` (exit 2), `REPLY_WINDOW_CLOSED` (exit 6), `QUOTA_REACHED` (exit 5), `SOURCE_NOT_FOUND` (exit 3) and `SOURCE_TOO_SOON` (exit 8).

Changed:

- Every scheduled item has `parts[]`, one entry per send, with its status, link and check.
- A reply whose answer was lost is kept until a rerun settles it, instead of being dropped after 24 hours; the rerun checks first.
- New status value `waiting` on items, on `post publish` rows and on parts, with the part fields `wait_until` and `waits`. A part's `check` can be `found`, `absent_by_handle`, `absent_by_lookup`, `unclear` or `superseded` (a person sent a changed post instead).
- The JSON error of a slow-down carries `wait_until` beside `code` and `hint`.
- A 429 "slow down" answer from Telegram, Mastodon or Bluesky was reported as a refusal, `REMOTE_REFUSED`. It is now `QUOTA_REACHED`, with `wait_until`.
- Maintainers: a new workflow, run by hand, checks a published release from install.sh, Homebrew and Scoop.
- New output fields: `results[].text`, `results[].check`, `media` and `media_from` on `post publish`; `variants`, `media_variants`, `lost_sends` and `waiting_sends` on `post show`; `signature` and `reply_sends` on `channel PROVIDER show`; `sources` in `schedule start` data.
- `POST_TOO_LONG` and `MEDIA_NOT_ALLOWED` now name the channel, and their hints point to `--for`, `--no-signature` or `--thread`.
- `channel PROVIDER reply` now answers a direct message or a comment.
- A post or a reply is sent once per call: a dropped connection is a lost answer, which the next run checks, and never a second send by the HTTP layer.
- Mastodon account IDs of Pleroma, Akkoma and GoToSocial servers are read.
- `post publish --dry-run` runs each channel's own test (the check `channel PROVIDER test` runs: credential and connection) and still sends nothing. A channel that fails it is a row with status `failed`, `error` and the new field `results[].code`, instead of `would_publish`; the dry run then exits as the publish would (one channel: its error and exit code; several: exit 5).
- Errors, hints and warnings in text mode show a long quoted value whole instead of cutting it in the middle: the message breaks before the value, and the value goes on rows that each start with `  | `. List rows on stdout still cut a long value; JSON holds it whole.
- `channel file add` and `channel file edit` refuse a folder that cannot be made, with the new error code `FOLDER_UNUSABLE` (exit 1) and a hint. `channel file test` and a publish to such a folder now give `FOLDER_UNUSABLE` too, where a publish gave `ERROR`; the test says "is not a folder" where it said "is not a directory". A failed send stored with that code shows it in front of the message (`FOLDER_UNUSABLE: …`) in `schedule list`, `schedule show`, the scheduler's notice, `doctor` and `audit list`.
- `audit list` text rows name what each command acted on (its name, key or ID, and the channel of a publish).
- `--body` together with `--body-file` on `post create` or `post edit` is a usage error (exit 2); before, the file won silently.

Fixed:

- A security fix shipped; see SECURITY.md for how to report.

Not proven live yet: the Threads, LinkedIn, Facebook Page and Instagram channels are built against the networks' documented APIs and tested against fake servers; they have not yet posted to a real account. On Mastodon and Bluesky, posting was proven earlier; every new network call there has been tested only against fake servers: `feed`, `messages`, `comments` and `reply`, thread chains, the check after a lost send, waiting and `schedule retry` after a slow-down (also on Telegram), the Bluesky link card, and fetching posts from an RSS or Atom `source`. Comments on Threads, Facebook and Instagram wait for a permission from Meta: `comments` lists those channels under `skipped[]`, and `reply --comment` there is a usage error.

Upgrade note: the store moves from format 3 to 4 on the first command without `--dry-run`. Before the move Kongkow keeps a copy of the old store in `backup-before-v1-2-0/store.db` in the data folder. A `--dry-run` on an unmoved store is `MIGRATION_PENDING` and says how many items move. An older kongkow refuses the moved store with `STORE_NEWER`.

Rollback: install v1.1.0 (`KONGKOW_VERSION=v1.1.0` with install.sh; with Homebrew or Scoop, uninstall that copy first), stop any scheduler, then put `backup-before-v1-2-0/store.db` back as `store.db` in the data folder. Posts, sends and channel changes made with v1.2.0 after the move are not in that copy. A data folder that v1.2.0 created itself has no such copy: v1.1.0 cannot open it.

## v1.1.0 - 2026-12-24

More ways to install, clearer output, and a few fixes. Nothing is renamed or removed; three JSON fields are added.

Added:

- Install with Homebrew on macOS and Linux: `brew install sgnd/tap/kongkow`. Each release updates the formula.
- Install with Scoop on Windows: `scoop bucket add sgnd https://github.com/sgnd/scoop-bucket`, then `scoop install sgnd/kongkow`. Each release updates the manifest.
- `channel PROVIDER info` says what `post publish` checks, with three new fields for Mastodon and Bluesky: `publish_text_limit`, `publish_images` and `publish_image_bytes`.
- `install.sh` shows its progress at a terminal.
- The README has an Uninstall section, and SECURITY.md says how to check a download by hand.

Changed:

- A usage error names the problem in one plain line; for a mistyped command it suggests the closest one.
- `post publish` shows the message number for a private Telegram chat; a public chat still shows its link.
- A file-channel test no longer makes a missing folder. For a channel with a scheduled post, `doctor` names it as a warning and exits 0; a publish still makes the folder.
- Turning the audit log off (`config set audit false --yes`) is itself the last entry of the log.
- `make dist` archives and checksums only the targets in `PLATFORMS`.

Fixed:

- Running `status` or `schedule stop` can no longer make `schedule start` fail.
- A credential rename changes the vault and the channels in one write, so a scheduler round never sees half a rename.
- The release scripts check the whole value of a tag, a checksum and a manifest name.

Upgrade note: restart a scheduler that an older kongkow started. Stop it the way you started it (your service manager, or the old `kongkow schedule stop` before you update), then start it with v1.1.0, as `docs/self-host.md`, "After an update", shows. Until then `status` and `schedule stop` read it as "not running", and it still keeps a second scheduler from starting.

Rollback: on macOS or Linux, `curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/kongkow/main/install.sh | KONGKOW_VERSION=v1.0.0 sh` (the variable is set for `sh`). With Homebrew or Scoop, uninstall that copy first. On Windows, download `kongkow_windows_amd64.zip` or `_arm64.zip` of v1.0.0 from the release page. Nothing in the store changes.

## v1.0.0 - 2026-12-22

The first stable version. Commands, flags, error codes, exit codes and JSON fields, as `kongkow schema` lists them, stay the same until 2.0.0. A new command, flag, code or field may come in a minor release; nothing is removed or renamed before 2.0.0.

No code changes since v0.6.0.

What 1.0.0 states plainly:

- The stops for an AI agent and protected channels are experimental and best effort: kongkow knows an agent only by the variables its tool sets ([SECURITY.md](SECURITY.md)).
- On every system (macOS, Linux and Windows) the vault key is a file beside the store; a program that runs as your user can read both. Keep no real token in a kongkow vault on a computer where an AI session runs as the same user.
- `update`, `export`, `import`, `config vault keychain|passphrase`, a Bluesky server other than bsky.social and `agent mcp` are not in this release; each may come in a minor release ([docs/plan.md](docs/plan.md)).

Rollback: install v0.6.0 with `KONGKOW_VERSION=v0.6.0`. Nothing else changes: the store and the commands are the same.

## v0.6.0 - 2026-12-22

The command and JSON contract before 1.0.0: errors say what kind of failure they are.

Changed:

- A wrong number of arguments is `USAGE` (exit 2), not `ERROR` (exit 1). An unknown command, an unknown flag or a wrong argument count prints in the format `-o` asked for.
- Network failures have their own codes: `CONNECT_FAILED` (exit 4), `TIMEOUT` (exit 7), `REMOTE_REFUSED` (exit 5), for `post publish` to one channel and for `channel PROVIDER test` and `info`. Rows of `test` carry the same codes; `test` still exits 1.
- `VAULT_LOCKED` (exit 1) for a passphrase store opened without `KONGKOW_VAULT_PASS` or with another one. Before, this was `ERROR` or `STATE_CORRUPT`.
- A new store refuses a passphrase shorter than 15 characters. Existing stores still open, and `kongkow doctor` warns.
- A relative `--dir` or `--media` is stored as a full path, and a missing `--media` file is refused when a post is created or edited.

New:

- `kongkow schema` lists each command's `data` fields.
- A failed audit-log write is a warning.

Fixed:

- `audit list` and `audit export` give times in UTC.

What to do after the update:

- Scripts that read exit 1 for a usage or network error read the new codes and exits.
- A channel or post saved before this release with a relative `--dir` or `--media` path keeps it: edit it once with a full path.

Docs: the AI agent stops and protected channels are experimental and best effort (kongkow knows an agent only by the variables its tool sets); `audit check` does not detect an older copy of the whole store; the launchd example logs under your own folder. Release: only the highest version is marked latest, and release runs queue.

Rollback: install v0.5.0 with `KONGKOW_VERSION=v0.5.0`. The store format is the same; paths stored in full stay full.

## v0.5.0 - 2026-12-22

Changed: a scheduled item to a protected channel is sent only with a person's yes. The yes is stored with the item when a person runs `post publish ... --yes` or `schedule edit ... --yes`, and it holds only while the post and its image files are unchanged since. Before, a person's item to a protected channel failed under the scheduler as [docs/self-host.md](docs/self-host.md) runs it.

What to do after the update:

- Items scheduled to a protected channel without that yes, which includes every item made by v0.4.0 or older, now fail when they come due. To send one again, a person runs `kongkow post publish NAME --to CHANNEL --at TIME --yes`.
- Give `--media` full paths: the scheduler reads a relative path from the folder it runs in, and an item whose image it cannot find there fails.
- The scheduler's own `--yes` no longer counts for a protected channel.

Also:

- [SECURITY.md](SECURITY.md) says what the vault passphrase mode does: with `KONGKOW_VAULT_PASS` the key is only as strong as the passphrase you choose.

Rollback: install v0.4.0 with `KONGKOW_VERSION=v0.4.0`. The store format is the same; v0.4.0 does not read the stored yes, so a protected item scheduled under v0.5.0 fails under v0.4.0's rules.

## v0.4.0 - 2026-12-21

Changed, breaking: kongkow has a new command structure, the same grammar as komando. `kongkow channel PROVIDER VERB NAME` for the networks and folders you connect, `kongkow NOUN VERB [NAME]` for kongkow's own things, `kongkow VERB` for the rest. Every renamed command is gone, with no alias: its old name is a usage error (exit 2). A command whose name did not change (`post edit`, `post show`, `bookmark add`) runs as before, and `ls`, `rm` and `mv` are synonyms of `list`, `remove` and `rename`, so `post rm` still runs. Scripts, launchd and systemd files, and your AI agent's skill need the new commands (table below). `kongkow schema` lists every command, flag, error code and exit code.

What to do after the update:

- Stop the scheduler of v0.3.0 (`post status --run`) before you update, then run it again as `kongkow schedule start` ([docs/self-host.md](docs/self-host.md)). While a v0.3.0 scheduler is sending an item, the move refuses with `SCHEDULER_RUNNING` and changes nothing.
- The first command moves your store in `~/.kongkow` to v0.4.0, once, and says what it moved: destinations become channels, secrets credentials, collections groups and jobs scheduled items. Each credential keeps its value and the host its secret was tied to; one tied to no host stays tied to none. The store as it was stays in `~/.kongkow/backup-before-v0-4-0/store.db`; kongkow never reads it, and you delete it once v0.4.0 works for you (it holds every old value). A move that is cut off changes nothing, and the next command moves the store again. v0.3.0 and older refuse the moved store (`STORE_NEWER`): to go back, put the backup in place of `store.db`, and lose every change made since.
- A command with `--dry-run` on a store that is not moved yet changes nothing and stops with `MIGRATION_PENDING` (exit 8): run `kongkow doctor` once without it.
- Run `kongkow agent skill install` again (with `--project` where you used it), so your AI agent learns the new commands.
- A Bluesky handle moves from the destination to its password credential. When the move could not tell the handle (no Bluesky destination named the secret, or several with different handles), it says so: set it with `kongkow credential password edit NAME --user HANDLE`, which asks for the app password again.
- Output is contract 2: `dest` is `channel`, `kind` is `provider`, `target` is `chat`, `server` or `dir`, `secret_ref` is `credential` (`credential:NAME`), `collection` is `group`, a job is a scheduled item. Error codes: `DEST_NOT_FOUND` is `CHANNEL_NOT_FOUND`, `SECRET_NOT_FOUND` is `CREDENTIAL_NOT_FOUND`, `SECRET_NOT_FOR_HOST` is `CREDENTIAL_NOT_FOR_HOST`, `COLLECTION_NOT_FOUND` is `GROUP_NOT_FOUND`, `JOB_NOT_FOUND` is `SCHEDULE_NOT_FOUND`, `JOB_NOT_PENDING` is `SCHEDULE_NOT_PENDING`, `PROTECTED_TARGET` is `PROTECTED_CHANNEL`.

| v0.3.0 | v0.4.0 |
|---|---|
| `dest add NAME --kind K --target T --secret-ref secret:S` | `channel K add NAME --chat T` (telegram), `--server T` (mastodon), `--dir T` (file), with `--credential S`; bluesky takes `--credential S` only |
| `dest edit\|list\|show\|rm\|test` | `channel K edit\|list\|show\|remove\|test` |
| `secret set NAME --kind telegram` | `credential token add NAME --provider telegram` |
| `secret set NAME --kind mastodon --target https://INSTANCE` | `credential token add NAME --provider mastodon --server https://INSTANCE` |
| `secret set NAME --kind bluesky` | `credential password add NAME --user HANDLE` |
| `secret set NAME` again (a new value) | `credential token\|password edit NAME` |
| `secret list`, `secret show NAME`, `secret rm NAME` | `credential list`, `credential KIND show NAME`, `credential KIND remove NAME` |
| `secret set ... --value V` | removed: the value is typed hidden at a terminal or piped on stdin |
| `post draft`, `post compose` | `post create` |
| `post rm` | `post remove` |
| `post schedule NAME --to D --at T` | `post publish NAME --to D --at T` |
| `post queue NAME --to D` | `post publish NAME --to D --next-slot` |
| `post status` | `schedule list`, `status` |
| `post status --run [--every 1m]` | `schedule start --once`, `schedule start --every 1m` |
| `post cancel JOB` | `schedule remove ID` |
| `collection add\|list\|show\|rm` | `group create\|list\|show\|remove` |
| `--collection NAME` | `--group NAME` |
| `bookmark rm` | `bookmark remove` |
| `guide` | the skill file |
| `guide install [--project]` | `agent skill install [--project]` |
| `audit [--limit N]` | `audit list [--limit N]` |
| `completion` | removed |

New:

- `rename` for every channel, post, credential, group and bookmark, everywhere it is named; `edit` for bookmarks and groups.
- Groups hold posts and channels: `--to @GROUP` publishes to the channels of a group.
- `post show` says where a post has gone, with the live links, and what is still scheduled. A post sent now is kept as a done scheduled item.
- `post publish` to several channels exits 0 only when every one succeeded; a partial result exits 5 and says which are done.
- `schedule edit` moves a pending item, `schedule stop` stops the running scheduler, and one scheduler runs per data folder. Before each round the scheduler tests the credential of every channel with a due item.
- `channel PROVIDER info` reads the account and its limits from the network. `test` tests every channel, or those named, of a group, or a pattern. `status` says whether the scheduler runs, what is next and what failed.
- `config get|set|show`: `audit` (a safety setting), `schedule.horizon-days` (how far `--next-slot` looks, now 30 days by default, was 60) and `output`.
- `audit check` checks the audit chain; `audit export` saves the log as JSON lines.
- `agent skill install --agent claude-code|codex|cursor|gemini-cli` and `agent skill uninstall`.
- An AI agent can no longer add a credential or a networked channel, change where a channel sends, rename or remove a channel, publish to or move an item of a protected channel, or change a safety setting: it gets `NEEDS_PERSON` (exit 6) with the command for a person to run, and `--yes` from an agent does not count.

Not in this release, each waiting for its own step: `update`, `export`, `import`, `config vault keychain` and `config vault passphrase`, a Bluesky server other than bsky.social, Mastodon posts held by the Mastodon server, and `agent mcp start|stop` ([docs/plan.md](docs/plan.md)).

Rollback: install v0.3.0 with `KONGKOW_VERSION=v0.3.0`, then put `~/.kongkow/backup-before-v0-4-0/store.db` in place of `store.db`. Every change made since the update is lost.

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
