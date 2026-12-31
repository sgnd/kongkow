# Thread chains (design)

Status: built, released in v1.2.0.
Read against the AT Protocol lexicons, the Mastodon API docs and Meta's
Threads API docs on 2026-12-27.
Issue: #110.

## Problem and goal

A person often has more to say than one post holds: 300 characters on
Bluesky, 500 on Mastodon and Threads. Today Kongkow refuses such a post
with `POST_TOO_LONG`, and the person cuts it by hand into several posts
and links them by hand in the app. All three networks let an account
reply to its own post, so a long post can go out as a chain: part 1 is
a normal post, part 2 replies to part 1, part 3 to part 2, and so on.

Version one: `post publish --thread` sends one post as a chain on
Bluesky, Mastodon and Threads, now or scheduled. Kongkow splits the text
by the channel's limit, or at a break line the person names. Every part is
checked before anything is sent. A part that fails stops the chain, and
`post show` names the parts that went out, with their links. Other
providers refuse `--thread`. Left out, with reasons, at the end.

## What the person does

### Once: nothing new on Bluesky and Mastodon; one permission on Threads

- Bluesky and Mastodon: the existing credential posts replies; nothing
  changes.
- Threads: Meta needs the permission `threads_manage_replies` to create
  a reply with `reply_to_id`
  ([Create replies](https://developers.facebook.com/documentation/threads/retrieve-and-manage-replies/create-replies.md)).
  The person adds it to their Meta app and makes a new token, as in
  [threads-channel.md](threads-channel.md). `channel threads test` lists
  the scopes already; it adds the line "thread chains: need
  threads_manage_replies" when the scope is missing.

### The commands

```
kongkow post publish NAME --to CHANNEL --thread [--break TEXT] [--no-counter] [--at TIME | --next-slot] [--dry-run]
kongkow post publish NAME --to CHANNEL --resume            # a person goes on with a stopped chain
kongkow post show NAME                                    # the parts, with links
```

- `--thread` sends the channel's text (title, body or variant, signature)
  as a chain when it is longer than the channel's limit, and as one plain
  post when it fits, with no counter.
- Without `--thread`, nothing changes: a long post is `POST_TOO_LONG`,
  and its hint now names `--thread` where the channel can take a chain.
- `--no-counter` leaves out the counter ("1/4"). The counter is on by
  default, because readers of a reply see where they are. A post that
  fits in one part never gets a counter.
- `--break TEXT` names the line that splits parts: every line of the
  text that equals TEXT exactly (after trimming blanks at its ends) ends
  a part and is not sent. Without `--break`, Kongkow splits by itself;
  there is no built-in marker, so no line in a post is ever read as a
  break unless the person names it. TEXT is one line, 1 to 32
  runes, not blank, with no control characters; anything else is
  `USAGE`. `--break` needs `--thread`. A part that is still too long
  after the person's breaks is an error, not split further: the person
  chose the breaks. A scheduled item keeps `break` with `thread`.
- A scheduled item keeps `thread` and `no_counter`, as it keeps
  `no_card`.
- `--resume` is person only. It works on a failed chain item only and is
  described under "A part that fails".
- `--thread` with a channel that is not Bluesky, Mastodon or Threads is
  `USAGE`, before anything is sent: "telegram has no reply chain; leave
  out --thread or this channel".

### Examples of output

`kongkow post publish essay --to sky --thread --dry-run`:

```
channel  sky (bluesky)
parts    3, split at sentence ends, counter on
part 1   (291 of 300) The plan for next year starts with ... 1/3
part 2   (288 of 300) Second, the release train moves ... 2/3
part 3   (140 of 300) That is all for now. -- signature 3/3
would    send now: part 1 as a post, parts 2 and 3 as replies
```

`kongkow post show essay` after part 3 failed on Mastodon:

```
essay  to toot (mastodon)  failed  2026-12-28 09:00
  part 1  sent    https://social.example/@me/1135
  part 2  sent    https://social.example/@me/1136
  part 3  failed  REMOTE_REFUSED: the server refused the status (422)
  hint    fix the cause, then: kongkow post publish essay --to toot --resume
```

A part whose answer was lost shows `unknown` with the hint in "A part
that fails".

## API calls

No new host, no new credential and no new library: each call below is
the publish call the channel already makes, with one more field.

| Network | Limit Kongkow checks per part | Reply field | Source |
|---|---|---|---|
| Bluesky | 300, counted in runes (the lexicon caps `text` at 300 graphemes and 3,000 bytes; a rune count is never lower than a grapheme count, and 300 runes stay under 3,000 bytes) | `record.reply` = `{root: {uri, cid}, parent: {uri, cid}}`, both `com.atproto.repo.strongRef` and both required | `app.bsky.feed.post` `#replyRef` in the lexicons published in the official `@atproto/api` package; [strongRef.json](https://github.com/bluesky-social/atproto/blob/main/lexicons/com/atproto/repo/strongRef.json); [createRecord.json](https://github.com/bluesky-social/atproto/blob/main/lexicons/com/atproto/repo/createRecord.json) (output `uri` and `cid`, both required) |
| Mastodon | 500 runes, Kongkow's own limit as today | `in_reply_to_id`: "ID of the status being replied to" | [Statuses, Post a new status](https://docs.joinmastodon.org/methods/statuses/) |
| Threads | 500 by the Threads rule (`threadsLength`) and 5 unique links, per part | `reply_to_id` on the container (`POST /{id}/threads`), then `threads_publish` as today | [Create replies](https://developers.facebook.com/documentation/threads/retrieve-and-manage-replies/create-replies.md) |

Per network:

- **Bluesky.** `createRecord` already returns `uri`; Kongkow now also
  reads `cid`. Part 1 has no `reply`. Part N has `root` = part 1 and
  `parent` = part N-1. Kongkow sets `rkey` on each part itself: a TID
  made from the clock before the part is sent and saved on the item
  first. `createRecord` takes an `rkey`, so a part sent a second time
  with the same `rkey` cannot make a second post; it is refused as a
  record that exists.
- **Mastodon.** Part N carries `in_reply_to_id` = the `id` of part N-1
  from the answer, and the header `Idempotency-Key`: 128 random bits,
  saved on the part before it is sent
  ([idempotent-publish.md](idempotent-publish.md)); a part saved before
  keys were kept goes on with the key it went out with, the item ID and
  the part number. Mastodon keeps such keys "for up to 1 hour" and does
  not post a second status with the same key in that time
  ([Statuses](https://docs.joinmastodon.org/methods/statuses/)).
  Kongkow reads `id` from the answer as well as `url`. Visibility is the
  server's default for every part, as today.
- **Threads.** Each part is a container, polled, then published, as one
  post is today; part N's container has `reply_to_id` = the media ID
  that `threads_publish` returned for part N-1. Each part's container ID
  is kept as the part's `ref`, so a person's resume publishes the same
  container. Meta states that `threads_publish` sent again with the
  same `creation_id` "doesn't publish it again" and "returns the ID of
  the existing post" ([Troubleshooting](https://developers.facebook.com/docs/threads/troubleshooting/)).

### The chain sequence

1. All checks for every part and every channel in `--to` (next section).
   One failure stops the command; nothing is sent.
2. Log in once per channel, as today.
3. For each part in order: save the part as `sending` on the item, with
   its own handle (Bluesky `rkey`, Mastodon key, Threads container ID
   once made); send it; save its remote ID, its link and `sent`.
4. The next part starts only after the one before is saved as `sent`.
5. When the last part is `sent`, the item is `done`, and its `url` is
   part 1's link.

Images go on part 1 only; a Bluesky link card is built for part 1 only,
from the first link in part 1. The signature goes at the end of the last
part, before the counter. The counter is " 1/n", after one space, at the
end of each part.

## Limits and the checks before sending

| Check | Rule | Error |
|---|---|---|
| Each part's length | `CheckPartLength(d, part, n, total)`, a helper beside `CheckLength` and `postText`: the part's text plus its counter, plus the signature on the last part only (no other part carries it), counted by the channel's own rule | `POST_TOO_LONG`, names the channel and the part number |
| Parts per chain | At most 25, a cap of Kongkow's own (none of the three networks states one), to bound the calls of one command. A text that needs more is refused | `POST_TOO_LONG` with "a chain holds at most 25 parts" |
| Empty part | A part with only blanks (two breaks in a row) is refused | `USAGE` |
| Threads links | At most 5 unique links in each part | `TOO_MANY_LINKS`, with the part number |
| Threads quota | Part 1 is a post: `quota_usage` must be below `config.quota_total` (250). Parts 2 to n are replies: `reply_config.quota_total` (1,000) minus `reply_quota_usage` must be at least n-1, in a rolling 24 hours ([Overview, Rate limiting](https://developers.facebook.com/docs/threads/overview/)). The quota read in `threads.go` asks only `quota_usage,config` today; for a chain it asks `quota_usage,config,reply_quota_usage,reply_config`, and Meta needs `threads_manage_replies` for that read. `--at` and `--next-slot` count pending chains in that window | `QUOTA_REACHED` |
| Images | As today, for part 1 | `MEDIA_NOT_ALLOWED` |

### How Kongkow splits

The split is one pure function, `splitParts(text, limit, length,
counter) []string`, with the channel's length rule passed in.

1. With `--break`: cut at every line equal to TEXT; no further split.
2. Without: fill each part greedily. Cut at the last paragraph end that
   fits; else the last sentence end (`.`, `!`, `?` or `…` followed by a
   space or the end; `。`, `！` or `？` with nothing needed after them); else the last space; else, for
   a word longer than the part, at the last rune that fits.
3. A link, a mention (`@handle`) or a hashtag is never cut; a link longer
   than a part is refused with `POST_TOO_LONG`.
4. With the counter on, each part is filled to its limit minus the
   counter's own length, worked out for the final n: split once with
   room for "1/1", then again with room for a counter of the n that came
   out, until n stays the same. The loop ends because more room for the
   counter never gives fewer parts, so n only grows, and it stops with
   `POST_TOO_LONG` once n passes 25.
5. A cut falls on whitespace (a paragraph end, a space after a sentence
   end, a space between words) or, for CJK punctuation and an over-long
   word, between two runes. The whitespace run at a cut is dropped and
   recorded; nothing else is changed. So the text comes back exactly by
   removing each counter and joining the parts with the recorded runs
   (an empty run where the cut fell between runes). With `--break`, the
   joiner is "\n" + TEXT + "\n".

The same post can give a different split per channel, because the
limits differ. `--dry-run` shows each channel's parts.

## A part that fails

| What happened | Kongkow does | `post show` |
|---|---|---|
| A refusal (4xx, a Graph error, a failed container) | The chain stops. The item is `failed` | earlier parts `sent` with links, this part `failed` with the code, later parts `not sent` |
| No answer in time, a lost connection after the request went out | The chain stops. The part is never sent again by Kongkow, as for every channel today. The item is `failed` | this part `unknown`: "the network may have it; look at the link of part N-1 before --resume" |
| A failure before the request went out (`CONNECT_FAILED` on dial) | The chain stops | this part `not sent` |
| Kongkow itself is stopped mid-send (a kill, a power cut) | The item stays `running`; after 15 minutes `doctor` names it as stuck. `--resume` does not take it, as nothing recorded how the last send ended. A person looks at the account, cancels the item with `schedule remove ID` and publishes what is missing as a new post | earlier parts `sent` with links, the part it stopped at `sending`, later parts `not sent` |

`--resume`, by a person only:

- Goes on from the first part that is not `sent`. It refuses with
  `CONFIRM_REQUIRED` when the post or the channel's signature changed
  since the chain started (the digest of the parts is stored), because
  the parts already out would no longer match.
- An `unknown` part is checked first
  ([idempotent-publish.md](idempotent-publish.md)): a part found live is
  kept as `sent` and the chain goes on after it. Otherwise it is sent
  again only where the network makes the repeat harmless: Bluesky with the same `rkey` (an existing record is
  then read back with `getRecord` for its `cid`); Mastodon with the same
  `Idempotency-Key` within 1 hour of the first send with that key
  (`handle_at`); Threads with the same
  container within 24 hours, by Meta's statement cited under "API
  calls". The hand check that
  [threads-channel.md](threads-channel.md) names before the first
  release (a repeated `creation_id` returns the existing post) covers
  this too; until it has passed, an `unknown` Threads part needs the
  person's `--yes` (`CONFIRM_REQUIRED` without it). Past those windows a
  lookup of the account's own posts that finds nothing lets the person's
  `--resume` send it; when Kongkow cannot tell, `--resume` refuses with
  `CONFIRM_REQUIRED` and the hint to look at the chain first; a person's
  `--yes` then sends it as a new reply to the last `sent` part.
- The scheduler never resumes. A failed chain waits for the person. The
  scheduler checks an `unknown` part once, reading only, and marks it
  `sent` when found. One exception: a chain whose stopped part is
  `waiting` (the network asked to slow down, so that part is known not to
  be live) goes on from that part after its `wait_until`, with the part
  before as its parent, when every earlier part is `sent` and
  `parts_digest` still matches ([retry-waiting.md](retry-waiting.md)). A
  chain with an `unknown` part still waits for a person.

## Errors

No new code. The existing codes cover every case:

| Case | Code | Exit |
|---|---|---|
| A part too long, too many parts, an unsplittable link | `POST_TOO_LONG` | 2 |
| `--thread` on a channel with no chains, an empty part, `--resume` on an item that is not a failed chain | `USAGE` | 2 |
| Threads: too many links in a part | `TOO_MANY_LINKS` | 2 |
| Threads: posts or replies left in 24 hours are too few | `QUOTA_REACHED` | 5 |
| Threads: token without `threads_manage_replies` (Graph code 10 or 200 to 299) | `REMOTE_REFUSED`, hint names the permission | 5 |
| A part refused | `REMOTE_REFUSED`, message names the part | 5 |
| A part lost in time | `TIMEOUT`, message names the part | 7 |
| Another run sends the same post, or did since `--resume` started | `SCHEDULE_NOT_PENDING` | 8 |
| `--resume` past the safe window, or on a changed post | `CONFIRM_REQUIRED` | 6 |
| An agent's `--resume` | `NEEDS_PERSON` | 6 |

Section 8 of [command-structure-v1.md](command-structure-v1.md) gets no
new row. Error text follows [message-style.md](message-style.md):
"could not send part 3 of 5 to toot", never "failed".

## Security

| Boundary | Rule |
|---|---|
| Credentials | Unchanged: read through `needLogin` right before the first part, sent only to the channel's own host, never in output. One login per chain |
| Answers | Each answer decoded into a typed struct with the 64 KiB cap the channels use today. Remote IDs are checked before they go into the next request: Bluesky `uri` must be `at://` + the session's own DID + `/app.bsky.feed.post/` + an rkey; `cid` only base32 letters and digits; Mastodon and Threads IDs only digits. A reply never points at a record of another account |
| Links shown | As today: Bluesky's link built from the handle, Mastodon's `url` only when https on the server's host, Threads' `permalink` only on its two hosts |
| Agent guard | `--thread` follows `post publish`: allowed to an agent where publishing is; a protected channel needs a person's `--yes`. `--resume` is person only, because it decides whether a part that may be live goes out again |
| Approval digest | The digest a person said yes to covers the parts as split (text, counter, signature, image bytes), so a changed split after the yes holds the item, as a changed post does today |
| Limits | 25 parts and the per-part checks bound the calls one command makes |

## Scheduling

A chain is one scheduled item, `held_by: local`, on every network: a
server-side schedule cannot hold parts 2 to n, because each needs the ID
of the part before. The scheduler splits again when it sends, checks
again, compares the digest, and sends the parts in order. A chain that
stops stays `failed`; the scheduler does not resume it.

## Code shape for the builder

- `internal/dest/chain.go`: `splitParts`, the break finder and the
  counter, all pure; `PublishChain(ctx, d, c, parts, save)` loops over
  the parts and calls the network's own publish with a reply target.
- The three publish functions take an optional `Reply` in `Content`
  (Bluesky root and parent refs; Mastodon and Threads the parent ID) and
  return the remote ID (and Bluesky `cid`) in `Result`. One-post publish
  keeps its behaviour: `Reply` empty means no reply field.
- `store.Item` gets, additively: `thread`, `no_counter`, `break`, `parts` (a list
  of `{n, status, remote_id, cid, rkey, url, error}`, status one of
  `not_sent`, `sending`, `sent`, `failed`, `unknown`) and `parts_digest`.
  New fields go into `internal/cli/data-fields.json`.
- `--thread`, `--no-counter` and `--resume` in `internal/cli/post.go`;
  `post show` prints the parts; `schedule.go` `runItem` calls the chain
  path when `thread` is set, and `approval` digests the parts.
- No new dependency. Kongkow already makes these calls with its own HTTP
  helpers (`jsonCall`), so neither an AT Protocol library nor a Mastodon
  client library is needed.
- Docs in the same pull request: section 5.3 `post publish` flags,
  `post show` output, the agent skill's publish notes, the README.

## Tests the builder writes

Stand-in servers as today; no test calls a network.

1. Split: a table of texts at limit minus one, limit, limit plus one, by
   each channel's rule, with paragraphs, sentence ends, a long word, a
   long link, emoji, CJK (with `。` and no space after it); every part
   fits, no link or mention is cut, and joining the parts (counter
   removed) with the recorded runs gives the text back byte for byte.
2. The counter: n changes from 9 to 10 parts and every part still fits;
   `--no-counter` gives no counter.
3. `--break`: a line equal to TEXT splits and is not sent; TEXT inside
   a longer line does not split; `---` without `--break` is plain text;
   a blank, multi-line or 33-rune TEXT is `USAGE`; a part too long
   after breaks gives `POST_TOO_LONG` with its number and no request.
4. 26 parts give `POST_TOO_LONG` with no request.
5. Bluesky: part 1 has no `reply`; part 3 has `root` = part 1 and
   `parent` = part 2, both with `uri` and `cid` from the stand-in's
   answers; every part carries its saved `rkey`.
6. Mastodon: part N has `in_reply_to_id` of part N-1 and a distinct
   `Idempotency-Key`.
7. Threads: part N's container has `reply_to_id` of part N-1's media ID;
   a quota with 0 replies left gives `QUOTA_REACHED` before part 1.
8. Images and the card go on part 1 only; the signature on the last part
   only.
9. A refusal at part 3 of 5: parts 1 and 2 `sent` with links, 3
   `failed`, 4 and 5 `not sent`, no request for 4.
10. A timeout at part 3: exactly one request for part 3, state
    `unknown`, the scheduler does not touch it.
11. `--resume`: goes on at part 3 with parent part 2; an `unknown` part
    reuses its `rkey`, key or container; past the window it is
    `CONFIRM_REQUIRED`; an edited post is `CONFIRM_REQUIRED`; an agent
    gets `NEEDS_PERSON`.
12. A stand-in that answers with another account's URI, or an ID with
    letters, stops the chain before the next request.
13. `--thread` on a Telegram channel is `USAGE` with no request.
14. A text that fits sends one post with no reply field and no counter.
15. The `PublishChain` loop stops before part N+1 when saving part N
    fails, so no part is sent that the store does not know of.

## Left out, and why

| Left out | Why |
|---|---|
| Chains on Telegram, LinkedIn, Facebook, file | Telegram's channel posts have no reply chain readers follow; LinkedIn and Facebook would need comment calls and permissions the channels do not hold today |
| Images on later parts | Kongkow's post holds one image list; spreading it needs a per-part media model |
| Quote posts instead of replies | A reply chain is what the three apps show as a thread |
| Automatic resume by the scheduler | A part that may be live needs a person to look first |
| Deleting the sent parts after a failure | Kongkow does not delete live posts on any network |
| Mastodon replies set to "unlisted" after part 1 | A setting with no counterpart in the post model today; can be added later |
| A new library for AT Protocol or Mastodon | The existing calls do the job; a library would add code to review and update |

## Not verified in the docs

- Bluesky: the replyRef was read from the lexicons in the official
  `@atproto/api` package; the raw `app.bsky.feed.post` lexicon file was
  not reachable on the day, and the Bluesky docs site redirected to a
  page with no content. That a repeated `createRecord` with the same
  `rkey` is refused (and not replaced) is not stated in the lexicon;
  the builder checks it once against a test account before release.
- Mastodon: the docs page shows no `url` in the example answer of
  `POST /api/v1/statuses` (it shows `id`); today's code reads `url` and
  works. What a server answers to a repeated `Idempotency-Key` (the
  first status, or an error) is not described.
- Mastodon: a per-server character limit (`configuration.statuses` in
  the instance answer) is not read; Kongkow keeps its own 500.
- Threads: whether replies to one's own chain count against the 1,000
  replies or the 250 posts is not stated; Kongkow checks both.
- Threads: the 30-second wait Meta suggests before publishing applies to
  each reply too; with the status poll that Kongkow already uses, a
  chain of n parts may take several seconds per part.
- Threads: the create-replies page shows `graph.threads.com`; Kongkow
  keeps `graph.threads.net` as the channel design says.

## Depends on

`internal/dest/social.go` (`publishBluesky`, `publishMastodon`,
`CheckLength`, `jsonCall`, `blueskyURL`), `internal/dest/threads.go`
(the publish sequence, `threadsLength`, `uniqueLinks`, the quota read),
`internal/dest/dest.go` (`Content`, `Result`), `internal/store/store.go`
(`Item`), `internal/cli/post.go`, `internal/cli/schedule.go`
(`approval`, `runItem`), `docs/design/threads-channel.md`.
