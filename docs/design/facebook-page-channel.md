# Facebook Page channel (design)

Status: spec, not built. Live proof waits for the account holder's Page.
Read against Meta's Graph API and Messenger Platform docs on 2026-12-27.
Issue: #101.

## Problem and goal

A person who posts to Mastodon, Bluesky, Threads and LinkedIn with
Kongkow also wants the same post on a Facebook Page they manage, now or
at a set time, and wants to read that Page's feed and answer its
messages, without a browser and without a hosted service between them
and Meta. Meta's Graph API lets a Page be managed through the person's
own Meta developer app. An app gets Standard Access to every permission
without App Review, and Standard Access works for "app users who have a
role on the requesting app"
([Access levels](https://developers.facebook.com/docs/graph-api/overview/access-levels)).
So each person brings their own app (the same Meta app as Threads may be
used), and Kongkow keeps a Page access token in its vault, as it does for
the other networks.

Version one:

- publish a Page post (text, a link, up to 4 images) now or scheduled;
- `feed`: read the Page's feed (its own posts, visitor posts and public posts that tag it);
- `messages` and `reply`: read the Page's Messenger conversations and
  answer one inside Meta's 24-hour window;
- `test`, `info`, and the checks and guards every channel already has.

Left out, with reasons, at the end. Every call below is one Meta
documents; nothing is scraped, no private endpoint is used, and no
browser session is automated.

## What the person does

### Once: the Meta app and the token

Kongkow cannot do these steps; `kongkow channel facebook add --help`
lists them and links the Meta pages.

1. Create a Meta app (Business type) or reuse the Threads app, and add
   the permissions `pages_show_list`, `pages_read_engagement`,
   `pages_manage_posts`, `pages_read_user_content`, and, for messages,
   `pages_manage_metadata` and `pages_messaging`
   ([Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/),
   [Conversations](https://developers.facebook.com/docs/messenger-platform/conversations)).
2. Be an admin or a person with the tasks `CREATE_CONTENT`, `MANAGE`,
   `MODERATE` and `MESSAGING` on the Page, and hold a role on the app
   ([Pages API, Posts](https://developers.facebook.com/docs/pages-api/posts)).
3. Generate a short-lived user access token for the app with those
   permissions in the Graph API Explorer.

What Standard Access covers, and the step that is the account holder's:

| Need | Standard Access (no review) | Advanced Access |
|---|---|---|
| Post to the Page, read its feed | Works for a person with a role on the app and the Page | Not needed |
| Read conversations with people who have no role on the app, Page or business | No: "You need Advanced Access to read conversations with people who don't have a role" ([Conversations](https://developers.facebook.com/docs/messenger-platform/conversations)) | Needed: Business Verification and, "in some cases additional App Review", plus a yearly Data Use Checkup ([Access levels](https://developers.facebook.com/docs/graph-api/overview/access-levels)) |

So `messages` and `reply` work with Standard Access only for test
conversations with role holders. Reading real visitors' messages needs
the account holder to request Advanced Access for `pages_messaging` in
the App Dashboard. The pages read name no fee for either access level.
Kongkow does not do or automate that request.

### The commands

```
kongkow credential token add NAME --provider facebook --exchange --page PAGE_ID
kongkow credential token edit NAME --exchange --page PAGE_ID
kongkow channel facebook add NAME --credential NAME [shared flags]
kongkow channel facebook test NAME
kongkow channel facebook info NAME
kongkow channel facebook feed NAME [--limit N] [--cursor CURSOR]
kongkow channel facebook messages NAME [--conversation ID] [--limit N] [--cursor CURSOR]
kongkow channel facebook reply NAME --conversation ID --text TEXT
kongkow post publish NAME --to CHANNEL [--at TIME | --next-slot] [--dry-run]
```

- `credential token add --provider facebook --exchange --page PAGE_ID`
  reads the short-lived user token hidden, then the app ID and the app
  secret, hidden. It swaps the user token for a long-lived one, asks
  `/me/accounts` for the Page with that ID, and stores only that Page's
  access token. The user tokens and the app secret are held in memory for
  those two requests and never written. `--page` is required: one
  credential is one Page. Person only, as every credential command.
- The credential is tied to the host `graph.facebook.com`, so the vault
  refuses to hand it to any other host (`ResolveFor`).
- `channel facebook add` takes `--credential` (required, kind `token`,
  provider `facebook`). It calls `/me` once with the Page token and
  stores the Page ID and name on the channel as `page`. Shared flags as
  every provider: `--slots`, `--protected`, `--signature`, `--notes`,
  `--tags`. With `--credential` it is person only.
- `feed`, `messages` and `reply` follow [read-feed.md](read-feed.md) and
  [direct-messages.md](direct-messages.md): same `--limit` (1 to 40,
  default 20), same `--cursor` rule, same output fields, same cleaning of
  text, same `untrusted: true`. `feed` here means the Page's feed edge,
  not a home timeline: a Page has none in the API. Meta documents that
  `/{page-id}/feed` returns posts "published by this Page, visitors to
  this Page, and public posts that tagged the Page"
  ([Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/)).
  Kongkow keeps `/feed` because `/{page-id}/posts` (own posts only) has
  no reference page that could be confirmed in v27.0. Each item gets
  `by_page: true` when `from.id` is the channel's Page ID, else `false`;
  every item, the Page's own included, stays `untrusted: true`, and
  visitor text is cleaned the same way. Unpublished posts are left out
  by `is_published`.
- `channel facebook remove`, `rename`, `list` and `show` work as for
  every provider. Nothing on Facebook changes.

### Examples of output

`kongkow channel facebook test news`:

```
ok      news  facebook  Example Page
page    123456789012345
token   Page token, no expiry date (Meta may still invalidate it)
scopes  pages_manage_posts, pages_messaging, pages_read_engagement, ...
usage   3% of the Page's 24-hour call budget (from Meta's header)
```

`kongkow channel facebook info news`:

```
account          Example Page
text_limit       none documented
images           4
image_bytes      4194304
api_version      v27.0
usage            3% (call_count), 1% (total_time), 1% (total_cputime)
```

`kongkow post publish launch --to news --dry-run` with two images:

```
channel  news (facebook)
text     Our new release is out. https://example.com/notes
detail   2 images, uploaded unpublished then attached to one post;
         Facebook makes no link preview for a post with images
would    send now
```

A dry run sends nothing to Meta.

`kongkow channel facebook reply news --conversation t_1234 --text "Thanks"`
when the person's last message is older than 24 hours fails with
`REPLY_WINDOW_CLOSED` before any write.

## API calls

Base `https://graph.facebook.com/v27.0`, the version Meta's reference
pages show on 2026-12-27. The version is a constant in the code and
changes only in a Kongkow release.

The Page token goes in an `Authorization: Bearer TOKEN` header, not the
`access_token` parameter, so it is never part of a URL (whether every
call accepts the header is in "Not verified").
The token exchange cannot avoid the query (see the table); that one
request's URL is never printed and its transport errors are rewritten to
the host and the error kind, as for Threads.

| Step | Request | Answer used | Source |
|---|---|---|---|
| Exchange (user) | `GET /oauth/access_token?grant_type=fb_exchange_token&client_id=APP&client_secret=SECRET&fb_exchange_token=SHORT` | `access_token`, `expires_in` | [Get long-lived tokens](https://developers.facebook.com/docs/facebook-login/guides/access-tokens/get-long-lived) |
| Page token | `GET /me/accounts?fields=id,name,access_token,tasks`, bearer the long-lived user token | the entry whose `id` is `--page`: `access_token`, `name`, `tasks` | same ("Long-lived Page token") |
| Token facts | `GET /debug_token?input_token=TOKEN`, bearer the same token | `data.is_valid`, `data.expires_at` (0 for a Page token), `data.scopes` | [Debug access token](https://developers.facebook.com/docs/facebook-login/guides/access-tokens/debugging) (not confirmed, see the end) |
| Who am I | `GET /me?fields=id,name` with the Page token | `id`, `name` | Graph API `/me` on a Page token (not confirmed) |
| Upload one image | `POST /{page-id}/photos`, `multipart/form-data` with the file as `source`, `published=false` | `id` (the photo) | [Page photos reference](https://developers.facebook.com/docs/graph-api/reference/page/photos/) |
| Post | `POST /{page-id}/feed` with `message`, `link` (only without images), `attached_media[i]={"media_fbid":"ID"}` for each image | `id` (the post) | [Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/), [Page photos reference](https://developers.facebook.com/docs/graph-api/reference/page/photos/) |
| Live link | `GET /{post-id}?fields=permalink_url` | `permalink_url` | [Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/) |
| Feed | `GET /{page-id}/feed?fields=id,message,created_time,permalink_url,from,is_published&limit=N&after=CURSOR` | `data[]`, `paging.cursors.after` | same |
| Conversations | `GET /{page-id}/conversations?platform=messenger&fields=id,updated_time,participants,unread_count&limit=N` | `data[]`, `paging.cursors.after` | [Conversations](https://developers.facebook.com/docs/messenger-platform/conversations) (`participants`, `unread_count` not confirmed) |
| Messages | `GET /{conversation-id}?fields=messages{id,created_time,from,to,message}` | the 20 newest messages | same |
| Reply | `POST /{page-id}/messages` JSON `{"recipient":{"id":PSID},"messaging_type":"RESPONSE","message":{"text":TEXT}}` | `recipient_id`, `message_id` | [Send messages](https://developers.facebook.com/docs/messenger-platform/send-messages) |

Decode every answer into a typed struct with a byte cap (64 KiB; the
photo upload answer included) and read IDs as strings. A Page, photo
and PSID ID must match `^[0-9]{1,32}$`, a post ID
`^[0-9]{1,32}_[0-9]{1,32}$`, a conversation ID
`^t_[A-Za-z0-9_-]{1,128}$` (form not confirmed; anything with `/`, `.`,
`?` or `%` is refused regardless), or the answer is refused before the
ID goes into a path or a body.

### The publish sequence

1. The Page ID from the channel (`page`).
2. The usage header of the last answer, or `/me` when none is fresh:
   refuse before any write when Meta's usage is at 95 or more (see
   "Limits").
3. For each image, in post order: `POST /{page-id}/photos` unpublished.
   Each returns a photo ID. Unpublished photos are kept "for about
   24 hours" and then deleted
   ([Page photos reference](https://developers.facebook.com/docs/graph-api/reference/page/photos/)),
   so nothing visible exists yet.
4. `POST /{page-id}/feed` once.
5. `permalink_url` for the result's `url`. A failure here keeps the send
   `ok`, with a `warning`, and the link built as
   `https://www.facebook.com/POST_ID`
   ([Pages API, Posts](https://developers.facebook.com/docs/pages-api/posts)).

Meta documents no idempotency key for `POST /{page-id}/feed`. Step 4 is
never resent by Kongkow: a timeout or a connection lost after the
request was written fails the item with `TIMEOUT` and the hint "the post
may be on the Page; run kongkow channel facebook feed NAME before you
publish again". A person decides. Steps 1 to 3 create nothing visible,
so a failure there is safe to retry by publishing again; the leftover
unpublished photos expire on Meta's side.

Meta's own `scheduled_publish_time` is not used: the pages read disagree
on its range (10 minutes to 30 days in the Posts guide, to 75 days in
the feed reference), and Kongkow's scheduler already holds every other
network's items.

## Limits and the checks before sending

Every check runs for every channel in `--to` before anything is sent, as
`post publish` does today. One failing channel stops the command.

| Limit | Value | Kongkow checks | Error |
|---|---|---|---|
| Text | No limit in the pages read; the feed reference names only `message` and truncation of link `name` and `description` ([Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/)) | None locally; `info` says "none documented"; a refusal maps as below | `REMOTE_REFUSED` |
| Text or link | "You must provide either `link` or `message`" (same page) | A post with neither and no image is refused | `USAGE` |
| Link | A link Meta cannot see fails the post (same page) | Not checked: Meta fetches it, not Kongkow | `REMOTE_REFUSED` |
| Images per post | Not stated; `attached_media` is a list | Kongkow's post holds at most 4 (`maxImages`) | `MEDIA_NOT_ALLOWED` |
| Image file | .jpeg, .bmp, .png, .gif, .tiff, at most 4 MB ([Page photos reference](https://developers.facebook.com/docs/graph-api/reference/page/photos/)) | Sniffed type `image/jpeg`, `image/png` or `image/gif`; size at most 4 MiB. WebP is refused for Facebook | `MEDIA_NOT_ALLOWED` |
| Calls | Page token calls: "4800 * Number of Engaged Users" per rolling 24 hours, reported in `X-Business-Use-Case-Usage` as percentages ([Rate limiting](https://developers.facebook.com/docs/graph-api/overview/rate-limiting)) | Read the header on every answer; at 80 or more `info` and the send carry a `warning`; at 95 or more no write is sent | `QUOTA_REACHED` |
| Messages read | Only "the 20 most recent messages in the conversation" have details ([Conversations](https://developers.facebook.com/docs/messenger-platform/conversations)) | `messages --conversation` returns at most 20; `--limit` above 20 is clamped with a `warning` | |
| Feed read | `limit` at most 100; about 600 ranked posts a year ([Page feed reference](https://developers.facebook.com/docs/graph-api/reference/page/feed/)) | `--limit` 1 to 40, as every `feed` | `USAGE` |
| Reply window | `RESPONSE` "must be sent during the standard messaging window", 24 hours in most cases ([Send messages](https://developers.facebook.com/docs/messenger-platform/send-messages), [Policy](https://developers.facebook.com/docs/messenger-platform/policy/policy-overview)) | Read the conversation first; when the newest message from the other person is 24 hours old or more, nothing is sent | `REPLY_WINDOW_CLOSED` (new) |

The 7-day window after a click-to-Messenger ad is not used: Kongkow
cannot see which ad opened a conversation, so it keeps the 24-hour rule,
which can only refuse early.

## Images

Facebook takes an upload, so no `--media-base` is needed
(`uploadsMedia` is true). Each image goes as `multipart/form-data` to
`/{page-id}/photos` with the Page token in the header, to the same host;
no upload URL comes back from Meta, so no second host is involved.
Facebook removes location metadata itself (same page); Kongkow sends the
file's bytes as they are, the same bytes the approval digest covers.

A post with images sends no `link`: Facebook makes a link preview only
for a post built from `link`. The link stays in the text. `--dry-run`
says so in `detail`. On a text post with a link, Kongkow sends the first
link as `link` so the post gets Meta's preview, and `--dry-run` says so.
`--no-card` turns this off here as on Bluesky: no `link` is sent and the
link stays in the text only.

Alt text is not sent: the photo reference read names no alt text field
for upload (see "Not verified").

## Token lifetime

Facts from [Get long-lived tokens](https://developers.facebook.com/docs/facebook-login/guides/access-tokens/get-long-lived):
a long-lived user token "generally lasts about 60 days"; a Page token
got with it does "not have an expiration date", though tokens can still
"expire or are invalidated under certain conditions" (a password change,
a removed role, a removed app).

- Only the Page token is stored. `ExpiresAt` stays empty; no refresh
  exists or is needed.
- `test`, `info` and the scheduler's credential test call `debug_token`;
  `is_valid: false` fails with `REMOTE_REFUSED` and the hint "the Page
  token was invalidated; run kongkow credential token edit NAME
  --exchange --page PAGE_ID".
- `doctor` warns when `debug_token` reports `data_access_expires_at`
  within 7 days (not confirmed for Page tokens; see the end).

## Errors

The shared Graph API error body is `{"error": {"message", "type",
"code", "error_subcode", "error_user_msg", "fbtrace_id"}}`
([Graph API, Handle errors](https://developers.facebook.com/docs/graph-api/guides/error-handling/)).
Kongkow decodes it through the same function as Threads (`threadsError`,
renamed `graphError` in the build, as both providers share it), keeps
`code`, `error_subcode` and a cleaned `message` (control characters out,
the tokens and app secret replaced by `hide`, through `scrubErr`), and
maps, codes before type:

| Meta answer | Kongkow code | Hint |
|---|---|---|
| No answer, refused connection, DNS failure | `CONNECT_FAILED` | |
| No answer in time (30 seconds per call, 120 for a photo upload) | `TIMEOUT` | after the feed post, the hint above; never resent |
| `code` 190, or subcode 463 or 467 | `REMOTE_REFUSED` | "the Page token is invalid; run kongkow credential token edit NAME --exchange --page PAGE_ID" |
| `code` 80001, 32, 4, 17, 613 | `QUOTA_REACHED` | "Meta throttles this Page now; try again later" ([Rate limiting](https://developers.facebook.com/docs/graph-api/overview/rate-limiting)) |
| `code` 10 or 200 to 299 | `REMOTE_REFUSED` | names the permissions the app and token need; for messages, adds that people without a role on the app need Advanced Access |
| `code` 324 | `MEDIA_NOT_ALLOWED` | "Meta refused the image file" ([Page photos reference](https://developers.facebook.com/docs/graph-api/reference/page/photos/)) |
| `code` 100 | `REMOTE_REFUSED` | the cleaned message |
| Reply refused for the window (code 10, subcode 2018278) | `REPLY_WINDOW_CLOSED` | the local check should have caught it (subcode not confirmed) |
| Any other non-2xx | `REMOTE_REFUSED` | the cleaned message and the HTTP status |

New code, added to section 8 of
[command-structure-v1.md](command-structure-v1.md) and to `schema`:

| Code | Exit | When |
|---|---|---|
| `REPLY_WINDOW_CLOSED` | 6 | the network allows a reply only within a time window, and it has passed; a local policy check before any write, as `PROTECTED_CHANNEL` |

`fbtrace_id` goes into `detail` of a failed result, never anything from
the request.

## Security

| Boundary | Rule |
|---|---|
| The Page token | Only in the vault, tied to provider `facebook` and host `graph.facebook.com`. Read through `needLogin` right before a call. Sent only in the `Authorization` header to that host, never in a URL, an argument, a log line, an error, `--dry-run` output or an agent's view |
| The user tokens and app secret | Read hidden, used for the exchange and `/me/accounts` over TLS, then dropped. Never stored. The exchange URL holds them by Meta's definition: never printed, transport errors rewritten to host and error kind, `scrubErr` given all three values |
| Hosts | Every call goes to `graph.facebook.com` only: the base is a constant (a variable for tests, set only from `_test.go`), `CredentialHost` returns it, and a redirect is not followed |
| Answers | Typed structs, 64 KiB cap, IDs checked by pattern before they go into a path or a body, `permalink_url` must be https on `facebook.com` or `www.facebook.com` or it is dropped with a warning |
| Text read back | Feed posts, messages and names are untrusted: cleaned as feed text ([read-feed.md](read-feed.md), "Feed text is data"), `untrusted: true` |
| Agent guard | `channel facebook add` with a credential and edits of `--credential` and `--protected` are person only; a protected channel needs a person's `--yes` to publish or reply, and refuses an agent (`protectChannel`). `feed` and `messages` read only, so an agent may run them. `credential token add/edit --exchange` is person only |
| Logging | The audit log gets each sent or failed post and reply with the channel and the conversation, never the text |

## Scheduling

Every Facebook item is `held_by: local`: the scheduler sends it when
due, with this computer on, as for Threads and LinkedIn. It reads the
variant and signature when it sends, checks the image rules and the
usage header again, and tests the token. A failed item stays `failed`
and is not retried silently; a `TIMEOUT` after step 4 never is.

## Code shape for the builder

- `store.Facebook = "facebook"` with its own case in `Publish`, `Test`,
  `accountInfo`, `CredentialHost`, `publishLimits` (no text limit, 4,
  4 MiB), `uploadsMedia` (true) and `vault.KindFor` (`Token`). The
  provider list in `internal/cli/channel.go` and the `--provider` choices
  of `credential token add` get `facebook`; `--page` joins the flags of
  `--exchange`.
- One file `internal/dest/facebook.go` holds the calls above behind one
  entry point per command. The Graph error decoding and the bearer call
  helper move out of `threads.go` into one shared function both call,
  with tests that pin Threads' behaviour first (its own refactor commit).
- `feed`, `messages` and `reply` plug into the existing seams of
  `internal/dest/feed.go` and `messages.go` (`CheckReplyArgs`, `SendReply`); the
  closed verb list does not grow.
- New output fields (`page` on the channel; `by_page` on a feed item; `usage` from `test` and
  `info`; `warning` already exists) are added to
  `internal/cli/data-fields.json`, which the contract test reads.
- Docs in the same pull request: section 5.2 provider table, 5.5 kinds
  table, section 8 codes, the `channel facebook add --help` setup steps
  with the Advanced Access note, README channel list, the agent skill's
  channel list.

## Tests the builder writes

Stand-in servers are `httptest` servers that answer with the shapes
cited above; each stand-in body in `testdata` names the Meta page it
copies in a comment beside it. `facebookBase` points at them from
`_test.go`. No test calls Meta.

1. Text post with a link: calls in order (`/me` or usage, feed,
   permalink); the body has `message` with signature and `link` equal to
   the first link; result `url` is the permalink.
2. One image and four images: each photo upload is multipart with
   `published=false`; the feed body carries `attached_media[0..3]` in
   post order and no `link`.
3. The token, user token and app secret never appear in a request URL
   (outside the exchange), an error string, `--dry-run` output or a
   captured log; the stand-in fails the test when a non-exchange query
   holds `access_token`.
4. A stand-in that redirects any call to another host: no request
   reaches it, the call fails.
5. The feed post times out: the item fails with `TIMEOUT`, and the
   stand-in saw exactly one feed request.
6. Exchange: `--page` picks the right entry of `/me/accounts`; a page not
   in the list is `USAGE`; only the Page token is in the vault file.
7. Image rules: 4 MiB passes, 4 MiB plus one byte, WebP and a fifth
   image give `MEDIA_NOT_ALLOWED` with no request sent; GIF passes.
8. Usage header at 95 gives `QUOTA_REACHED` with no write; 80 gives a
   warning and sends.
9. `feed`: fields mapped, text cleaned, `next_cursor` from
   `paging.cursors.after`, a cursor with `/` refused before any call.
10. `messages`: conversations list with `platform=messenger`; a
    conversation returns at most 20 messages; `--limit 40` is clamped
    with a warning.
11. `reply`: newest message from the other side 23 hours old sends with
    `messaging_type=RESPONSE` and the PSID from `participants`; 24 hours
    or older gives `REPLY_WINDOW_CLOSED` and no POST, on a fake clock.
12. Agent guard: an agent's reply on a protected channel is
    `NEEDS_PERSON`; an agent's `feed` and `messages` work.
13. Error mapping: each row of the table above, from a stand-in body.
14. Non-matching IDs (a photo ID with a letter, a conversation ID with
    `/`) are refused before they reach a path.
15. Approval digest: an image changed after a person's yes holds the
    item, as on the other networks.

## Left out, and why

| Left out | Why |
|---|---|
| Video, reels, stories | Kongkow posts hold images only |
| More than 4 images | The post model caps at 4 for every network |
| Meta's `scheduled_publish_time` | The local scheduler covers it, and Meta's pages disagree on its range |
| Comments on Page posts (read, reply, hide) | Needs `pages_manage_engagement` and a comments model Kongkow does not have; a later step |
| Starting a conversation, message tags, the Human Agent tag | A Page may write only inside the window it was given; tags have approved uses only and misuse can restrict the Page ([Policy](https://developers.facebook.com/docs/messenger-platform/policy/policy-overview)) |
| Instagram messages through the same endpoint | Needs an Instagram account and an app "owned by a verified business"; its own channel |
| Personal profiles and Groups | No official API to post as a person or to a group on the pages read; not built |
| Insights, call-to-action buttons, mentions, targeting | No counterpart in Kongkow's post today |
| Pages the person does not manage | Need Page Public Content Access; not the job of a posting tool |
| Editing or deleting posts | Kongkow does not edit or delete live posts on any network |
| An automatic resend after a timeout | No idempotency key; a resend could post twice |
| An OAuth redirect flow in Kongkow | Needs a registered redirect and a local web server; the Explorer token plus `--exchange` does the same for a person with a role on their own app |
| `appsecret_proof` | Would need the app secret stored; Kongkow stores only the Page token. The app must leave "Require App Secret" off |
| Advanced Access and Business Verification | Steps in the App Dashboard that only the account holder can take |

## Not verified in Meta's docs

- A length limit for a Page post's `message`: none in the pages read.
- The upper number of `attached_media` items per post.
- That `/debug_token` and `/me/accounts` accept the token in the
  `Authorization` header, and the debug page's exact address: the
  builder checks both once by hand before release, and falls back to the
  exchange's URL rules if the query is needed.
- That `/me` with a Page token returns the Page's `id` and `name`.
- The `participants` and `unread_count` fields on a conversation, and
  the `t_` form of conversation IDs.
- The subcode Meta sends for a reply outside the window (2018278 is
  used from memory of the Messenger error list, not from a page read
  today).
- The `is_published` field on feed items, used to leave out unpublished
  posts; if Meta does not return it, every item is treated as published.
- Whether `data_access_expires_at` applies to Page tokens.
- An alt text parameter on photo upload.
- The range of `scheduled_publish_time` (30 days in one page, 75 in
  another); Kongkow does not use it.
- Whether Standard Access reads feed comments and names of people
  without a role on the app; the feed reference says "user info is
  omitted" without a Page token, and Kongkow uses one.

## Depends on

`internal/dest/social.go` (`needLogin`, `CredentialHost`,
`publishLimits`, `CheckLength`), `internal/dest/media.go`
(`uploadsMedia`, `loadImages`, `maxImages`), `internal/dest/threads.go`
(`threadsError`, `threadsDo`), `internal/dest/redact.go` (`scrubErr`),
`internal/dest/feed.go`, `internal/dest/messages.go`,
`internal/dest/info.go`, `internal/vault/vault.go` (`KindFor`),
`internal/cli/credential.go` (`binding`), `internal/cli/channel.go`
(`providers`), `internal/cli/common.go` (`protectChannel`),
`internal/cli/doctor.go`, `internal/cli/schedule.go` (`approval`,
`runItem`).
16. A `permalink_url` on a host other than `facebook.com` or
    `www.facebook.com`, or on http, is dropped with a warning.
17. `debug_token` answering `is_valid: false` fails `test` with
    `REMOTE_REFUSED` and the `--exchange --page` hint, before any write.
18. The permalink call fails after a good post: the send stays `ok`, with
    a warning and `url` `https://www.facebook.com/POST_ID`.
19. `feed` with a visitor post: it has `by_page: false`, cleaned text and
    `untrusted: true`; an unpublished post is left out.

## Left out, and why

| Left out | Why |
|---|---|
| Video, reels, stories | Kongkow posts hold images only |
| More than 4 images | The post model caps at 4 for every network |
| Meta's `scheduled_publish_time` | The local scheduler covers it, and Meta's pages disagree on its range |
| Comments on Page posts (read, reply, hide) | Needs `pages_manage_engagement` and a comments model Kongkow does not have; a later step |
| Starting a conversation, message tags, the Human Agent tag | A Page may write only inside the window it was given; tags have approved uses only and misuse can restrict the Page ([Policy](https://developers.facebook.com/docs/messenger-platform/policy/policy-overview)) |
| Instagram messages through the same endpoint | Needs an Instagram account and an app "owned by a verified business"; its own channel |
| Personal profiles and Groups | No official API to post as a person or to a group on the pages read; not built |
| Insights, call-to-action buttons, mentions, targeting | No counterpart in Kongkow's post today |
| Pages the person does not manage | Need Page Public Content Access; not the job of a posting tool |
| Editing or deleting posts | Kongkow does not edit or delete live posts on any network |
| An automatic resend after a timeout | No idempotency key; a resend could post twice |
| An OAuth redirect flow in Kongkow | Needs a registered redirect and a local web server; the Explorer token plus `--exchange` does the same for a person with a role on their own app |
| `appsecret_proof` | Would need the app secret stored; Kongkow stores only the Page token. The app must leave "Require App Secret" off |
| Advanced Access and Business Verification | Steps in the App Dashboard that only the account holder can take |

## Not verified in Meta's docs

- That `POST /{page-id}/feed`, `POST /{page-id}/photos` and
  `POST /{page-id}/messages` accept the token in an
  `Authorization: Bearer` header: Meta's examples pass `access_token`;
  the builder tries the header once by hand before release.
- That `/{page-id}/posts` exists in v27.0 and returns only the Page's
  own posts: its reference address shows only the feed edge.
- A length limit for a Page post's `message`: none in the pages read.
- The upper number of `attached_media` items per post.
- That `/debug_token` and `/me/accounts` accept the token in the
  `Authorization` header, and the debug page's exact address: the
  builder checks both once by hand before release, and falls back to the
  exchange's URL rules if the query is needed.
- That `/me` with a Page token returns the Page's `id` and `name`.
- The `participants` and `unread_count` fields on a conversation, and
  the `t_` form of conversation IDs.
- The subcode Meta sends for a reply outside the window (2018278 is
  used from memory of the Messenger error list, not from a page read
  today).
- Whether `data_access_expires_at` applies to Page tokens.
- An alt text parameter on photo upload.
- The range of `scheduled_publish_time` (30 days in one page, 75 in
  another); Kongkow does not use it.
- Whether Standard Access reads feed comments and names of people
  without a role on the app; the feed reference says "user info is
  omitted" without a Page token, and Kongkow uses one.

## Depends on

`internal/dest/social.go` (`needLogin`, `CredentialHost`,
`publishLimits`, `CheckLength`), `internal/dest/media.go`
(`uploadsMedia`, `loadImages`, `maxImages`), `internal/dest/threads.go`
(`threadsError`, `threadsDo`), `internal/dest/redact.go` (`scrubErr`),
`internal/dest/feed.go`, `internal/dest/messages.go`,
`internal/dest/info.go`, `internal/vault/vault.go` (`KindFor`),
`internal/cli/credential.go` (`binding`), `internal/cli/channel.go`
(`providers`), `internal/cli/common.go` (`protectChannel`),
`internal/cli/doctor.go`, `internal/cli/schedule.go` (`approval`,
`runItem`).
