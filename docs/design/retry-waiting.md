# Retry with a waiting state (design)

Status: built, released in v1.2.0.
Read against the code on main (after the idempotent publish build) and
the official rate-limit docs of each network on 2026-12-28.
Issue: #134.

## Problem and goal

A network can answer a send with "slow down": HTTP 429, a `Retry-After`
header, Telegram's `retry_after`, Meta's throttle codes. Kongkow today
ends such an item `failed` with `QUOTA_REACHED` (Threads: `REMOTE_REFUSED`;
Telegram, Mastodon and Bluesky: a plain refusal with no code), and a
person must notice it, wait, and publish again by hand. The time the
network gave is thrown away.

Such a refusal is a clear answer: the network read the request and did
not post it. It is the opposite of a lost answer
([idempotent-publish.md](idempotent-publish.md)), where the post may be
live. The two must never be confused: a lost answer stays `unknown` and
goes only through the check and `--resume`; a "slow down" is safe to send
again once the time has passed.

Goal:

- A send refused with a clear "slow down" puts the item in a `waiting`
  state with the time it may go again (`wait_until`, per part).
- The scheduler sends a waiting item when its time comes.
- `kongkow schedule retry ID` sends a waiting item again on request.
- Each channel gives a plain reason: who asked to wait, and until when.
- Nothing about a lost answer changes. `schedule retry` never sends an
  `unknown` part.

## What the person does

### Once: nothing new

No new credential, permission or setting.

### The commands

```
kongkow post publish NAME --to CHANNEL     # a slow-down now leaves the item waiting
kongkow schedule list --status waiting     # what waits, and until when
kongkow schedule retry ID                  # send a waiting item again, once its time has come
kongkow schedule remove ID                 # give up on a waiting item
kongkow schedule start                     # sends waiting items when their time comes
```

- `schedule retry ID` takes a scheduled item ID (as printed by `post
  publish` and `schedule list`). It sends only a `waiting` item whose
  `wait_until` has passed, through the same send step as the scheduler.
- `schedule remove ID` cancels a waiting item as it cancels a pending one.
- `post show NAME` and `schedule show ID` show the wait time and the
  reason.

### Examples of output

`kongkow post publish launch --to tg` when Telegram asks to wait:

```
channel  tg (telegram)
status   waiting until 09:01:40 (Telegram asked to wait 37 seconds)
next     the scheduler sends it then; or `kongkow schedule retry 7f3a` after that time
```

`kongkow schedule retry 7f3a` too early:

```
QUOTA_REACHED: item 7f3a waits until 09:01:40 (Telegram asked to wait 37 seconds)
hint: run `kongkow schedule retry 7f3a` after 09:01:40, or let the scheduler send it
```

`kongkow schedule retry 9b21` on a send whose answer was lost:

```
CONFIRM_REQUIRED: the send of item 9b21 had no answer, so it may be live
hint: a person runs `kongkow post publish launch --to li --resume`, which checks first
```

## API calls

### What counts as "slow down"

Only a complete answer counts: the status line, the headers and the body
were read in full. Anything less (no answer, a cut body, a timeout while
reading) is a lost answer and stays `unknown`, as today (`dialOrLost`,
`partFailure`).

| Signal | Counts as slow-down |
|---|---|
| HTTP 429 on any network | yes |
| A `Retry-After` header on a 429 or 503 answer | yes; on a 503 only when the header is there |
| Telegram `ok: false` with `parameters.retry_after` | yes |
| Meta error codes 4, 17, 32, 613, 80001, 80002 (Graph, Facebook, Instagram), 341 (Threads) | yes |
| Instagram subcode 2207042 (publishing limit for 24 hours) | yes |
| One of these Meta codes at any HTTP status but a 2xx, a 5xx without `Retry-After` included, when the body was read in full | yes: the code says it, not the status |
| A 5xx without `Retry-After` and without such a code, any other 4xx | no: `failed` as today |
| Instagram subcode 2207051 (activity restricted) | no: a restriction a person must look at |

### Per network

