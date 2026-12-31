# Command structure v1 (spec)

Status: built in v0.4.0, with the departures of section 15.
Issue: [#19](https://github.com/sgnd/kongkow/issues/19).

This spec holds the grammar and the verbs; [command-standard.md](command-standard.md)
holds the rules for names and text output. Wider rules stay in
[principles.md](principles.md); words stay in [message-style.md](message-style.md).

The structure follows the command structure of
[komando](https://github.com/sgnd/komando) (its designs v2.7 and v2.8), so
a person or an agent who knows one tool can guess the other.

## 1. Grammar

| Kind of thing | Form | Example |
|---|---|---|
| What you connect | `kongkow TYPE PROVIDER VERB NAME` | `kongkow channel telegram add tg --chat 123 --credential tg-bot` |
| kongkow's own | `kongkow NOUN VERB [NAME]` | `kongkow post publish hello --to tg` |
| Built-in and cross-type | `kongkow VERB` | `kongkow list`, `kongkow test tg`, `kongkow status`, `kongkow comments` |

Rules:

- There is one type: `channel`. A provider is one network or sink.
- A provider holds only the verbs it supports.
- What you do to a thing sits under the word for that thing. The top level
  holds only built-in commands and commands that span several kinds.
- No command is deeper than four words before `NAME`.
- A name is 1 to 64 characters of `a-z`, `0-9`, `-` and `_`, starting with a
  letter or digit. Names are unique per noun; a channel name is unique across
  all providers, so `--to tg` never needs the provider.
- `@NAME` means a group wherever a name is accepted for a channel or a post.

## 2. The tree

```
kongkow
  list  test  config  update  version  schema          built-in
  channel
    telegram | mastodon | bluesky | threads | linkedin | file   what you connect
      add  list  show  test  edit  rename  remove  info
      feed  messages  reply                            mastodon and bluesky only
  post        create  edit  list  show  rename  remove  publish
  schedule    list  show  edit  remove  start  stop
  credential  list
    token | password    add  edit  list  show  rename  remove
  group       create  edit  list  show  rename  remove
  bookmark    add  edit  list  show  rename  remove
  source      add  list  show  pull  remove
  status  comments  export  import                      cross-type
  agent
    skill   install  uninstall
    mcp     start  stop
  audit       list  check  export
  doctor
```

`channel file` has no `info`: a folder has no account to describe.
`feed` is only where the network has a home timeline the channel's login
can read: `mastodon` and `bluesky` ([read-feed.md](read-feed.md) says why
not `telegram`). `messages` and `reply` are only where the channel's
login can list its direct conversations: `mastodon` and `bluesky`
([direct-messages.md](direct-messages.md) says why not `telegram`).

Planned providers, not in v0.4.0: `threads`, `x`, `linkedin`. Each arrives
as a new provider with the same eight verbs and its own typed flags.

Also not in v0.4.0: `agent mcp start` and `agent mcp stop`. They keep their
place in the tree and ship with the roadmap step "Agents over MCP"
([plan.md](../plan.md)).

Not in the CLI, by design: sync, the hosted scheduler, approval from a
phone, teams, accounts and billing. They belong to the paid apps and cloud.

## 3. Verbs

The list is closed. Each verb has one meaning everywhere. The meanings are
komando's; kongkow adds only `publish`.

| Verb | The one meaning | Where |
|---|---|---|
| `add` | put a thing that exists elsewhere into kongkow | channel, credential, bookmark, source |
| `create` | make a new thing | post, group |
| `list` | list the things of the level you are at | top, every provider, every noun |
| `show` | everything about one thing | every provider, every noun |
| `edit` | change some fields of a thing | every provider, every noun |
| `rename` | rename a thing and every reference to it | every provider, every noun |
| `remove` | kongkow forgets a thing | every provider, every noun |
| `test` | check that something answers and lets kongkow in; change nothing | top, every provider |
| `info` | a summary read from the other side | channel providers with an account |
| `feed` | the newest posts of the account's home timeline, read only | mastodon, bluesky |
| `messages` | the account's direct conversations, or the messages of one, read only | mastodon, bluesky |
| `reply` | answer a direct message, or a comment under an own post | mastodon, bluesky |
| `comments` | the comments and replies on the account's own recent posts, read only | top |
| `publish` | send a post to channels, now or at a time | post |
| `start` / `stop` | make something run / stop running | schedule, agent mcp |
| `status` | the state of what runs | top |
| `check` | compare with a stored value; change nothing | audit |
| `pull` | read a source now and turn its new items into posts | source |
| `install` / `uninstall` | put the skill into an agent / take it out | agent skill |
| `get` / `set` | read / write one setting | config |
| `import` / `export` | load / save kongkow's own list | top, audit (export only) |
| `update` | install a newer kongkow | top |

Plain synonyms people type are accepted and not documented as names:
`ls` (list), `rm` (remove), `mv` (rename).

Pairs: add/remove, create/remove, start/stop, install/uninstall, get/set,
import/export. kongkow has no `delete`: nothing it removes lives on another
system. Removing a post never touches what is already live on a network.

## 4. Global flags

| Flag | Meaning |
|---|---|
| `-o json\|text` | output format; text at a terminal, json when piped |
| `--pretty` | indent JSON |
| `--dry-run` | show what would change or be sent, write and send nothing |
| `--yes` | a person confirmed an action that needs one |

Every command takes `--yes`, and `schema` lists it under `global_flags`.
The help, and the flags of a command in `schema`, show it only on the
commands that can need it: `post publish`, `channel P edit`, `rename`,
`remove` and `reply`, `schedule edit`, `remove` and `retry`, `source add`
and `config set`.

`kongkow --version` is `kongkow version`, the same output. It is the
root's own flag, not a global one.

`--reveal` is gone: no command shows a credential value.
There is still no `--json`, `--quiet` or TUI.

## 5. Commands

Every command prints one envelope (section 7). "Person only" is defined in
section 6. Times are RFC 3339 or `YYYY-MM-DD HH:MM` in local time.

### 5.1 Built-in

| Command | Arguments and flags | Does |
|---|---|---|
| `list` | `[--tags A,B]` | Names and one line each of every channel, post, group, bookmark, source and credential. Credential values never. |
| `test` | `[NAME\|@GROUP\|PATTERN ...]`, none means every channel | Runs each channel's `test`. Exit 0 only when all pass; the data lists each result. |
| `config get` | `KEY` | Prints one setting. |
| `config set` | `KEY VALUE` | Changes one setting. A safety setting is person only. |
| `config show` | | Every setting, its default, and where the files are. |
| `config vault keychain` | `--on\|--off` | Keeps the vault's key in the OS keychain instead of a file. Person only. |
| `config vault passphrase` | | Makes a new passphrase (256 bits, shown once as words) and seals everything again. The person never chooses it. Person only. |
| `update` | `[--version vX.Y.Z]` | Installs the newest release, checked against its published checksum. An older version needs `--yes`. |
| `version` | | Version, contract number and home folder. |
| `schema` | | Every command with its flags and data fields, every error code and exit code, machine-readable. The skill, the docs and the tree page are checked against it. |

Settings in v0.4.0:

| Key | Default | Meaning |
|---|---|---|
| `audit` | `true` | Write the audit log. Safety setting. |
| `schedule.horizon-days` | `30` | How far ahead `--next-slot` looks for a free slot. |
| `output` | unset | Default for `-o`. |

### 5.2 channel

Shared flags of `add` and `edit`, on every provider:

| Flag | Meaning |
|---|---|
| `--slots HH:MM,HH:MM` | Daily post times, local, used by `--next-slot`. Empty clears them. |
| `--protected[=false]` | Edits, removal, publishing and replies need a person. |
| `--signature TEXT` | Added to the end of every post published on the channel, after an empty line, and counted in its length check. Empty clears it. Not added to a direct message `reply`. [channel-signature.md](channel-signature.md). |
| `--notes TEXT` | Free text. |
| `--tags A,B` | Tags. |

Provider flags of `add` (all also accepted by `edit`):

| Provider | Flags | Credential kind |
|---|---|---|
| `telegram` | `--chat ID` (required), `--credential NAME` (required) | `token`: the bot token |
| `mastodon` | `--server URL` (required, https), `--credential NAME` (required) | `token`: an access token |
| `bluesky` | `--credential NAME` (required), `--server URL` (default `https://bsky.social`) | `password`: the handle as user, an app password as value |
| `threads` | `--credential NAME` (required), `--media-base URL` (https folder the images are fetched from; needed only for posts with images) | `token`: a long-lived Threads user token. [threads-channel.md](threads-channel.md) |
| `linkedin` | `--credential NAME` (required), `--visibility public\|connections` (who sees each post; `public` when absent) | `token`: a LinkedIn member token from the Developer Portal's Token Generator. `add` reads the member ID once and keeps it as `member`. [linkedin-member-channel.md](linkedin-member-channel.md) |
| `facebook` | `--credential NAME` (required) | `token`: a Facebook Page token, got with `credential token add --exchange --page PAGE_ID`. `add` reads the Page's ID and name once and keeps them as `page`. [facebook-page-channel.md](facebook-page-channel.md) |
| `instagram` | `--credential NAME`, `--media-base URL` (both required) | `token`: an Instagram user token generated in Meta's App Dashboard. `add` reads the account's IG ID and user name once and keeps them as `account`. Images are fetched from `--media-base`, JPEG only. [instagram-channel.md](instagram-channel.md) |
| `file` | `--dir PATH` (required) | none |

There is no `--target`, `--kind` or `--secret-ref`.

| Command | Does |
|---|---|
| `channel P add NAME <flags>` | Saves the channel. Checks the flags; does not call the network (`test` does). Fails with `EXISTS` when any channel has the name, `CREDENTIAL_NOT_FOUND` or `CREDENTIAL_KIND` when the credential is missing or of the wrong kind. |
| `channel P list` | The channels of provider P. |
| `channel P show NAME` | Every saved field. The credential is shown by name. |
| `channel P test NAME` | Calls the network's own "who am I" request; for `file`, checks the folder exists and is writable. Publishes nothing. |
| `channel P edit NAME <flags>` | Changes the given fields. Changing where posts go (`--chat`, `--server`, `--dir`, `--media-base`), `--visibility` or `--credential` is person only, for every channel. |
| `channel P rename NAME NEW` | Renames it in every scheduled item and group. |
| `channel P remove NAME` | Forgets the channel. Pending scheduled items for it are cancelled and named in the output. The account is not touched. |
| `channel P info NAME` | From the network: account name, text limit, image count and size limits. Read only. |
| `channel P feed NAME` | `[--limit N] [--cursor CURSOR]`: one page of the home timeline as plain text, newest first, with `next_cursor` for older posts. Mastodon and Bluesky; on Facebook the Page's feed, each post with `by_page`; on Instagram the account's own media, each post with `media_type`. Read only. [read-feed.md](read-feed.md). |
| `channel P messages NAME` | `[--conversation ID] [--limit N] [--cursor CURSOR]`: the direct conversations, newest first, each with its last message; with `--conversation`, the messages of one. Mastodon, Bluesky, Facebook (Messenger, the newest 20 messages) and Instagram (the newest 20 messages). Read only. [direct-messages.md](direct-messages.md). |
| `channel P reply NAME` | `--conversation ID --text TEXT`: sends a direct message into the conversation. Mastodon, Bluesky, Facebook and Instagram (within 24 hours of the person's last message, else `REPLY_WINDOW_CLOSED`; Instagram: at most 1000 bytes). A protected channel needs a person's `--yes`; an agent is refused there, as for `post publish`. [direct-messages.md](direct-messages.md). `--comment ID --text TEXT` instead of `--conversation`: answers the comment `ID` from `comments`, only when it hangs under a post of the channel's own account (read on every run before any write; on Bluesky the parent chain must end at an own post with no `reply` field). Mastodon and Bluesky; the reply mentions the comment's author on Mastodon and takes its visibility. A reply whose answer was lost is checked first and not sent a second time (this covers a lost answer only: the same command after a reply went out sends again); `CONFIRM_REQUIRED` when Kongkow cannot tell, then a person's `--resume` (with `--yes` when the check still cannot tell). Prints `channel`, `comment`, `id`, `url`, `status` (`sent` or `already_sent`). Threads, Facebook and Instagram wait for a later build and the comment permission (`USAGE`). [comments.md](comments.md). |

### 5.3 post

| Command | Arguments and flags | Does |
|---|---|---|
| `post create NAME` | `--title T`, `--body TEXT` or `--body-file FILE` (`-` reads stdin), `--media A,B` (up to 4 images: JPEG, PNG, GIF or WebP by their content, else `USAGE`), `--alt TEXT` once per image in order, `--tags A,B`, `--group NAME` | Saves a new post. |
| `post edit NAME` | the same flags; an empty value clears a field. `--for CHANNEL` with `--body` or `--body-file`, `--media`, `--alt` or `--no-media` (not `--title`, `--tags`, `--group`): the text or the images and alt texts sent to that channel instead of the post's, in one write; an empty text or `--media ''` clears them; `--alt` alone needs the channel's own set; `--no-media` (only with `--for`, not with `--media` or `--alt`) sends that channel no images | Changes the post. [text-per-channel.md](text-per-channel.md), [media-per-channel.md](media-per-channel.md). |
| `post list` | `--group NAME`, `--tags A,B` | Lists posts. |
| `post show NAME` | | The post, its text per channel (`variants`), its images per channel (`media_variants`: channel name to `{media, alt}`), where it has gone (channel, time, link to the live post), what is still scheduled, and each thread chain with its parts (`chains`: per part its state, link and error). |
| `post rename NAME NEW` | | Renames it in every scheduled item and group. |
| `post remove NAME` | | Forgets the post. Fails with `POST_SCHEDULED` while a scheduled item is pending. Live posts on networks stay. |
| `post publish NAME` | `--to NAME,NAME\|@GROUP` (required), one of: nothing (now), `--at TIME`, `--next-slot`; `--no-signature`, `--no-card`; `--thread` with `--no-counter`, `--break TEXT`; or `--resume` alone | See below. |

`post publish`:

- Each channel is checked before anything is sent: text length, media
  count and type, alt text. One failing channel stops the whole command and
  nothing is sent (`POST_TOO_LONG`, `MEDIA_NOT_ALLOWED`, on `threads`
  `TOO_MANY_LINKS` and `QUOTA_REACHED`, on `linkedin` `QUOTA_REACHED`, and
  on `instagram` `QUOTA_REACHED` and `MEDIA_NOT_ALLOWED` for a post with
  no image).
- Without a time flag it sends now, one channel after another. The result
  lists per channel: `ok`, the link to the live post, or the error. Exit 0
  only when every channel succeeded; a partial result exits 5 and says which
  channels are done, so a retry can name only the rest.
- `--at TIME` creates one scheduled item per channel. A time in the past is
  a usage error.
- `--next-slot` creates one scheduled item per channel at that channel's
  next free slot. `NO_SLOTS` when a channel has none; `QUEUE_FULL` when no
  slot is free inside `schedule.horizon-days`.
- `--at` and `--next-slot` exclude each other.
- `--dry-run` runs each channel's own test, as `channel PROVIDER test`
  does, and sends nothing. A channel that fails it is a row with status
  `failed`, `error` and `code`, never `would_publish`; the dry run exits
  as the publish would. Every provider has a test.
- `--body` and `--body-file` exclude each other (`post create`, `post edit`).
- `channel file add|edit` refuses a folder that cannot be made
  (`FOLDER_UNUSABLE`); a publish to such a folder says the same.
- A channel with its own text (`post edit NAME --for CHANNEL`) gets that
  text instead of the body; the length check counts each channel's text.
- A channel with its own images (`post edit NAME --for CHANNEL --media`)
  gets that set and its alt texts instead of the post's; the media check
  runs on the set each channel gets, and `MEDIA_NOT_ALLOWED` names the
  channel. A dry run says per channel which images it would send
  (`media`, `media_from`: `channel` or `post`). The scheduler and
  `schedule retry` check the images again before a send.
- Each channel's `--signature` goes at the end of the post, and the length
  check counts it. When the signature is what pushes a post over,
  `POST_TOO_LONG` names it. `--no-signature` sends the post without it; a
  scheduled item keeps that choice.
- On `bluesky`, a post with an https link and no images gets a link card
  (`app.bsky.embed.external`) with the page's Open Graph title,
  description and image. `--no-card` sends it without one; a scheduled
  item keeps that choice (`no_card`). A card that cannot be built never
  stops the post: it is sent without the card, and the result has a
  `warning`. The fetch rules are in `bluesky-link-card.md`.
- `--thread` (on `bluesky`, `mastodon` and `threads` only; any other
  channel is `USAGE` before anything is sent) sends a post longer than one
  part as a reply chain: part 1 as a post, each later part as a reply to
  the one before. Kongkow cuts at paragraph ends, then sentence ends, then
  spaces, never inside a link, a mention or a hashtag, and adds " 1/4" to
  each part (`--no-counter` leaves it out). `--break TEXT` (1 to 32
  characters, one line) cuts only at the lines equal to TEXT. Every part
  is checked (`POST_TOO_LONG` names the part; at most 25 parts; on
  `threads` `TOO_MANY_LINKS` per part and the reply quota). Images and the
  link card go on part 1, the signature at the end of the last part. A
  text that fits goes as one post. A part that fails stops the chain; the
  item is `failed` and `post show` lists the parts (`sent`, `failed`,
  `unknown`, `not_sent`). A scheduled item keeps `thread`, `no_counter`
  and `break`; the scheduler never resumes a chain. Without `--thread` a
  long post is `POST_TOO_LONG` as before, its hint naming `--thread`.
  [thread-chains.md](thread-chains.md).
- `--resume` (a person only: an agent gets `NEEDS_PERSON`) goes on with
  the stopped chain of the post on one channel from its first part not
  sent. `CONFIRM_REQUIRED` when the post or the signature changed since the
  chain started, or when a part whose answer was lost cannot be sent again
  without risk of a second copy (`--yes` after a person looked).
  `--resume` also works on a single post whose send is `unknown`: it
  checks whether the post is live first, and sends only when it is
  proven absent, or with a person's `--yes`.
- A send whose answer was lost is never posted twice
  ([idempotent-publish.md](idempotent-publish.md)). Each send keeps its
  handle on its part before it goes out. A plain `post publish` of the
  same post to the same channel within 24 hours checks first: a post
  found live ends the earlier item `done` and nothing is sent (the row's
  `check` is `found`); a handle that proves it absent sends it again with
  the same handle; anything else is `CONFIRM_REQUIRED` for a person's
  `--resume`. `post show` lists such sends under `lost_sends` with the
  check's outcome.
- `--dry-run` runs every check and prints what would be sent or scheduled,
  with the text each channel would get (`text`), signature included, and
  in `detail` the link a Bluesky card would be fetched for. A dry run
  fetches no card. On `threads` a dry run reads the quota and checks each
  image URL against its file, and makes no container.
- On `threads`, text counts an ASCII character 1 and every other character
  its UTF-8 bytes, 500 in all; at most 5 unique links; JPEG or PNG images
  of at most 8 MiB, fetched by Meta from the channel's `--media-base`,
  which Kongkow checks serves the same bytes first. `--at` and
  `--next-slot` read the channel's rolling 24-hour quota and count its
  pending items in that window. A failed send keeps the container as its
  part's `ref`, and a resend of the same post within 24 hours of the
  container's creation publishes it instead of making a new one.
  [threads-channel.md](threads-channel.md).
- On `linkedin`, text counts UTF-16 units, 3,000 in all, before Kongkow
  escapes LinkedIn's reserved characters (a `#` that starts a word stays a
  hashtag; `@` is always escaped); JPEG, PNG or GIF images of at most
  10 MiB and fewer than 36,152,320 pixels, uploaded; alt text up to 4,086
  characters. Kongkow counts its calls per credential and UTC day: a post
  costs 1 call plus 2 per image, and one that would pass 150, with the
  pending items due that UTC day on every channel with the same
  credential, is `QUOTA_REACHED`. A post call that gets no answer in time
  is `TIMEOUT`; LinkedIn gives no read of a member's posts, so Kongkow
  sends it again only after a person's `--resume --yes`. A dry run makes no
  call. [linkedin-member-channel.md](linkedin-member-channel.md).
- A `--protected` channel in `--to` makes the command person only.
- On `mastodon`, a scheduled item is handed to the server's own scheduler
  when the server supports it, so it goes out with this computer off. The
  item says which side holds it (`held_by`: `local` or `server`).

### 5.4 schedule

A scheduled item is one post going to one channel at one time. Its ID is
printed by `post publish`.

| Command | Arguments and flags | Does |
|---|---|---|
| `schedule list` | `--status pending\|running\|waiting\|done\|failed\|cancelled`, `--channel NAME`, `--post NAME` | Lists scheduled items, soonest first. |
| `schedule show ID` | | Post, channel, time, status, result and the link to the live post. |
| `schedule edit ID` | `--at TIME` or `--next-slot` | Moves a pending item. `SCHEDULE_NOT_PENDING` otherwise. |
| `schedule remove ID` | | Cancels a pending, waiting or stuck item. A done item stays in the list as history. |
| `schedule retry ID` | | Sends a `waiting` item again once its `wait_until` has passed, through the same send as the scheduler ([retry-waiting.md](retry-waiting.md)). Too early is `QUOTA_REACHED` with the time; a post changed since is `CONFIRM_REQUIRED`; a send whose answer was lost is `CONFIRM_REQUIRED` (a person runs `post publish --resume`); any other state is `SCHEDULE_NOT_PENDING`. An item that failed after 5 slow-downs in a row is sent again by a person only, with 5 more tries. |
| `schedule start` | `--every DURATION` (default `1m`, at least `10s`), `--once` | Runs the scheduler in the foreground: sends what is due, then waits. `--once` does one round and exits, for cron or launchd. Only one scheduler runs per home folder (`SCHEDULER_RUNNING`). A failure writes a notice and the item becomes `failed`; a failure is never retried; a slow-down waits and is sent at its time. |
| `schedule stop` | | Tells the running scheduler to finish its round and exit. |

Before each round the scheduler tests the credential of every channel that
has a due item, and reports a bad one without sending. A network that asks
to slow down (HTTP 429, `Retry-After`, Telegram's `retry_after`, Meta's
throttle codes) leaves the item `waiting` with `wait_until`; each round
first sends the waiting items whose time has passed, at most one per
channel and per credential, and sends no due item to a channel, or to a
channel with the same credential, while one of its items waits.
Each round first reads the sources that are due (section 5.10) and
schedules their new items for that round.

### 5.5 credential

A credential is what a channel logs in with. Its value is sealed in the
vault, is never printed, and never appears in arguments. It is referred to
by name (`--credential NAME`); in files and JSON the reference is
`credential:NAME`.

| Kind | Holds | Used by |
|---|---|---|
| `token` | one value | telegram, mastodon, threads, linkedin, facebook, instagram |
| `password` | a user name and a value | bluesky |

| Command | Arguments and flags | Does |
|---|---|---|
| `credential KIND add NAME` | `token`: `--provider telegram\|mastodon\|threads\|linkedin\|facebook\|instagram`, `--server URL` (mastodon), `--exchange` (threads, facebook), `--page PAGE_ID` (facebook, required); `password` only: `--user NAME` (required) | Reads the value hidden at a terminal, or from stdin when piped. With `--exchange` it reads a short-lived Threads token and the app secret (two lines on stdin), swaps them for a long-lived token and stores only that; the secret is never stored. For facebook, `--exchange --page PAGE_ID` reads a short-lived user token, the app ID and the app secret (three lines on stdin), and stores only that Page's token. A LinkedIn token is kept with an expiry 60 days after it was added; an Instagram token too, and Kongkow refreshes it when it is at least a day old with fewer than 30 days left. Person only. |
| `credential KIND edit NAME` | the same flags as `add` | Replaces the value the same way. Every channel using it follows. Person only. |
| `credential KIND list` | | Names, kind, when each changed, and the channels that use it. |
| `credential list` | | The same for every kind. |
| `credential KIND show NAME` | | The same for one. No value, no part of it. |
| `credential KIND rename NAME NEW` | | Renames it in every channel. |
| `credential KIND remove NAME` | | Forgets it. `CREDENTIAL_IN_USE` while a channel uses it. |

There is no `--value` flag and no way to read a value back. Kinds `key`
and `certificate`, `credential run` and `credential store` exist in komando
and not here; they are added when a provider needs one.

### 5.6 group

A group holds posts and channels. A group of posts is what a collection
was. A group of channels lets `--to @launch` publish to all of them.

| Command | Arguments and flags | Does |
|---|---|---|
| `group create NAME` | `--title T`, `--notes TEXT`, `--tags A,B` | Makes an empty group. |
| `group edit NAME` | `--add NAME,NAME`, `--remove NAME,NAME`, `--title`, `--notes`, `--tags` | Changes members and fields. A member is a post or a channel; when one name is both, write `post:NAME` or `channel:NAME`. |
| `group list` | | Groups with their member counts. |
| `group show NAME` | | The group and its members, by kind. |
| `group rename NAME NEW` | | Renames it everywhere. |
| `group remove NAME` | | Forgets the group. Its posts and channels stay. |

`--to @GROUP` uses only the channels of the group. A group with no channel
is a usage error there. A `--protected` channel in the group makes the
publish person only.

### 5.7 bookmark

| Command | Arguments and flags | Does |
|---|---|---|
| `bookmark add NAME` | `--url URL` (required), `--title T`, `--notes TEXT`, `--tags A,B` | Saves a link. |
| `bookmark edit NAME` | the same flags | Changes it. |
| `bookmark list` | `--tags A,B` | Lists bookmarks. |
| `bookmark show NAME` | | One bookmark. |
| `bookmark rename NAME NEW` | | Renames it. |
| `bookmark remove NAME` | | Forgets it. |

### 5.8 Cross-type

| Command | Arguments and flags | Does |
|---|---|---|
| `status` | | Whether the scheduler runs and when its last round was, the next due items, failed items not yet looked at. From the step "Agents over MCP" on, also whether the MCP server runs. It only shows. |
| `comments` | `[--from CHANNEL,CHANNEL\|@GROUP] [--since 7d] [--posts N] [--limit N]`, or `--from CHANNEL --post ID [--limit N] [--cursor ID]` | The comments and replies on the account's own recent posts (1h to 30d back, 1 to 20 posts per channel, at most 100 per post, 1 to 200 shown), newest first across channels, each with its post (`name` when Kongkow sent it), `parent`, `mine`; `skipped[]` names a channel left out with its reason and `wait_until`; `untrusted: true`. Mastodon and Bluesky; Threads, Facebook and Instagram are listed in `skipped[]` until a later build; a named LinkedIn, Telegram or folder channel is `USAGE`. Read only. [comments.md](comments.md). |
| `export` | `--file PATH` (required) | Saves channels, credentials, posts, groups, bookmarks, scheduled items and settings to one file, sealed with a generated 256-bit key that is shown once. Person only. |
| `import` | `--file PATH` (required) | Loads a file made by `export`; asks for its key hidden. Refuses when a name already exists, unless `--yes`. Person only. |

### 5.9 agent, audit, doctor

| Command | Arguments and flags | Does |
|---|---|---|
| `agent skill install` | `--agent claude-code\|codex\|cursor\|gemini-cli\|factory\|cline\|kiro\|all` (default `all`), `--project` | Writes the skill for the agent. `all` leaves out Cline and Kiro where their own folder (`.cline`, `.kiro`) is not there or, with `--project`, is or holds a link, and lists them under `skipped`. An agent may run it with `--project` or `--dry-run`; the home-wide install is person only. |
| `agent skill uninstall` | the same flags | Removes what `install` wrote, and nothing else. With `--project` it lists Cline or Kiro under `skipped` when a link is in the way. |
| `agent mcp start` | | Ships after v0.4.0, with the roadmap step "Agents over MCP" ([plan.md](../plan.md)). Starts the local MCP server on stdio. It exposes the commands of this spec, never a credential value, and applies the same person-only rules. |
| `agent mcp stop` | | Ships with `agent mcp start`. Stops a running MCP server. |
| `audit list` | `--limit N` (default 20, 0 is all), `--since TIME` | Newest entries: who, what command, on what, the result. |
| `audit check` | | Checks the audit chain was not changed. Exit 1 with the first bad entry when it was. |
| `audit export` | `--file PATH`, `--since TIME` | Saves the audit log as JSON lines. Person only. |
| `doctor` | `--offline` | Checks the setup, the store, the vault, and the credential of every channel with a pending item. `--offline` skips the network. |

The text that tells an agent how to use kongkow lives in the skill file
that `agent skill install` writes. There is no `guide` command.

### 5.10 source

A source is an RSS 2.0 or Atom feed whose new items become posts.
[posts-from-feed.md](posts-from-feed.md) holds the rules.

| Command | Arguments and flags | Does |
|---|---|---|
| `source add NAME` | `--url URL` (required, https), `--to CHANNEL,CHANNEL` (required, channel names), `--no-publish`, `--every DURATION` (default `1h`, at least `15m`), `--notes TEXT` | Saves the source. Fetches nothing. A protected channel in `--to` needs a person's `--yes`; an agent is refused. |
| `source list` | | Lists sources: feed, channels, last read, last error. |
| `source show NAME` | | Every field, the count of items seen and of posts made, the last read and its error. |
| `source pull NAME` | | Reads the feed now (at most once in 15 minutes, `SOURCE_TOO_SOON`) and turns each new item into a post, scheduled now to each channel. The first read takes the items there are and posts none. `--dry-run` reads the feed and shows the posts, and changes nothing. |
| `source remove NAME` | | Forgets the source. The posts it made stay. |

`source edit` and `source rename` are not built: remove the source and add
it again. That reads the feed once more as a first read, so it posts
nothing.

## 6. Person only

An agent is a process with one of the agent variables set
(`KONGKOW_AGENT`, `CLAUDECODE`, `CODEX_THREAD_ID`, `CURSOR_AGENT`,
`GEMINI_CLI`), whatever its value. kongkow never
asks an agent anything. A person-only command run by an agent fails with
`NEEDS_PERSON` (exit 6) and a hint that names the exact command for the
person to run. `--yes` from an agent does not change that.

The table is the rule. A test walks every command path of `schema` and
fails when a path has no row here.

| Command path | Agent | Person |
|---|---|---|
| every `list`, `show`, `info`, `feed`, `test`, `status`, `comments`, `doctor`, `version`, `schema`, `config get`, `config show`, `audit list`, `audit check` | allowed | allowed |
| `post create`, `post edit`, `post rename`, `post remove` | allowed | allowed |
| `group *`, `bookmark *` | allowed | allowed |
| `post publish` to channels that are not protected | allowed | allowed |
| `post publish` with a protected channel | refused | `--yes` |
| `channel P reply` (also `--comment`) to a channel that is not protected | allowed | allowed |
| `channel P reply` (also `--comment`) with a protected channel | refused | `--yes` |
| `channel P reply --comment --resume` | refused | allowed |
| `schedule edit`, `schedule remove` | allowed, unless the channel is protected | allowed; protected needs `--yes` |
| `schedule retry` to a channel that is not protected | allowed | allowed |
| `schedule retry` with a protected channel | refused | `--yes` (the `approved` digest must still match) |
| `schedule retry` on a failed item after 5 slow-downs in a row | refused | allowed |
| `schedule start`, `schedule stop` | allowed | allowed |
| `channel P add` with `--credential` (telegram, mastodon, bluesky) | refused | allowed |
| `channel file add` | allowed | allowed |
| `channel P edit`: `--slots`, `--notes`, `--tags` | allowed, unless the channel is protected | allowed; protected needs `--yes` |
| `channel P edit`: `--chat`, `--server`, `--dir`, `--media-base`, `--visibility`, `--credential`, `--protected` | refused | `--yes` |
| `channel P rename`, `channel P remove` | refused | `--yes` when protected |
| `credential KIND add`, `edit`, `rename`, `remove` | refused | allowed |
| `config set` of a safety setting, `config vault *` | refused | `--yes` |
| `config set` of any other setting | allowed | allowed |
| `export`, `import`, `audit export` | refused | allowed |
| `update` | refused | allowed |
| `agent skill install`, `uninstall` with `--project` or `--dry-run` | allowed | allowed |
| `agent skill install`, `uninstall` home-wide | refused | allowed |
| `agent mcp start`, `agent mcp stop` | allowed | allowed |
| `source add` with no protected channel in `--to` | allowed | allowed |
| `source add` with a protected channel in `--to` | refused | `--yes` |
| `source list`, `show`, `pull`, `remove` | allowed | allowed |

Why `channel P add` with a credential and the target flags are person only: a channel pairs
a stored credential with a place to send it. An agent that could choose the
place could send a stored token to a host of its choosing.

## 7. Output

One JSON envelope per command, as today: `ok`, `command`, `data`, `error`,
`meta`. `command` is the full path with spaces, such as
`channel telegram add`.

This release is **contract 2**: fields were renamed. Inside contract 2,
fields may be added and are never renamed or removed.

| Contract 1 | Contract 2 |
|---|---|
| `dest`, `dests` | `channel`, `channels` |
| `kind` | `provider` |
| `target` | `chat` (telegram), `server` (mastodon, bluesky), `dir` (file) |
| `secret_ref` (`secret:NAME`) | `credential` (`credential:NAME`) |
| `collection`, `collections` | `group`, `groups` |
| `jobs`, a job | `schedule`, a scheduled item |

Records in `data`:

| Record | Fields |
|---|---|
| channel | `name`, `provider`, the provider's own field (`chat`, `server`, `dir`, `media_base` or `visibility`), `member` (linkedin), `credential`, `protected`, `slots`, `tags`, `notes`, `created_at`, `updated_at` |
| post | `name`, `title`, `body`, `media`, `alt`, `variants`, `media_variants` (channel name to `media`, `alt`; an empty one sends no images), `groups`, `tags`, `notes`, `created_at`, `updated_at`; in `show` also `published` (list of `channel`, `at`, `url`) and `scheduled` (list of item IDs) |
| scheduled item | `id`, `post`, `channel`, `at`, `status` (`pending`, `running`, `waiting`, `done`, `failed`, `cancelled`), `held_by` (`local`, `server`), `result`, `url`, `approved` (protected channel only: a digest of the post, its image files included, that a person said yes to), `parts` (each send: one for a single post, with `n`, `status`, `remote_id`, `url`, its handle `rkey`, `key`, `path` or `ref`, `sent_digest`, `tried_at`, `first_tried_at`, `handle_at`, `checked_at`, `check`, `wait_until`, `waits`), `created_at`, `updated_at` |
| credential | `name`, `kind`, `user` (password only), `used_by`, `created_at`, `updated_at`. Never a value. |
| group | `name`, `title`, `posts`, `channels`, `tags`, `notes`, `created_at`, `updated_at` |
| bookmark | `name`, `url`, `title`, `tags`, `notes`, `created_at`, `updated_at` |
| source | `name`, `url`, `to`, `no_publish`, `every_minutes`, `seeded`, `seen` (a count), `posted`, `more`, `last_check`, `last_error`, `notes`, `created_at`, `updated_at` |

A test fails when any output holds a contract 1 field name.

Text printed back from a network (an error body, an account name) is
cleaned before it is shown or saved: no credential value, no control
characters.

## 8. Errors and exit codes

Exit codes do not change: 0 ok, 1 error, 2 usage, 3 not found, 4 connect,
5 remote, 6 policy, 7 timeout, 8 conflict.

| Code | Exit | When | Was |
|---|---|---|---|
| `CHANNEL_NOT_FOUND` | 3 | no channel has the name | `DEST_NOT_FOUND` |
| `CREDENTIAL_NOT_FOUND` | 3 | no credential has the name | `SECRET_NOT_FOUND` |
| `CREDENTIAL_KIND` | 2 | the credential is not the kind the provider needs (also a one-hour Threads token) | new |
| `TOO_MANY_LINKS` | 2 | a post has more unique links than the channel allows | new, with `threads` |
| `QUOTA_REACHED` | 5 | the network asked to slow down, or a quota or call budget is used up for now: a publishing quota, a read or write throttled by the network (an HTTP 429 on Telegram, Mastodon and Bluesky; a Threads throttle, codes 4, 17 and 341, which was `REMOTE_REFUSED`), or Kongkow's refusal near the network's reported limit. A send it stops leaves its item `waiting`, and the JSON error carries `wait_until` | new, with `threads`, `linkedin`, `facebook` and `instagram` |
| `CREDENTIAL_IN_USE` | 8 | removing a credential a channel uses | new |
| `GROUP_NOT_FOUND` | 3 | no group has the name | `COLLECTION_NOT_FOUND` |
| `SCHEDULE_NOT_FOUND` | 3 | no scheduled item has the ID | `JOB_NOT_FOUND` |
| `SOURCE_NOT_FOUND` | 3 | no source has the name | new, with `source` |
| `SOURCE_TOO_SOON` | 8 | `source pull` less than 15 minutes after the last read | new, with `source` |
| `SCHEDULE_NOT_PENDING` | 8 | editing or removing an item that is done; sending a post or a reply that another run is sending | `JOB_NOT_PENDING` |
| `SCHEDULER_RUNNING` | 8 | a second `schedule start` in one home, or the move of a v0.3.0 store while a scheduler of either version sends | new |
| `POST_SCHEDULED` | 8 | removing a post with a pending item | new |
| `PROTECTED_CHANNEL` | 6 | a protected channel without a person's `--yes` | `PROTECTED_TARGET` |
| `NEEDS_PERSON` | 6 | a person-only command run by an agent | kept |
| `REPLY_WINDOW_CLOSED` | 6 | the network allows a reply only within a time window, and it has passed; a local policy check before any write, as `PROTECTED_CHANNEL` | new, with `facebook` and `instagram` |
| `CONNECT_FAILED` | 4 | a service gave no answer: no network, a refused connection, a name that does not resolve | new in v1.0.0 |
| `REMOTE_REFUSED` | 5 | a service answered with a refusal (an HTTP status that is not 2xx) | new in v1.0.0 |
| `TIMEOUT` | 7 | a service did not answer in time | new in v1.0.0 |
| `FOLDER_UNUSABLE` | 1 | a file channel's folder is not a folder, or cannot be made: `channel file add`, `edit`, `test` and a publish; before, `ERROR` at a publish | new in v1.2.0 |
| `VAULT_LOCKED` | 1 | a passphrase store opened without `KONGKOW_VAULT_PASS`, or with one that does not open it; before, `ERROR` or `STATE_CORRUPT` | new in v1.0.0 |
| `REVEAL_NEEDS_PERSON` | | removed with `--reveal` | removed |
| `SECRET_DESTINATION` | | removed: an agent cannot set a target any more | removed |

Unchanged: `POST_NOT_FOUND`, `BOOKMARK_NOT_FOUND`, `EXISTS`, `USAGE`,
`POST_TOO_LONG`, `MEDIA_NOT_ALLOWED`, `NO_SLOTS`, `QUEUE_FULL`,
`CONFIRM_REQUIRED`, `SAFETY_SETTING`, `STORE_NEWER`, `STORE_KEY_CHANGED`,
`STATE_CORRUPT`, `OTHER_HOME`, `WRITE_FAILED`.

Every error carries a `hint` that says what to do next. A removed command
gives a plain `USAGE` error; there is no alias and no pointer to the new
name.

## 9. Old to new

| v0.2.0 | v0.4.0 |
|---|---|
| `dest add NAME --kind K --target T --secret-ref secret:S` | `channel K add NAME <typed flags> --credential S` |
| `dest edit\|list\|show\|rm\|test` | `channel K edit\|list\|show\|remove\|test` |
| `secret set NAME [--value V]` | `credential token\|password add NAME` |
| `secret list`, `secret rm NAME` | `credential list`, `credential KIND remove NAME` |
| `secret show NAME --reveal` | removed |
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

## 10. Store migration

The store under `KONGKOW_HOME` moves from format N to N+1 in one step, the
first time a v0.4.0 command that writes is run.

| Step | Rule |
|---|---|
| 1 | Take the single-instance lock. Refuse when a scheduler is running. |
| 2 | Copy the store and the vault to `backup-before-v0-4-0/` in the home folder, mode 600. |
| 3 | Each destination becomes a channel: `kind` to `provider`; `target` to `chat`, `server` or `dir` by provider. For bluesky the old `target` (the handle) becomes the `user` of its credential. |
| 4 | Each vault secret becomes a credential of the kind its channel needs: `token` for telegram and mastodon, `password` for bluesky. A secret no destination uses becomes a `token`. `secret:NAME` becomes `credential:NAME`. Each credential keeps the host its secret is tied to (v0.3.0), and a secret tied to no host stays tied to none. |
| 5 | Each collection becomes a group; each post's `collection` becomes membership of that group. |
| 6 | Each job becomes a scheduled item with `held_by: local`; `dest` becomes `channel`. |
| 7 | Write the new format number and one audit entry that names the counts moved. |

- The migration is all or nothing: on any error the backup is put back and
  the command fails with `STATE_CORRUPT` and a hint.
- It never prints or logs a value.
- A v0.3.0 binary that opens the new store fails with `STORE_NEWER`, as it
  does today.
- `--dry-run` on any command reports that a migration would run and what it
  would move, and changes nothing.
- The backup folder is removed by the person, never by kongkow.

## 11. Cryptography

- Vault and export use 256-bit symmetric keys (AES-256-GCM today).
- A secret a person holds is generated at 256 bits and shown once: the
  vault passphrase and the export key. kongkow refuses a chosen one.
- kongkow's network calls use Go's TLS client with the hybrid key exchange
  X25519MLKEM768 offered; the networks decide whether it is used.
- Gap, recorded: the networks' own login (bot tokens, OAuth tokens, app
  passwords) has no post-quantum option. It waits on them.

## 12. Tests that must exist

| Test | Fails when |
|---|---|
| Tree | a command exists that this spec does not list, or the other way round (read from `schema`). The two `agent mcp` commands are left out until the step "Agents over MCP" ships them |
| Person-only table | a command path has no row in section 6, or an agent run of a "refused" row does anything but `NEEDS_PERSON` |
| No old names | any help text, output field, error code or doc holds `dest`, `secret`, `collection`, `guide`, `--kind`, `--target`, `--secret-ref`, `--reveal` as a command, flag or field |
| No value out | a credential value, set in a test, appears in any output, error, log, audit entry, export header or process argument |
| Publish is atomic in checks | one failing channel sends nothing to the others |
| Migration | a v0.2.0 home with each provider, a protected channel, an unused secret, a collection and jobs in every status migrates to the expected v0.4.0 home; a forced failure restores the backup byte for byte |
| Skill matches | the command list in `skills/kongkow/SKILL.md` and `AGENTS.md` equals `schema` |
| Agents can use it | ten fixed tasks (add a post, dry-run, publish to a file channel, schedule, move a scheduled item, cancel it, list what failed, read a channel's limits, find why a publish was refused, install the skill in a project) pass with two agent models and one person |

## 13. What ships in the same release

- `skills/kongkow/SKILL.md`, `AGENTS.md`, `README.md`, `docs/self-host.md`,
  `command-standard.md` and `principles.md` (core model) with the new names.
- The product site's CLI docs.
- `CHANGELOG.md`: one section "Changed, breaking" with the table of
  section 9.

## 14. Out of scope

- `post create --file` for many posts at once, and recycling a post.
- Providers `threads`, `x`, `linkedin`.
- `agent mcp start` and `agent mcp stop`: they ship with the roadmap step
  "Agents over MCP".
- `credential store` (secrets kept in an outside manager).
- Everything paid: sync, hosted scheduler, approval, teams.

## 15. As built in v0.4.0

Where this spec and the code of v0.3.0 disagreed, the code of v0.3.0 won on
security and this spec on the command tree. Each place:

| Spec | Built | Why |
|---|---|---|
| `update`, `export`, `import`, `config vault keychain`, `config vault passphrase` | not built; listed in [plan.md](../plan.md) | `update` needs the release signing key that `install.sh` checks, which is not made yet; the vault commands and the export key wait for the step "Vault: a key kongkow generates"; a keychain needs a way into the OS keychain without cgo |
| `channel bluesky --server` | not built: Bluesky channels use bsky.social | a credential goes only to the host it was added for (v0.3.0); another service changes that host, the links and the handle lookup, and waits for its own change |
| Mastodon items held by the server (`held_by: server`) | every item is `held_by: local` | the roadmap step "Posts that go out with the laptop closed" |
| `credential KIND add NAME` with `--user` only | a token takes `--provider telegram`, or `--provider mastodon --server https://INSTANCE`; a password takes `--user` and is for Bluesky | v0.3.0 ties each credential to the provider and host it is for, and sends it nowhere else |
| a failed move puts the backup back, with `STATE_CORRUPT` | the move is one write step that commits only after a read-back; a stop changes nothing; `WRITE_FAILED` when the backup cannot be written, `STATE_CORRUPT` otherwise | nothing is written in place before the commit, so there is nothing to put back |
| the move runs on the first command that writes | it runs on the first command that opens the store | no command of v0.4.0 reads the records of v0.3.0, as v0.3.0 upgraded v0.2.0 stores |
| `--dry-run` reports what the move would do | it does, and stops with `MIGRATION_PENDING` (exit 8) | the commands read only a moved store, so a dry run cannot show their result |
| the backup holds the store and the vault | `backup-before-v0-4-0/store.db`: the vault is inside the store; `store.key` is not copied | the key does not change in the move; a second copy of it would be one more place to leak it |
| a secret tied to no host takes the kind its channel needs | so, and a token when its channels need several kinds or none | |
| the handle of a Bluesky destination becomes the user of its credential | so, when the Bluesky destinations that name it agree on one handle; otherwise the password has no user, and the move and `doctor` say so | nothing is bound anew |
| error codes of section 8 | also `CREDENTIAL_NOT_FOR_HOST` (exit 6, was `SECRET_NOT_FOR_HOST`), `MIGRATION_PENDING` (exit 8), `CONFIRM_REQUIRED` for the guarded `channel edit` flags (where it sends, `--credential`, `--protected`, `--visibility`) | the refusal of v0.3.0 stays, renamed |
| a person's `channel P edit` of where it sends needs `--yes` | so; an AI agent is refused | |
| `post publish` to a protected channel: agent refused | so, also with `--yes`; in v0.3.0 an agent's `--yes` passed | |
| `list` record field `kind` | `type` | `kind` is the kind of a credential in contract 2 |
| `post` records keep their groups | the groups keep their members; `post show` and `post list` give `groups` | one place for membership |
| a post sent now has `published` in `post show` | a post sent now is kept as a done scheduled item | `post show` and `schedule list` read one history |
| `schedule.horizon-days` | default 30 (v0.3.0 looked 60 days ahead) | |
| `status`: failed items not yet looked at | failed in the last 7 days, as `doctor` | kongkow keeps no "looked at" mark |
| `audit list`: who, what, on what, the result | so; entries written by v0.3.0 keep their own words | the audit chain is not rewritten |
| `completion` | removed | the tree is this spec's |

