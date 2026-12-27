# Idempotent publish (design)

Status: spec, not built.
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
| Handle | Kongkow sends the post with a handle it chose and saved first; the network refuses or folds a second send with the same handle, or answers a read by that handle | The scheduler, an agent, a person |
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
  second try picks another name. The path is chosen first, saved on the
  part as its handle, and then written with O_EXCL. The check: the file
  at that path exists with the same bytes means found; missing means
  absent (proof by handle). Other bytes at that path: `CONFIRM_REQUIRED`.
- **Bluesky.** A single post now carries an `rkey` too, made and saved
  as for a chain part. The check is `getRecord` by that key: a record
  means found (its `uri` and `cid` are kept); `RecordNotFound` means
  absent, and the send repeats with the same key. Any other answer:
  the check failed (below).
- **Mastodon.** A single post now carries an `Idempotency-Key`, a random
  value saved on the part before the send (not made from the item ID, so
  a new item that takes over an old send keeps its key). Within 1 hour of
  `TriedAt` the send repeats with the same key. After 1 hour: lookup.
- **Threads.** As today for one post (`RemoteRef`): within 24 hours the
  saved container is published again, and the answer is the existing
  post's ID. After 24 hours: lookup of the account's own threads.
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
| Window | From `TriedAt` minus 2 minutes to `TriedAt` plus 10 minutes, for clock skew and slow processing |
| Settle time | A lookup earlier than 2 minutes after `TriedAt` counts no "absent", only "found" |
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
   `rkey`, key, container ID once made), `TriedAt` and the digest of
   the text sent. Nothing goes out that the store does not know of
   (as `PublishChain` does today).
2. Send. A clear answer: `sent` or `failed`, as today. A lost answer:
   `unknown`, item `failed`, `TIMEOUT`, as today.
3. A later `post publish` or `--resume` finds the `unknown` part and runs
   the check below before anything else.

### The check after a lost answer

| Network has | Outcome | Next step |
|---|---|---|
| Handle, inside its window | Repeat with the same handle, or read by it | `sent` (found or sent), or `failed` on a refusal |
| Handle past its window, and a lookup | Lookup | as the lookup rows |
| Lookup: found | Part `sent`, item `done`, nothing sent | |
| Lookup: absent | A person's `--resume` sends it again; the scheduler and an agent stop with `CONFIRM_REQUIRED` | A text match can miss a post the network changed, so only a person accepts that risk |
| Lookup: several match, incomplete, before settle time, or the read fails | `CONFIRM_REQUIRED` | the person looks, then `--resume --yes` |
| No handle, no lookup (LinkedIn, Telegram) | `CONFIRM_REQUIRED` | the person looks, then `--resume --yes` |

The scheduler runs the check (it only reads, or repeats a send the
network folds by handle) and stops at every other row: it never sends a
post whose state is unknown by lookup alone, the same rule as for
chains. `post show` names the outcome and when it was checked.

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
(the scheduler does not pick failed items again). The new step: when a
send ends `unknown` on a channel with a handle, the scheduler runs the
check once, 2 minutes later, before it marks the round done. Found
makes the item `done`. Anything else leaves it `failed` for a person.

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
  `checked_at`, `check` (the outcome). `RemoteRef`, `RemoteRefAt` and
  `RemoteDigest` on the item are replaced by `Part.Ref` and `TriedAt`;
  the builder moves stored values over in the store migration (data on
  disk is migrated, not dropped).
- `internal/cli/post.go`: `reusable` becomes "find the unknown send of
  this post and channel"; `--resume` drops its chain-only check.
  `internal/cli/schedule.go`: the one check after an `unknown` send.
- No new dependency.
- Docs in the same pull request: section 5.3 `post publish` (`--resume`
  for single posts), `post show` output, the agent skill's publish
  notes, the README, and [thread-chains.md](thread-chains.md) where it
  says the Mastodon key is the item ID and the part number.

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
15. The scheduler: an `unknown` send with a handle is checked once and
    ends `done` when found; it is never sent a second time.

## Left out, and why

| Left out | Why |
|---|---|
| A visible marker in each post | It changes the person's text; matching the text does the job where a read exists |
| Asking LinkedIn for `r_member_social` | Restricted to approved partners; a member channel cannot count on it |
| Reading Telegram updates to find a sent message | Bots do not get their own channel posts as history, and updates live at most 24 hours |
| Deleting a duplicate that went out anyway | Kongkow does not delete live posts on any network |
| Automatic resend by the scheduler after a lookup says absent | A text match can miss a post the network changed; a person accepts that risk |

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
`internal/cli/schedule.go`, `docs/design/thread-chains.md`.