| Channel | Signal | Wait source, in order | Source doc |
|---|---|---|---|
| Folder (`file`) | none | never waits | local |
| Telegram | `ok: false`, `error_code` 429, `parameters.retry_after` | `retry_after` ("the number of seconds left to wait before the request can be repeated"); else the backoff | [Bot API, ResponseParameters](https://core.telegram.org/bots/api#responseparameters); [Bots FAQ](https://core.telegram.org/bots/faq) (one message per second per chat, 20 per minute in a group, "429 errors") |
| Mastodon | HTTP 429 | `Retry-After`; else `X-RateLimit-Reset` ("Timestamp when your rate limit will reset"); else the backoff | [Rate limits](https://docs.joinmastodon.org/api/rate-limits/) |
| Bluesky | HTTP 429 | `Retry-After`; else `ratelimit-reset`; else the backoff | [Rate limits](https://github.com/bluesky-social/bsky-docs/blob/main/docs/advanced-guides/rate-limits.md) ("usually receive an HTTP 429"; 5,000 points per hour and 35,000 per day, a create costs 3) |
| Facebook Page | codes 4, 17, 32, 613, 80001; Kongkow's own stop at 95% usage | `estimated_time_to_regain_access` in `X-Business-Use-Case-Usage` ("in minutes"); else the backoff | [Graph API, Rate limiting](https://developers.facebook.com/docs/graph-api/overview/rate-limiting) |
| Instagram | codes 4, 17, 613, 80002; subcode 2207042 | `estimated_time_to_regain_access` of the entry with `type` `instagram`; for 2207042 the backoff with the 1-hour floor (a 24-hour moving window has no reset time) | [Graph API, Rate limiting](https://developers.facebook.com/docs/graph-api/overview/rate-limiting); [Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/) |
| Threads | codes 4, 17, 341; Kongkow's quota read (`quota_usage >= quota_total`) | the usage header as Facebook, when sent; else the backoff with the 1-hour floor (the limits are "rolling 24-hour" windows) | [Threads overview, Rate limiting](https://developers.facebook.com/docs/threads/overview/) |
| LinkedIn (member) | HTTP 429; Kongkow's own day count (`CallsReached`) | `Retry-After` when sent; else the next midnight UTC ("These limits reset at midnight UTC every day"), unless Kongkow's own count is under its budget, which marks the "infrastructure protection" 429: then the backoff | [Rate limits](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/rate-limits) |
| Thread chain | each part as its network above | per part | as above |

`Retry-After` follows HTTP: a number of seconds, or an HTTP date
([RFC 9110, 10.2.3](https://www.rfc-editor.org/rfc/rfc9110#section-10.2.3)).

### Reading the time

| Rule | Value |
|---|---|
| Header size | A value over 64 bytes is ignored |
| Seconds | Digits only, no sign; parsed into an int64 with an overflow check |
| A date | `Retry-After` as an HTTP date; `X-RateLimit-Reset` as RFC 3339 / ISO 8601; a date in the past counts as "now" |
| `ratelimit-reset` | Digits only. A value of 1,000,000,000 or more is a Unix time in seconds; a smaller one is seconds from now (the unit is not stated; see "Not verified") |
| Telegram `retry_after` | A JSON integer of seconds in `parameters`, read with the body (the 1 MiB cap of `tgCall`); 0 to 86,400 accepted, a negative, fractional, string or larger value is ignored and the backoff used |
| Meta minutes | `estimated_time_to_regain_access` as a whole number of minutes, 0 to 1,440; the highest across entries counts |
| Margin | 5 seconds are added to any time a network gives |
| Floor | At least 30 seconds from now |
| Ceiling | At most 24 hours from now. A network time beyond that is cut to 24 hours, and the reason says so |

### The backoff, when the network gives no time

| Rule | Value |
|---|---|
| First wait | 5 minutes |
| Next waits | Double each time: 5, 10, 20, 40, 80 minutes |
| 1-hour floor | Quotas over 24 hours (Instagram 2207042, the Threads quota) wait at least 1 hour |
| Cap per wait | 6 hours |
| Spread | Up to 10% more, at random, so items that waited together do not all go at once |

### Attempts

- Each part counts its slow-downs in `waits`. A clear send that goes out
  (or a clear refusal of another kind) ends the count.
- At the 5th slow-down in a row, the part and its item end `failed` with
  `QUOTA_REACHED`, and the hint names `schedule retry ID` for a person. A
  person's `schedule retry` then grants a fresh count of 5.
- The count holds across the scheduler and `schedule retry`: retrying by hand
  does not reset it before the cap.

### The send step

`SendOnce` (`internal/dest/send.go`) keeps its order: save the part with
its handle, send, save the outcome. What changes is the outcome of a
refusal.

1. `dest` returns a typed `*slowDown` refusal (code `QUOTA_REACHED`,
   `errors.Is(err, ErrRefused)`) that carries `Until` and the plain
   `Reason`. Only the network's own error mapper makes one
   (`facebookError`, `instagramError`, `threadsError`, `linkedinError`,
   `tgCall`, `rawCall`), from a complete answer.
2. `partFailure` maps `*slowDown` to the part status `waiting`, before the
   lost-answer cases. A `*slowDown` is never wrapped in a `TIMEOUT`;
   `graphDo` checks it first.
3. The part keeps `wait_until`, `waits` and the reason in `error`. The item
   becomes `waiting`, its `result` the reason.

Handles on the next send:

| Channel | Handle on the next send |
|---|---|
| Bluesky | the same `rkey` (the refused create made nothing; a repeat with the same key cannot make two) |
| Mastodon | a new `Idempotency-Key` and a new `HandleAt`: what a server keeps for a key whose send it refused is not described, so the refused key is not reused, by the scheduler, by `schedule retry`, or by a person's retry after the cap. A slow-down of a repeat whose first send had no answer is no wait: the part stays `unknown` ([idempotent-publish.md](idempotent-publish.md)) |
| Threads, Instagram | the saved container while it lives (24 hours from `HandleAt`); after that a new one. A throttle on `threads_publish` or `media_publish` left the container unpublished |
| Folder, Telegram, LinkedIn, Facebook | none |

### Which items a wait covers

A slow-down is about the account or the app, not one post. While a
part waits, other sends that would meet the same limit wait too:

- the scheduler sends no due item to a channel, or to a channel with the
  same credential (two channels whose `credential` field holds the same
  `credential:NAME`; a channel with an empty `credential`, such as a
  folder, shares with none), while one of its items waits; the due item stays
  `pending` and nothing in the store changes;
- a new `post publish` to such a channel is `QUOTA_REACHED` before
  anything is sent, its hint naming the time; `--at` and `--next-slot`
  are not refused.

The wait of a channel is read from its waiting items (the latest
`wait_until`); there is no separate record.

## Limits and the checks before sending

| Check | Rule | Error |
|---|---|---|
| Item state | `schedule retry` takes a `waiting` item, and a `failed` item that ended on a slow-down at the cap: its last part (the first not `sent`) is `failed` with `waits` at 5 or more. `waits` is cleared by any other outcome, so it marks only a slow-down ending | `SCHEDULE_NOT_PENDING` for `pending`, `done`, `cancelled`, `running`, and for every other `failed` item (a refused token, a wrong text, a part `not_sent`) |
| A lost answer | An item whose last part is `unknown` is never retried; this check runs before the item state check | `CONFIRM_REQUIRED`, hint `post publish NAME --to CHANNEL --resume` |
| Too early | `wait_until` not yet passed; checked again in the store write that claims the item, as a scheduler round may have left a new wait since | `QUOTA_REACHED`, hint with the time; the item stays waiting |
| Changed post | The post's digest differs from `sent_digest` (single post) or `parts_digest` (chain) | `CONFIRM_REQUIRED`, as `--resume` |
| Protected channel | The item's `approved` digest must still match, as the scheduler checks today (`unapproved`). A send-now to a protected channel (a person's `post publish --yes` with no time flag) records `approved` on its item too, as `addItems` does for `--at`; today only `addItems` and `schedule edit` set it, so a waiting send-now would fail the scheduler's check | `PROTECTED_CHANNEL` |
| Quota pre-checks | The Threads quota read, the LinkedIn day count and the Facebook and Instagram usage run again before the retry, as before any send | `QUOTA_REACHED`, the item stays waiting with the new time |
| Mastodon held by the server | An item with `held_by: server` never waits locally; the server schedules it | none |

## Errors

No new code.

| Case | Code | Exit |
|---|---|---|
| A send refused with slow-down (the item waits) | `QUOTA_REACHED` | 5 |
| `schedule retry` before `wait_until` | `QUOTA_REACHED` | 5 |
| The 5th slow-down in a row (the item fails) | `QUOTA_REACHED` | 5 |
| `schedule retry` on an `unknown` send | `CONFIRM_REQUIRED` | 6 |
| `schedule retry` on an item that is not waiting | `SCHEDULE_NOT_PENDING` | 8 |
| `schedule retry` on a failed item after the cap, by an agent | `NEEDS_PERSON` | 6 |
| No item has the ID | `SCHEDULE_NOT_FOUND` | 3 |

Section 8 of [command-structure-v1.md](command-structure-v1.md): the
`QUOTA_REACHED` row widens to "the network asked to slow down, or a
quota or call budget is used up for now", and names Telegram, Mastodon
and Bluesky. A Threads throttle moves from `REMOTE_REFUSED` to
`QUOTA_REACHED`.

The JSON error of a slow-down carries `wait_until` beside `code` and
`hint` (a new field, allowed inside contract 2).

Reasons follow [message-style.md](message-style.md): who asked, and
until when. Examples: "Telegram asked to wait 37 seconds", "Mastodon's
limit resets at 09:05", "Meta throttles this Page for about 12 minutes",
"LinkedIn's daily limit resets at midnight UTC", "Instagram's publishing
limit for 24 hours is reached; trying again in 1 hour".

## Who may run it

`schedule retry` sends, so it follows the rows of `post publish` in section 6
of [command-structure-v1.md](command-structure-v1.md):

| Command path | Agent | Person |
|---|---|---|
| `schedule retry` to a channel that is not protected | allowed | allowed |
| `schedule retry` with a protected channel | refused | `--yes` (the `approved` digest must still match) |
| `schedule retry` on a failed item after the cap | refused | allowed |

A retry never sends an `unknown` part, so it needs no check after a lost
answer and no `--resume`.

## Security

| Boundary | Rule |
|---|---|
| Network values | `Retry-After`, `X-RateLimit-Reset`, `ratelimit-reset`, `retry_after` and the usage header are untrusted: capped in size, parsed as digits or a date only, clamped between 30 seconds and 24 hours. A hostile or broken server can delay a post by at most a day per wait and five waits in all |
| Reasons | The reason is written by Kongkow from the parsed numbers; the network's message goes through the existing cleaning (`graphError`, `hide`, `cleanFeedText`) and never carries a token |
| Lost answers | Only a complete answer can make a wait; a timeout or a cut body stays `unknown` (test 2). This is the line that keeps a live post from going out twice |
| Protected channels | The scheduler and `schedule retry` check the `approved` digest as today; an agent's `--yes` does not count |
| Load | The scheduler sends at most one waiting item per channel per round, and none while a sibling waits, so a throttled account is not hit again in a loop |

## Scheduling

Each round, before the due pending items:

1. Pick `waiting` items whose `wait_until` has passed, oldest first, at
   most one per channel (and per credential). These go before the due
   pending items of the round: in the round where a channel's wait ends,
   its waiting item is sent and that channel's (and its credential's)
   pending items wait one more round.
2. Claim each as `runItem` claims a pending one: `waiting` to `running`
   in one store write, so two schedulers cannot both send it
   (`SCHEDULER_RUNNING` keeps one per home anyway).
3. Run the same checks as for a pending item: credential test, protected
   approval, text length, and the post's digest against what was sent.
   A changed post fails the item for a person.
4. Send through `SendOnce`. Outcomes: `done`, `waiting` again (new time,
   `waits` + 1), `failed`, or `unknown` (then the lost-answer check runs
   as today, and never a retry).

Chains: a chain whose stopped part is `waiting` goes on from that part
with the part before as its parent, when every earlier part is `sent` and
`parts_digest` still matches. This is the one exception to "The scheduler
never resumes" in [thread-chains.md](thread-chains.md); that rule was
about parts that may be live, and a waiting part is known not to be.
A chain with an `unknown` part still waits for a person.

A pending item whose due time falls inside a channel's wait stays
`pending`. It goes on the round after the one that sends the channel's
waiting item, so the network sees one send at a time after a wait.

## Code shape for the builder

- `internal/dest/wait.go`: `slowDown` (code, `Until`, `Reason`),
  `WaitOf(err) (time.Time, bool)`, the header and body readers
  (`retryAfter`, `mastodonReset`, `bskyReset`, `metaRegain`), the
  backoff with its spread, and the clamp. One table: provider to signal
  and wait source.
- Each error mapper returns `*slowDown` in place of today's
  `QUOTA_REACHED` refusal for the signals above. `graphDo` keeps the
  answer headers on a refusal too (today only on success, through
  `r.header`), so the mappers can read the usage header. `rawCall` and
  `tgCall` pass the status and headers to a small mapper instead of the
  plain `refused`.
- Kongkow's own pre-checks (`CallsReached`, `canWrite` at 95%, the
  Threads quota read) return `*slowDown` too, with their own time.
- `partFailure`: `*slowDown` first, to `store.PartWaiting`.
- `internal/store/store.go`: the item status `waiting` and the part
  status `waiting`; on `Part` two fields, `wait_until` and `waits`.
- `internal/cli/retry.go`: `schedule retry ID`, using `sendItem` (single post)
  or `runChain` (chain) as the scheduler does; the person/agent rows in
  the section 6 table and its test.
- `internal/cli/schedule.go`: the waiting step of each round, the channel
  wait in `runDue`, `--status waiting` in `schedule list`.
- `applyResult`: a `*slowDown` makes the item `waiting`, not `failed`.
- No new dependency.
- Docs in the same pull request: section 5.3 (`schedule retry`), 5.4
  (`waiting`, and the sentence "it is never retried silently" becomes
  "a failure is never retried; a slow-down waits and is sent at its
  time"), 6, 7 (`status` gains `waiting`, `parts` gains `wait_until` and
  `waits`), 8, the agent skill's publish notes, the README, and
  [thread-chains.md](thread-chains.md) "The scheduler never resumes".

## Store change

None in the format. The new item status, the new part status and the two
part fields are additive JSON fields; the store stays at format 4, and
no migration step runs.

- Items that failed with `QUOTA_REACHED` before this change stay `failed`:
  their wait time was never kept.
- No released kongkow reads format 4 (see "Decisions"), so no older
  binary meets a waiting item.

## Tests the builder writes

Stand-in servers as today; no test calls a network. Each stand-in cites
the doc it mimics in a comment.

1. Each network's slow-down signal (table "Per network") makes the item
   `waiting`, `QUOTA_REACHED`, exit 5, with `wait_until` from the right
   source, and exactly one request.
2. A 429 whose body is cut, or a timeout after the request went out,
   ends `unknown` and `TIMEOUT`, never `waiting`.
3. A 5xx without `Retry-After`, a 400, and Instagram 2207051 end
   `failed`, not `waiting`.
4. Time parsing: `Retry-After` as seconds and as an HTTP date; a date in
   the past; a negative, non-digit, 65-byte or overflowing value (ignored,
   backoff used); `ratelimit-reset` as a Unix time and as seconds;
   `X-RateLimit-Reset` as ISO 8601; Meta minutes 0, 12, 5000 (clamped);
   Telegram `retry_after` 37 (37 seconds plus the margin) and 0 (the
   30-second floor); 86,401, -5, 1.5 and "37" are ignored and the backoff
   is used.
5. Clamp: a time under 30 seconds becomes 30; over 24 hours becomes 24
   hours and the reason says so.
6. Backoff: 5, 10, 20, 40, 80 minutes, within the 10% spread; the 1-hour
   floor for Instagram 2207042 and the Threads quota; the 6-hour cap.
7. Cap: the 5th slow-down in a row ends `failed`; a person's `schedule retry`
   grants 5 more; an agent's gets `NEEDS_PERSON`.
8. `schedule retry`: before `wait_until` gives `QUOTA_REACHED` and no
   request; after it sends once; a `failed` item whose last part is
   `failed` with `waits` 5 is sent by a person; on `pending`, `done`,
   `cancelled`, `running`, and on a `failed` item that ended otherwise (a
   refused token, `POST_TOO_LONG`, a part `failed` with `waits` 0 to 4,
   a part `not_sent`) gives `SCHEDULE_NOT_PENDING`; on an `unknown` last
   part gives `CONFIRM_REQUIRED` and no request.
9. `schedule retry` on a protected channel: an agent is refused; a person
   needs `--yes`; a changed post after approval is `PROTECTED_CHANNEL`.
10. A changed post since the send gives `CONFIRM_REQUIRED`.
11. Scheduler: a waiting item is sent at the first round after
    `wait_until`, not before; two schedulers racing claim it once.
12. Scheduler: while one item of a channel waits, a due pending item of
    that channel and of a channel with the same credential is not sent
    and stays `pending`.
13. Handles: Bluesky reuses the `rkey`; Mastodon sends a new key; Threads
    publishes the saved container within 24 hours and makes a new one
    after; Instagram reads the container status first.
14. Chain: part 3 of 5 on Mastodon gets a 429; the item waits; the
    scheduler goes on at part 3 with part 2 as parent; a chain with an
    `unknown` part is not touched.
15. LinkedIn: a 429 with Kongkow's count at its budget waits until the
    next midnight UTC; with the count under budget it uses the backoff.
16. Pre-checks: Threads quota full, LinkedIn day count full, Facebook
    usage at 95%, during a scheduler round, make the item `waiting`
    with their time; the same at `post publish` without an item stays a
    plain `QUOTA_REACHED` before anything is sent.
17. Output: `schedule list --status waiting`, `post show`, the JSON
    error's `wait_until`, the reason text per network; no token in any
    of them.
18. Section 6: the person/agent table names `schedule retry` (the existing
    test that walks every command path).
19. Protected send-now: a person's `post publish --yes` with no time flag
    to a protected channel gets a 429; the item is `waiting` with
    `approved` set; the scheduler sends it after `wait_until` without
    `PROTECTED_CHANNEL`; a post changed in between is refused.
20. Order after a wait: in the round where a channel's `wait_until`
    passes, its waiting item is sent and its due pending item (and one on
    a channel with the same `credential`) is sent the round after; a
    channel with an empty `credential` is not held by another's wait.

## Left out, and why

| Left out | Why |
|---|---|
| Waiting inside the command (sleep, then send) | A command that blocks for minutes surprises scripts and agents; the scheduler and `schedule retry` cover it |
| A retry of any `failed` item | A failed item may be a refused token or a wrong text; only a clear slow-down is known safe to send again unchanged |
| `--now` to skip the wait | The network would refuse again and count it against the account |
| Reading Instagram `content_publishing_limit` for an exact time | The window is a moving 24 hours with no reset time; the read costs a call and gives no date |
| A separate per-channel wait record | The wait is read from waiting items, so no new store shape |
| Retrying a lost answer | The idempotent publish design decides those; a retry would risk a second copy |

## Decisions

- Command place: `schedule retry ID`. It takes an item ID like the other
  `schedule` verbs (section 1 of the command structure); `post` verbs
  take a post NAME. Section 5 lists it under `schedule`.
- No format step. Format 4 comes with the parts step in the same
  release, so no released kongkow reads a format 4 store; a waiting item
  is never seen by an older binary.
- `waiting` is a new `status` value inside contract 2; the release notes
  name it.
- A publish-now item that waits is sent by the scheduler at its time
  without a new word from the person; the output says so and names
  `schedule remove ID` as the way out.

## Not verified

- Telegram: the Bot API names `retry_after` in `ResponseParameters`; that
  it comes with `error_code` 429 and HTTP status 429 is common use, not
  stated on the parts read. The page was read in part (characters
  0 to 100,000 and 200,000 to 400,000).
- Mastodon: the format of `X-RateLimit-Reset` is not stated ("Timestamp");
  the HTTP status when a limit is passed is not stated on the page; the
  page was last updated 2022-11-20. Whether a server sends `Retry-After`
  is not stated. What a server keeps for an `Idempotency-Key` whose send
  it refused is not described.
- Bluesky: the rate-limit page names no header and links an IETF draft;
  the names `ratelimit-reset` and its unit (seconds from now or a Unix
  time) are not stated. The `docs.bsky.app` page redirected and rendered
  empty; the text was read from the docs repository on GitHub.
- Meta: `estimated_time_to_regain_access` is documented for
  `X-Business-Use-Case-Usage`; whether Threads answers send that header
  is not stated. Threads code 341 as a throttle comes from Kongkow's
  current mapper, not from a page read on the day. The Graph page was
  served in Indonesian; the field names and units match the English
  names.
- Instagram: the content publishing page gives two limits (100 and 50
  posts per 24 hours); the fields of `content_publishing_limit` were not
  read.
- LinkedIn: whether a 429 carries `Retry-After` is not stated; the
  "infrastructure protection" 429 has no stated length.
- All networks: the 5-minute first wait, the doubling, the 6-hour cap and
  the cap of 5 are Kongkow's choices, not a network's advice.

## Depends on

`internal/dest/send.go` (`SendOnce`), `internal/dest/chain.go`
(`partFailure`, `PublishChain`), `internal/dest/graph.go` (`graphDo`,
`graphError`), `internal/dest/facebook.go` (`facebookError`,
`parseUsage`, `canWrite`), `internal/dest/instagram.go`
(`instagramError`), `internal/dest/threads.go` (`threadsError`, the
quota read), `internal/dest/linkedin.go` (`linkedinError`,
`CallsReached`, `linkedinTake`), `internal/dest/social.go` (`rawCall`),
`internal/dest/telegram.go` (`tgCall`), `internal/dest/check.go`,
`internal/store/store.go` (`Item`, `Part`, the status constants),
`internal/cli/post.go`, `internal/cli/schedule.go` (`runDue`, `runItem`,
`applyResult`, `unapproved`), `internal/cli/lost.go` (`isUnknown`,
`sendItem`), `docs/design/idempotent-publish.md`,
`docs/design/thread-chains.md`, `docs/design/command-structure-v1.md`
sections 5, 6, 7 and 8.
