# Idempotent publish (design)

Status: built, released in v1.2.0.
Read against the code on main and the official API docs of each network
on 2026-12-28.
Issue: #133.

## Problem and goal

A publish call can go out and its answer never come back: the
connection drops, the client times out, the computer sleeps. The
network may have made the post or not. Kongkow today never sends such a
post again by itself: the item is `failed` with `TIMEOUT`, and the hint
tells the person to look at the account first. Thread chains go one
step further ([thread-chains.md](thread-chains.md), "A part that
fails"): the part is `unknown`, and a person's `--resume` repeats it only
where the network makes the repeat harmless.

A single post has no such path. If the person publishes again, the post
can go out twice; if they do not, it may never go out. They must look
at the account by hand every time.

Goal: a send whose answer was lost is never posted twice. After a lost
answer, a later `post publish` of the same post to the same channel, or
`--resume`, first finds out whether the post is live. It sends only when
the post is proven absent, or when the network itself makes the repeat
harmless. When neither holds, it stops with `CONFIRM_REQUIRED` and a
person decides.

This covers every channel kind: folder (`file`), Telegram, Mastodon,
Bluesky, Threads, LinkedIn, Facebook Page, Instagram, and thread chains.
It is one model shared by all of them: a single post is a chain of one
part, and the chain's per-part rules apply to it.

## What the person does

### Once: nothing new

No new credential and no new permission. Every lookup below uses a read
the channel's token already holds, or the channel has no lookup and
says so.

### The commands

```
kongkow post publish NAME --to CHANNEL               # checks an earlier lost send first
kongkow post publish NAME --to CHANNEL --resume      # a person: check, then send only if absent
kongkow post publish NAME --to CHANNEL --resume --yes  # a person: send although Kongkow cannot tell
kongkow post show NAME                               # shows unknown sends and the check's outcome
```

- `--resume` now works on any failed item whose last send is `unknown`,
  not only on a chain. For a chain it keeps its current meaning.
- A plain `post publish` of a post to a channel that holds a failed,
  `unknown` item of the same post (same digest, less than 24 hours old)
  does the check first, as it already reuses a Threads or Instagram
  container today (`reusable` in `internal/cli/post.go`).
- `--yes` with `--resume` is the person's decision that the post is not
  live. It is the only way past `CONFIRM_REQUIRED`.

### Examples of output

`kongkow post publish launch --to page` after a lost answer, when the
post is found:

```
channel  page (facebook)
check    the send at 09:00:12 had no answer; found the post on the Page
         https://www.facebook.com/123/posts/456
status   done (nothing sent again)
```

The same, when Kongkow cannot tell:

```
CONFIRM_REQUIRED: could not tell whether launch is on li (linkedin)
hint: LinkedIn gives Kongkow no read of your posts; look at your profile,
      then a person runs `kongkow post publish launch --to li --resume --yes`
      to send it, or `kongkow schedule remove ID` if it is live
```

## API calls

### The three kinds of proof

| Kind | Meaning | Who may act on it |
|---|---|---|
| Handle | Kongkow sends the post with a handle it chose and saved first; the network refuses or folds a second send with the same handle, or answers a read by that handle | A read by the handle: anyone. A repeat send with the handle: an agent or a person, never the scheduler |
| Lookup | Kongkow reads the account's own recent posts and matches the text in a time window | Found: anyone. Absent: a person only (see below) |
| None | The network offers neither | A person with `--yes` |

### Per network

| Channel | Mechanism | Window | Source |
|---|---|---|---|
| Folder (`file`) | Handle: the file path, chosen and saved before the write; the check reads that path | None (local) | `internal/dest/dest.go` `publishFile`, `writeNew` (O_EXCL) |
| Bluesky | Handle: record key `rkey` set by Kongkow on `createRecord`; check with `getRecord` by that key | None stated | [createRecord.json](https://github.com/bluesky-social/atproto/blob/main/lexicons/com/atproto/repo/createRecord.json) (`rkey`: "The Record Key"); `getRecord` in the same lexicon folder |
| Mastodon | Handle: header `Idempotency-Key` ("stored for up to 1 hour"). After 1 hour: lookup of the account's own statuses | 1 hour, then lookup | [Statuses](https://docs.joinmastodon.org/methods/statuses/); [Accounts](https://docs.joinmastodon.org/methods/accounts/) (own statuses, link not checked) |
| Threads | Handle: the container ID. `threads_publish` again with the same `creation_id` "doesn't publish it again" and "returns the ID of the existing post"; a container expires after 24 hours. After that: lookup of own threads | 24 hours, then lookup | [Troubleshooting](https://developers.facebook.com/docs/threads/troubleshooting/) |
| Instagram | Handle: the container ID; its `status_code` is `PUBLISHED` once live, `EXPIRED` after 24 hours unpublished. A repeat `media_publish` is not described, so Kongkow reads the status and never repeats the publish on a `PUBLISHED` container. Media ID then by lookup of own media | 24 hours | [Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/) |
| Facebook Page | Lookup: `GET /{page-id}/feed?fields=message,created_time,is_published,from`; the channel's token holds `pages_read_engagement` and `pages_read_user_content` already. No idempotency field on `POST /{page-id}/feed` | Lookup only | [Page feed](https://developers.facebook.com/docs/graph-api/reference/page/feed/) |
| LinkedIn (member) | None. `POST /rest/posts` has no idempotency field. Reading a member's posts (`q=author`) needs `r_member_social`, which LinkedIn marks "restricted" and "available to approved users only"; the channel holds `w_member_social` | None | [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api) |
| Telegram | None. `sendMessage` takes no client key, and the Bot API has no method to read a chat's history; updates are kept "not longer than 24 hours" and only for chats the bot receives | None | [Bot API](https://core.telegram.org/bots/api) |
| Thread chain | Each part follows its network's row above; the chain rules stay as in [thread-chains.md](thread-chains.md) | Per part | as above |

Per channel, what changes:

- **Folder.** `publishFile` picks the name from the clock today, so a
  second try picks another name. The name (stamp plus post name) is
  chosen once, saved on the part as its handle, and then written with
  O_EXCL; a resend writes to that saved path and does not search for a
  free `_2` name. The check: the file at that path exists with the same
  bytes means found; missing means absent (proof by handle). Other bytes
  at that path: `CONFIRM_REQUIRED`. Limit: "missing means absent" holds
  only while nothing else moves or deletes files in the folder; a person
  or a tool that moved the file away makes Kongkow write it again. The
  folder is resolved with `filepath.EvalSymlinks` before the check that
  the saved path lies inside it, and the write opens the file with
  O_NOFOLLOW (on Windows: refuses a reparse point at that path), so it
  never follows a symlink.
- **Bluesky.** A single post now carries an `rkey` too, made and saved
  as for a chain part. The check is `getRecord` by that key: a record
  means found (its `uri` and `cid` are kept); `RecordNotFound` means
  absent, and the send repeats with the same key. Any other answer:
  the check failed (below).
- **Mastodon.** A single post now carries an `Idempotency-Key`, a random
  value saved on the part before the send (not made from the item ID, so
  a new item that takes over an old send keeps its key). Within 1 hour of
  `HandleAt` (the first send with that key) the send repeats with the
  same key. After 1 hour: lookup. A chain part saved before this change
  has no saved key: its repeat uses the old form, the item ID plus "-"
  plus the part number, which is the key it went out with; a part
  never gets a new key while it is `unknown`. A repeat within the hour
  reads nothing first, so when it fails, by a slow-down or any other
  refusal, the first send is still open: the part stays `unknown`, and
  the item `failed`. The next send checks first, as after the first one.
- **Threads.** As today for one post (`RemoteRef`): within 24 hours the
  saved container is published again, and the answer is the existing
  post's ID. After 24 hours: lookup of the account's own threads. The
  gate of [thread-chains.md](thread-chains.md) holds for single posts
  too: until the hand check named in [threads-channel.md](threads-channel.md)
  has passed (a repeated `creation_id` returns the existing post), an
  `unknown` Threads send is published again only with a person's
  `--yes`; without it, `CONFIRM_REQUIRED`.
- **Instagram.** As today: within 24 hours the container's status is
  read first (`igSession.resume`). `FINISHED` or `IN_PROGRESS`: publish
  it. `PUBLISHED`: found, and the media ID and link come from a lookup of
  the account's own media (today this case ends in `REMOTE_REFUSED`;
  it becomes done). `EXPIRED`: lookup, then the person.
- **Facebook Page.** Lookup only.
- **LinkedIn, Telegram.** No lookup: `CONFIRM_REQUIRED` at once, with a
  hint that says where to look.

### The lookup

One function for every network that has a read, `lookup(ctx, d, want,
since)`, with a small reader per network behind it. It reads the
account's own posts newest first and stops at the first post older
than the window.

| Rule | Value |
|---|---|
| What is compared | The text Kongkow sent (`postText` as sent, saved as a digest on the part), against each post's text made plain: HTML to text for Mastodon (`plainFromHTML` in `feed.go`), as stored for the others. Blanks at the ends trimmed, line ends as "\n" |
| Author | Only posts of the channel's own account (Facebook: `from.id` is the Page; others: the own-posts read is already one account) |
| Window | From `FirstTriedAt` minus 2 minutes to `TriedAt` (the last try) plus 10 minutes, for clock skew and slow processing; so a resend never moves the start of the window past the first try |
| Settle time | A lookup earlier than 2 minutes after `TriedAt` counts no "absent", only "found" |
| Measured | The 2 minutes and 10 minutes are Kongkow's own; the builder measures them once per network on a test account before release |
| Read size | At most 3 pages of the network's maximum page size; the read must reach a post older than the window start, or it is not complete |
| Found | Exactly one post matches: the part becomes `sent` with its ID and link |
| Several match | Two or more posts match: `CONFIRM_REQUIRED` (the person may have posted the same text by hand) |
| Absent | The read is complete, past the settle time, and no post matches |

No visible marker is added to posts: a marker would change the text the
person wrote, and the networks strip or rewrite many invisible
characters. The limits that follow from matching text are listed under
"Not verified".

### The send sequence (single post and every part)

1. Before the send: save the part as `sending` with its handle (path,
   `rkey`, key, container ID once made), `TriedAt`, `FirstTriedAt` (set
   on the first try only), `HandleAt` (set when the handle is first
   used: the first send with a key or `rkey`, or the moment a container
   is created, from the `Prepared` callback, never copied from
   `TriedAt`) and the digest of the text sent. Nothing goes out that the store does not know of
   (as `PublishChain` does today).
2. Send. A clear answer: `sent` or `failed`, as today. A lost answer:
   `unknown`, item `failed`, `TIMEOUT`, as today.
3. A later `post publish` or `--resume` finds the `unknown` part and runs
   the check below before anything else.

### No resend by the HTTP transport

Go's `http.Transport` sends a request again by itself when a reused
connection drops after the request was written, if it can rewind the
body (`GetBody`) and the method is idempotent or the request carries an
`Idempotency-Key` header. A post sent that way could be made twice, and
Kongkow would not know. So every request that is not a GET or HEAD goes
out without `GetBody` (`noReplay` in `internal/dest/telegram.go`, called
by each of the four places that build a request). The transport then
returns the error; a post call reads it as a lost answer (`unknown`,
`TIMEOUT`), and only the check above decides whether to send again.

| Channel and call | Honours an idempotency key | Resend by the transport off | Test |
|---|---|---|---|
| Telegram: `sendMessage`, `sendPhoto`, every Bot API write | No ([Bot API](https://core.telegram.org/bots/api)) | Yes, `tgCall` | `TestTelegramCallSendsOnceWhenTheReusedConnectionDrops` |
| Mastodon: status (post, chain part, reply) | Yes, `Idempotency-Key` ([Statuses](https://docs.joinmastodon.org/methods/statuses/)) | Yes, `rawCall` through `headerCall` | `TestJSONCallSendsAKeyedPostOnceWhenTheReusedConnectionDrops` |
| Mastodon: media upload | Not documented: the [Media](https://docs.joinmastodon.org/methods/media/) page names no `Idempotency-Key` (read 2026-12-28), only Statuses does; none sent | Yes, `rawCall` | `TestUploadCallSendsOnceWhenTheReusedConnectionDrops` |
| Bluesky: `createRecord` (post, chain part, reply) | No key; the `rkey` is the handle ([createRecord.json](https://github.com/bluesky-social/atproto/blob/main/lexicons/com/atproto/repo/createRecord.json)) | Yes, `rawCall` through `headerCall` | `TestJSONCallSendsAKeyedPostOnceWhenTheReusedConnectionDrops` |
| Bluesky: `uploadBlob` | No | Yes, `rawCall` | `TestUploadCallSendsOnceWhenTheReusedConnectionDrops` |
| Threads: container create and publish | No key; a repeat publish of one container is not repeated ([Troubleshooting](https://developers.facebook.com/docs/threads/troubleshooting/)) | Yes, `graphDo` | `TestGraphCallSendsOnceWhenTheReusedConnectionDrops` |
| Instagram: container create and publish | No ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)) | Yes, `graphDo` | `TestGraphCallSendsOnceWhenTheReusedConnectionDrops` |
| Facebook Page: feed post, photo upload | No ([Page feed](https://developers.facebook.com/docs/graph-api/reference/page/feed/)) | Yes, `graphDo` | `TestGraphCallSendsOnceWhenTheReusedConnectionDrops` |
| LinkedIn: post, image register and upload | No ([Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)) | Yes, `linkedinDo` | `TestLinkedInCallSendsOnceWhenTheReusedConnectionDrops` |
| Folder (`file`) | Not a network call | Not needed | none |

Each test runs a stand-in server that answers one call, then reads the
next request whole and closes the connection without an answer, so that
request goes out on a reused connection. The upload test adds an `Idempotency-Key`, which the real upload never
sends, so it pins the worst case. Each test proves the server got it
once; the Graph and LinkedIn tests also prove the post ends as
`TIMEOUT`. Before this change Go resent the keyed calls (the server
got them twice); the other calls carry no key header, so the transport
did not resend them, and the tests pin that.

### The check after a lost answer

| Network has | Outcome | Next step |
|---|---|---|
| Handle, inside its window (counted from `HandleAt`) | Read by it (Bluesky, folder, Instagram status), or repeat with the same handle (Mastodon, Threads with the gate above) by an agent or a person | `sent` (found or sent), or `failed` on a refusal |
| Handle past its window, and a lookup | Lookup | as the lookup rows |
| Lookup: found | Part `sent`, item `done`, nothing sent | |
| Lookup: absent | A person's `--resume` sends it again; an agent stops with `CONFIRM_REQUIRED` | A text match can miss a post the network changed, so only a person accepts that risk |
| Lookup: several match, an own post in the window whose ID does not read, incomplete, before settle time, or the read fails | `CONFIRM_REQUIRED` | the person looks, then `--resume --yes` |
| No handle, no lookup (LinkedIn, Telegram) | `CONFIRM_REQUIRED` | the person looks, then `--resume --yes` |
| The post changed since the send | `CONFIRM_REQUIRED`, no check | the person looks, then publishes again with `--yes`; the changed post goes as a new one, and the result warns that the text sent before may be live too |

The scheduler only reads: it runs reads by handle and lookups, acts only
on "found", and never sends again, by handle or otherwise. This is the
rule of [thread-chains.md](thread-chains.md), "The scheduler never
resumes", now for single posts too. `post show` names the outcome and
when it was checked.

### Two runs at the same moment

Two commands that repeat one lost send both check before either sends.
So the check is not the claim. The claim is one store write, right before
the send, that looks again at what the run read:

| Two runs | Without the claim | Now |
|---|---|---|
| Two plain publishes | Both check; the first takes the handle over, the second finds none left and sends with a new one | The second finds the send before changed and stops |
| A publish and a `--resume` | The publish takes the handle of the item the resume is sending | Whichever claims second stops |
| Two `--resume` | The second claim finds the item running, done or tried again | It stops, as before, with a hint |
| A publish or a chain while another run, or the scheduler, sends the post | The running item is not looked at; both send | The second stops while the item is `running` |
| A `--resume` of a chain and a new chain of the post | Both send | The second stops |
| Two publishes to the same channels, the second started while the first sends to channel 1 | The second sends to channel 2 and ends; the first then finds it done and sends there too | The first stops on channel 2: an item of the post ended there since it started |
| `schedule retry` of an item after 5 slow-downs, while a publish sends the post | Both send | The retry stops |
| `schedule retry` and the scheduler, on one item | The claim under the store lock lets one through ([retry-waiting.md](retry-waiting.md)) | The same |

- The second run ends with `SCHEDULE_NOT_PENDING` and sends nothing. Its
  hint says to look at `post show`, and when the command works again.
- "Since it started" compares the store as the command first read it with
  the store at the claim. A publish started after the first one ended goes
  out, with the warning that the post is there twice.
- A post that waits after a slow-down stops it with `QUOTA_REACHED`, also
  when the wait began after the run read the store.
- A run that was stopped after its claim leaves its item `running`. It
  holds the post back for 15 minutes, until `doctor` calls it stuck (the longest send with no save, Facebook
  with 4 images, can take 9.5); then
  a person cancels it with `schedule remove ID`, or publishes again.
- A scheduled item is a request of its own: the scheduler sends it at its
  time, also when the same post went out by hand.
- A reply to a comment has no item. Its claim is its saved attempt, set to
  `sending` before the comment is read ([comments.md](comments.md)).

## Limits and the checks before sending

| Check | Rule | Error |
|---|---|---|
| Item age | The check looks only at `unknown` items of the same post and channel less than 24 hours old, with the same digest | none: an older one is left as it is |
| Changed post | The digest of the text and images differs from the `unknown` send | `CONFIRM_REQUIRED`, as the chain's `--resume` |
| Read calls | At most 3 read calls per check; the Graph and LinkedIn budgets (`QUOTA_REACHED`) count them as today | `QUOTA_REACHED` |
| Agent | An agent runs the check; it may not use `--resume` | `NEEDS_PERSON` |

## Errors

No new code. The existing codes cover every case:

| Case | Code | Exit |
|---|---|---|
| A lost answer (unchanged) | `TIMEOUT` | 7 |
| Kongkow cannot tell whether the post is live, or a lookup says absent for the scheduler or an agent | `CONFIRM_REQUIRED` | 6 |
| `--resume` by an agent | `NEEDS_PERSON` | 6 |
| The lookup read was refused (a token without the read, a 4xx) | `CONFIRM_REQUIRED`, the hint names the refusal; the read error is not the outcome | 6 |
| Another run sends the same post, or did since this one started | `SCHEDULE_NOT_PENDING` | 8 |
| The read budget is used up | `QUOTA_REACHED` | 5 |
| `--resume` on an item with no `unknown` send | `USAGE` | 2 |

Section 8 of [command-structure-v1.md](command-structure-v1.md) gets no
new row. Error text follows [message-style.md](message-style.md):
"could not tell whether launch is on li", never "failed".

## Security

| Boundary | Rule |
|---|---|
| Credentials | Unchanged: the read uses the channel's own token, sent only to the channel's own host, never in output |
| Answers | Each read is decoded into a typed struct with the 64 KiB cap the channels use today; IDs are checked by the existing patterns (`threadsID`, `bskyID`, the Bluesky own-DID prefix, `linkedinPost`) before they are saved or shown |
| Matching | A post of another author never counts: the read is of the own account, and Facebook checks `from.id` against the Page ID |
| Links shown | As today: built from checked IDs, or taken only on the network's own hosts (`sameHostHTTPS`) |
| Handles | `rkey` and the Mastodon key are random (TID with 10 random bits; 128 random bits for the key), so no one can guess and burn them in advance |
| Folder | The saved path is checked to lie in the channel's folder before it is read, so a changed store cannot make the check read another file |
| Who decides | A send after a lookup-only "absent" or with no proof needs a person; `--yes` from an agent is `NEEDS_PERSON` |

## Scheduling

The scheduler meets an `unknown` item only when it is the item it sent
(the scheduler does not pick failed items again). The new step: about 2
minutes after a send ends `unknown`, the scheduler runs the check once,
reads only. Found makes the item `done` (or the part `sent`; a chain
still stops there and waits for a person's `--resume`). Anything else,
"absent" included, leaves it `failed` for a person. No send follows from
this step.

## Code shape for the builder

- One model: `internal/dest/send.go` gets `SendOnce(ctx, d, c, part,
  save, resolve)`, the "save handle, send, save outcome" step that
  `PublishChain` does inline today. `PublishChain` loops over parts and
  calls it; `Publish` for a single post calls it with one part. The
  rule table "network to proof kind and window" lives there once.
- `Check(ctx, d, part, resolve) (Outcome, error)`, with `Outcome` one of
  `found`, `absent_by_handle`, `absent_by_lookup`, `unclear`. Per-network
  readers: `mastodonOwn`, `threadsOwn`, `instagramOwn`, `facebookOwn`
  beside the feed readers in `feed.go`; Bluesky and folder check by
  handle only.
- `ChainLink` is renamed `Link` and carried by every send (a single post
  is part 1 with no parent). `CanChain` keeps limiting `--thread`, not
  the handles.
- `store.Item` gets one part for a single post (`Parts` with n = 1),
  so `post show`, `--resume` and the check read one shape. `Part` gets,
  additively: `key` (the Mastodon key), `path` (folder), `sent_digest`,
  `first_tried_at`, `handle_at`, `checked_at`, `check` (the outcome).
  `RemoteRef`, `RemoteRefAt` and `RemoteDigest` on the item move to
  `Part.Ref`, `Part.HandleAt` and `Part.SentDigest` (see "Store
  migration").
- `keepRef` becomes "move the part": when a new item takes over an
  `unknown` send, the part moves whole, with its key, `rkey`, path,
  container, `FirstTriedAt` and `HandleAt`, and the old item keeps none
  of them, so one handle lives on one item.
- `internal/cli/post.go`: `reusable` becomes "find the unknown send of
  this post and channel"; `--resume` drops its chain-only check.
  `internal/cli/schedule.go`: the one check after an `unknown` send.
- No new dependency.
- Docs in the same pull request: section 5.3 `post publish` (`--resume`
  for single posts), `post show` output, the agent skill's publish
  notes, the README, and [thread-chains.md](thread-chains.md) where it
  says the Mastodon key is the item ID and the part number.

## Store migration

A new step of the existing sealed-store migration
(`internal/vault/migrate_parts.go`, beside `migrate_hosts.go` and
`migrate_tree.go`; the copy is kept in `backup-before-v1-2-0/store.db`), with the same guarantees: one write step under the
store's write lock, a copy compared record by record before and after,
the copy kept under its name, then the commit. The step raises the store
format by one.

| Item as stored | After the step |
|---|---|
| No `parts`, no `remote_ref` | One part: status from the item (`done` to `sent`, `failed` to `failed`, `pending` and `cancelled` to `not_sent`, `running` to `unknown`; an older item that failed on a timeout stays `failed` and gets no check), `url` from the item; `remote_id` only where the item's `result` holds the network's ID (`posted` and a numeric ID or a Bluesky `at://` post URI), else empty (`store.Item` has no ID field); `first_tried_at` and `handle_at` empty |
| No `parts`, with `remote_ref` (a Threads or Instagram container) | One part with `ref` = `remote_ref`, `handle_at` = `remote_ref_at`, `sent_digest` = `remote_digest`, `first_tried_at` = `remote_ref_at` |
| `parts` already (a chain) | Parts kept as they are; `first_tried_at` = `tried_at` where empty; `key` left empty, so the old key form holds (Mastodon above); `handle_at` = `tried_at` for a part with `rkey` or `ref` |
| Both `parts` and `remote_ref` | Not written by any version today; the step keeps the parts, puts `remote_ref` on part 1 only where part 1 has no `ref`, and otherwise keeps the item unchanged and names it in the step's report for a person |

- An empty `handle_at` after the step counts as past the handle's
  window: Kongkow looks the post up and never repeats a key it cannot
  date, so a key the server may no longer keep is not sent again.
- Downgrade: the raised format makes the older kongkow stop with
  `STORE_NEWER`, as every step does; the kept copy is the way back.
- A dry run on an older store stops with `MIGRATION_PENDING`, as today.
- Rehearsal: the builder runs the step on a copy of a real store
  (chains, a Threads container, failed and done items) and compares
  every item before and after, before the release.
- The three item fields are removed from the code in the same release
  only because the step moves every value on first open; the step itself
  (the reader of the old fields) is removed only after every home that
  runs Kongkow is known to be migrated.

## Tests the builder writes

Stand-in servers as today; no test calls a network. Each stand-in cites
the doc it mimics in a comment.

1. Every channel: a send whose answer is cut after the request went out
   ends `unknown`, `TIMEOUT`, exactly one request.
2. Folder: the path is saved before the write; the check finds the file
   with the same bytes (found), no file (absent, written again at the
   same path), other bytes (`CONFIRM_REQUIRED`); a saved path outside
   the folder is refused.
3. Bluesky (stand-in after `createRecord` and `getRecord` lexicons): a
   single post carries a saved `rkey`; `getRecord` answers a record
   (found, `uri` and `cid` kept, no `createRecord`), or
   `RecordNotFound` (one `createRecord` with the same `rkey`).
4. Mastodon (stand-in after the Statuses page): a single post carries a
   saved key; within 1 hour the repeat sends the same key; at 1 hour
   and 1 second a lookup runs instead; a status in the window with the
   same plain text is found; HTML in the status is compared as text.
5. Threads (stand-in after Troubleshooting): within 24 hours the saved
   container is published again and the stand-in returns the existing
   ID; after 24 hours the own-threads lookup runs.
6. Instagram (stand-in after Content publishing): a `PUBLISHED`
   container makes no `media_publish` and ends `done` with the media
   from the lookup; `EXPIRED` leads to the lookup.
7. Facebook (stand-in after Page feed): a Page post in the window with
   the same text is found; a visitor post with the same text (other
   `from.id`) is not; `is_published` false is not.
8. LinkedIn and Telegram: the check makes no request and gives
   `CONFIRM_REQUIRED`; `--resume --yes` by a person sends once.
9. Lookup rules: two matches, a read that does not reach the window
   start in 3 pages, a check before the settle time, a refused read:
   each gives `CONFIRM_REQUIRED` and no send.
10. Lookup "absent": a person's `--resume` sends; the scheduler and an
    agent get `CONFIRM_REQUIRED` and send nothing.
11. A plain `post publish` after an `unknown` send runs the check first;
    a changed post gives `CONFIRM_REQUIRED`.
12. An agent's `--resume` is `NEEDS_PERSON`.
13. A chain: an `unknown` part 3 on Mastodon past 1 hour is looked up,
    found, and the chain goes on at part 4 with part 3 as the parent.
14. The store migration: an item with `remote_ref` comes out with one
    part holding `ref` and `tried_at`, and a resend within 24 hours still
    reuses it.
15. The scheduler: about 2 minutes after an `unknown` send it checks
    once and ends `done` when found; on "absent" by handle or lookup it
    sends nothing, on every network.
16. Windows: a resend 50 minutes after the first Mastodon send, and a
    check 20 minutes after that, uses a lookup (1 hour from `HandleAt`,
    not from the last try); the lookup window starts at `FirstTriedAt`
    minus 2 minutes and ends 10 minutes after the last try. A Threads
    container's 24 hours count from its creation, not from the last try.
17. Threads gate: an `unknown` Threads send inside 24 hours without
    `--yes` gives `CONFIRM_REQUIRED` and no request.
18. Mastodon old parts: a stored chain part without `key` repeats with
    item ID plus "-" plus part number.
19. Migration: each row of the table under "Store migration", on a
    sealed store of the format before; the kept copy matches the old
    store record by record; a stop before the commit leaves the store as
    it was; the older kongkow on the new store gives `STORE_NEWER`; a dry
    run gives `MIGRATION_PENDING`.
20. Moving a part: a new item that takes over an `unknown` send holds its
    key, `rkey`, path or container and both times; the old item holds
    none.
21. Folder: a symlink in place of the saved file, or a folder that
    resolves elsewhere, gives `CONFIRM_REQUIRED` and no write.
22. Two runs at the same moment: a publish and a `--resume`, in each
    order, the second started while the first checks and while it sends:
    one send, and `SCHEDULE_NOT_PENDING` for the other. The same for a
    chain. A `running` item older than 15 minutes stops nothing. A publish to
    two channels, started while the same one sends to the first: each
    channel gets one send.

## Left out, and why

| Left out | Why |
|---|---|
| A visible marker in each post | It changes the person's text; matching the text does the job where a read exists |
| Asking LinkedIn for `r_member_social` | Restricted to approved partners; a member channel cannot count on it |
| Reading Telegram updates to find a sent message | Bots do not get their own channel posts as history, and updates live at most 24 hours |
| Deleting a duplicate that went out anyway | Kongkow does not delete live posts on any network |
| Any resend by the scheduler | A post that may be live needs a person to look first, as for chains |

## Not verified

- Bluesky: that `createRecord` with an `rkey` that exists is refused and
  not replaced, and the exact error name; the lexicon lists only
  `InvalidSwap`. The same open point as in thread-chains.md.
- Bluesky: the error name `RecordNotFound` for `getRecord` was not read
  on the day.
- Mastodon: the own-statuses read (`GET /api/v1/accounts/:id/statuses`)
  and its page size were not read on the day (link not checked); what a
  server answers to a repeated key within the hour is not described.
- Threads: the own-threads read (`GET /me/threads` with `text` and
  `timestamp`) and its page size were not read on the day.
- Instagram: what a repeat `media_publish` on a `PUBLISHED` container
  does is not described; the own-media read (`GET /{ig-id}/media` with
  `caption` and `timestamp`) was not read on the day; whether the token
  scopes Kongkow asks for cover it.
- Facebook: the feed holds visitor posts and posts tagging the Page, so
  the `from` filter is needed; whether `message` comes back byte for
  byte as sent (links, mentions) is not stated.
- All lookups: how long a new post takes to show in the own-posts read
  is not stated by any network; the 2-minute settle time and the
  10-minute window are Kongkow's choices, to be measured once per network
  against a test account before release.
- Telegram: the Bot API page was read only in part (100,000 of 640,000
  characters); no idempotency field and no history read were found in
  that part.

## Depends on

`internal/dest/chain.go` (`PublishChain`, `partFailure`, `chainLink`,
`newTID`), `internal/dest/dest.go` (`Content`, `publishFile`,
`writeNew`), `internal/dest/social.go` (`mastodonSend`, `bskySend`),
`internal/dest/threads.go` (`threadsSend`, `threadsReuseFor`),
`internal/dest/instagram.go` (`igSession.resume`, `errPublished`),
`internal/dest/facebook.go`, `internal/dest/linkedin.go`,
`internal/dest/telegram.go`, `internal/dest/graph.go` (`post`,
`lostHint`), `internal/dest/redact.go` (`ErrTimeout`, `errNotSent`,
`errLost`), `internal/dest/feed.go`, `internal/store/store.go` (`Item`,
`Part`), `internal/cli/post.go` (`sendNow`, `reusable`, `keepRef`),
`internal/cli/schedule.go`, `internal/vault/migrate.go`, `internal/store/sealed.go`, `docs/design/thread-chains.md`.
