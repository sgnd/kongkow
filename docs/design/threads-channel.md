# Threads channel (design)

Status: built (on main, not yet in a release). Read against Meta's
Threads API docs on 2026-12-27.
Issue: #103.

## Problem and goal

A person who posts to Mastodon and Bluesky with Kongkow also wants the
same post on Threads, now or at a set time, without a browser and
without a hosted service between them and Meta. Meta's official Threads
API lets a person publish through their own Meta developer app. People
who hold a role on that app (the Threads Tester role) can grant it every
permission without App Review
([Get started](https://developers.facebook.com/docs/threads/get-started/)).
So each person brings their own app, and Kongkow keeps that app's user
token in its vault, as it does for the other networks.

Version one: publish a post (text, a link, up to 4 images) now or
scheduled, `test`, `info`, and the checks and guards every channel
already has. Left out, with reasons, at the end.

## What the person does

### Once: the Meta app and the token

Kongkow cannot do these steps; `kongkow channel threads add --help`
lists them and links the Meta pages.

1. Create a Meta app with the Threads use case and add the permissions
   `threads_basic` and `threads_content_publish`
   ([Create an app](https://developers.facebook.com/docs/threads/get-started/create-an-app/)).
2. Under App roles, add their own Threads profile as a Threads Tester and
   accept the invitation in Threads, Account settings, Website
   permissions ([Get started](https://developers.facebook.com/docs/threads/get-started/)).
3. Generate a Threads user access token for themselves. Meta's profile
   page names the Graph API Explorer for this while testing
   ([Threads profiles](https://developers.facebook.com/docs/threads/threads-profiles/)).
   That token is short-lived: one hour.

### The commands

```
kongkow credential token add NAME --provider threads             # a long-lived token
kongkow credential token add NAME --provider threads --exchange  # a short-lived one, exchanged
kongkow credential token edit NAME --exchange                    # replace it the same way
kongkow channel threads add NAME --credential NAME --media-base URL [shared flags]
kongkow channel threads test NAME
kongkow channel threads info NAME
kongkow channel threads edit NAME --media-base URL
kongkow post publish NAME --to CHANNEL [--at TIME | --next-slot] [--dry-run]
```

- `credential token add --provider threads` reads the token hidden at a
  terminal or from stdin, as for the other kinds. The credential is tied
  to the host `graph.threads.net`, so the vault refuses to hand it to any
  other host (`ResolveFor`).
- `--exchange` then also reads the Threads app secret, hidden, and swaps
  the short-lived token for a long-lived one
  ([Long-lived tokens](https://developers.facebook.com/docs/threads/get-started/long-lived-tokens/)).
  Only the long-lived token is stored. The app secret is held in memory
  for that one request and never written anywhere. Person only, as every
  credential command.
- `channel threads add` takes `--credential` (required, kind `token`,
  provider `threads`) and `--media-base` (needed only for posts with
  images; see "Images"). Shared flags as every provider: `--slots`,
  `--protected`, `--signature`, `--notes`, `--tags`. With `--credential`
  it is person only, as for the other networks.
- `--media-base` is a guarded field, like `--server` and `--dir`: it
  decides what Meta fetches and shows, so changing it on `edit` is person
  only, and on a protected channel needs `--yes`.
- `channel threads remove`, `rename`, `list` and `show` work as for every
  provider. Nothing on Threads changes.

### Examples of output

`kongkow channel threads test news`:

```
ok     news  threads  @example_handle
token  long-lived, expires 2027-02-24, refreshed 2026-12-26
scopes threads_basic, threads_content_publish
```

With a short-lived token, `test` fails with `CREDENTIAL_KIND` and the
hint "this Threads token lasts one hour; run kongkow credential token
edit NAME --exchange". `CREDENTIAL_KIND` is chosen on purpose: the
provider needs a long-lived token, so a one-hour token is the wrong kind
of value for it, and the fix is the same (replace the credential). No new
code is added for it. A token missing `threads_content_publish` fails
with `REMOTE_REFUSED` and names the missing permission.

`kongkow channel threads info news`:

```
account             @example_handle
text_limit          500
images              20
image_bytes         8388608
publish_text_limit  500
publish_images      4
publish_image_bytes 8388608
posts_today         4 of 250 (rolling 24 hours)
```

`kongkow post publish launch --to news --dry-run` with two images:

```
channel  news (threads)
text     Our new release is out. https://example.com/notes
detail   carousel of 2 images: https://media.example.com/k/launch-1.png,
         https://media.example.com/k/launch-2.png (checked: same bytes as
         the files); Threads makes the first link in the text a preview
         card only on a post with no images
would    send now
```

A dry run reads the quota and checks the image URLs (two GET requests
per image at most, no credential sent to the image host) but creates no
container.

## API calls

Base `https://graph.threads.net/v1.0`. Meta documents `graph.threads.com`
and `graph.threads.net` as equal hosts
([Overview](https://developers.facebook.com/docs/threads/overview/));
Kongkow keeps `.net` only: the vault ties a credential to exactly one
host, and `.net` is the host the plan and the earlier Kongkow notes name;
the examples on Meta's pages use `.com`, and either answers the same.
The version is fixed in the code and changes only in a Kongkow release.

The token goes in an `Authorization: Bearer TOKEN` header, which Meta
accepts in place of the `access_token` parameter
([Get started](https://developers.facebook.com/docs/threads/get-started/)).
So the token is never part of a URL, and Go's `url.Error` texts, proxies
and logs cannot carry it. Parameters go as a form body
(`application/x-www-form-urlencoded`).

| Step | Request | Answer used | Source |
|---|---|---|---|
| Who am I | `GET /me?fields=id,username` | `id` (a string), `username` | [Threads profiles](https://developers.facebook.com/docs/threads/threads-profiles/) |
| Token facts | `GET /debug_token?input_token=TOKEN`, bearer the same token (a tester may inspect a token of the same app). The token is in this URL by Meta's definition, so the URL is treated as the exchange's is: never printed, transport errors rewritten to the host and path | `data.is_valid`, `data.issued_at`, `data.expires_at`, `data.data_access_expires_at`, `data.scopes` | [Debug access token](https://developers.facebook.com/docs/threads/troubleshooting/debug-access-token/) |
| Quota | `GET /{id}/threads_publishing_limit?fields=quota_usage,config` | `data[0].quota_usage`, `data[0].config.quota_total`, `config.quota_duration` | [Overview, Rate limiting](https://developers.facebook.com/docs/threads/overview/) |
| Text container | `POST /{id}/threads` with `media_type=TEXT`, `text` | `id` | [Posts](https://developers.facebook.com/docs/threads/posts/) |
| One image | `POST /{id}/threads` with `media_type=IMAGE`, `image_url`, `text`, `alt_text` | `id` | [Posts](https://developers.facebook.com/docs/threads/posts/), [Publishing reference](https://developers.facebook.com/docs/threads/reference/publishing/) |
| Carousel item | `POST /{id}/threads` with `media_type=IMAGE`, `image_url`, `is_carousel_item=true`, `alt_text` | `id` | [Posts, Carousel posts](https://developers.facebook.com/docs/threads/posts/) |
| Carousel | `POST /{id}/threads` with `media_type=CAROUSEL`, `children=ID,ID`, `text` | `id` | same |
| Container status | `GET /{container-id}?fields=status,error_message` | `status`: `IN_PROGRESS`, `FINISHED`, `PUBLISHED`, `ERROR`, `EXPIRED`; `error_message` | [Troubleshooting](https://developers.facebook.com/docs/threads/troubleshooting/) |
| Publish | `POST /{id}/threads_publish` with `creation_id` | `id` (the post's media ID) | [Posts](https://developers.facebook.com/docs/threads/posts/) |
| Live link | `GET /{media-id}?fields=permalink` | `permalink` | [User reference](https://developers.facebook.com/docs/threads/reference/user/) (field list of posts) |
| Exchange | `GET https://graph.threads.net/access_token?grant_type=th_exchange_token&client_secret=SECRET&access_token=SHORT` | `access_token`, `token_type`, `expires_in` (seconds) | [Long-lived tokens](https://developers.facebook.com/docs/threads/get-started/long-lived-tokens/) |
| Refresh | `GET https://graph.threads.net/refresh_access_token?grant_type=th_refresh_token`, bearer the long-lived token | same | same |

Decode every answer into a typed struct with a byte cap (64 KiB) and
read IDs as strings. Meta warns that `user_id` in the token answer is a
JSON number that can be larger than a float keeps
([Get access tokens](https://developers.facebook.com/docs/threads/get-started/get-access-tokens-and-permissions/));
Kongkow takes the ID from `/me`, where it is a string, and decodes any
number with `json.Number`.

### The publish sequence

1. `/me` for the ID, then the quota (see "Limits").
2. Create the containers: one for a text post or a single image; one per
   image, then the carousel, for 2 to 4 images.
3. Save the final container ID on the scheduled item before step 4: in
   `remote_ref`, with `remote_ref_at` (when it was made) and
   `remote_digest` (the digest of the text, signature and image bytes, as
   `approved` is built). A publish now is kept as an item too, so it
   saves the same fields. Since [idempotent-publish.md](idempotent-publish.md)
   these are the item part's `ref`, `handle_at` and `sent_digest`; the
   item fields named here and below were moved there by the store step.
4. Poll its status: after 2 seconds, then every 10 seconds, at most 3
   minutes. `FINISHED` goes on; `ERROR` and `EXPIRED` fail the send with
   `error_message`. Meta suggests about 30 seconds before publishing a
   media container and polling once a minute for up to 5 minutes, which
   is written for video; images are faster, and the poll stops as soon as
   the status says `FINISHED`. A text container is polled the same way:
   one call that is almost always `FINISHED` already.
5. `threads_publish` with the container ID.
6. `permalink` for the result's `url`. A failure here keeps the send
   `ok`, with a `warning` and no link.

Meta states that `threads_publish` sent again with the same
`creation_id` does not post twice: it returns the existing post's ID
([Troubleshooting](https://developers.facebook.com/docs/threads/troubleshooting/)).
So when step 5 times out or gets a 5xx, Kongkow sends it once more with
the same ID, and when a failed item with a `remote_ref` younger than
24 hours is sent again by a person (`post publish NAME --to CHANNEL`),
it starts at step 4 with that container instead of making a new one,
but only while `remote_digest` still matches: a container holds the text
and images it was made with, so a post edited since then gets a new one. A container is never older than
24 hours when reused: after that Meta marks it `EXPIRED`.

Before the first release, the repeated `threads_publish` with the same
`creation_id` is checked once by hand against a tester profile: it must
return the existing post and not post twice.

`auto_publish_text` would publish a text post in one call, but leaves no
container to retry with, so Kongkow does not use it.

## Limits and the checks before sending

Every check runs for every channel in `--to` before anything is sent, as
`post publish` does today. One failing channel stops the command.

| Limit | Value | Kongkow checks | Error |
|---|---|---|---|
| Text | 500 characters; "emojis are counted as the number of UTF-8 bytes" ([Posts](https://developers.facebook.com/docs/threads/posts/)) | The channel's own text (title, body or variant, signature) counted with a rule that cannot count lower than Meta: an ASCII character counts 1; every other character counts its UTF-8 bytes (2 to 4). Emoji below U+2000 (such as © and ®, and the keycap sequences built on ASCII digits with U+FE0F and U+20E3) are covered, because their non-ASCII parts count as bytes; accented letters and CJK lose room as the price | `POST_TOO_LONG`, names the channel and the signature as today |
| Links | At most 5 unique URLs, counting `link_attachment`; more fails with `THREADS_API__LINK_LIMIT_EXCEEDED` ([Posts, Links](https://developers.facebook.com/docs/threads/posts/)) | Unique URLs found by the link finder the Bluesky facets use, counted case-sensitively after the trailing-punctuation trim | `TOO_MANY_LINKS` (new) |
| Images per post | Carousel 2 to 20 ([Overview](https://developers.facebook.com/docs/threads/overview/)) | Kongkow's post holds at most 4 images (`maxImages`), so `publish_images` is 4 | `MEDIA_NOT_ALLOWED` |
| Image file | JPEG or PNG, at most 8 MB ([Overview](https://developers.facebook.com/docs/threads/overview/)) | Sniffed type of the local file is `image/jpeg` or `image/png`; size at most 8 MiB. GIF and WebP are refused for Threads | `MEDIA_NOT_ALLOWED` |
| Alt text | At most 1,000 characters ([Publishing reference](https://developers.facebook.com/docs/threads/reference/publishing/)) | Runes per alt text | `MEDIA_NOT_ALLOWED` |
| Posts per 24 h | 250 per profile, rolling; a carousel counts once ([Overview](https://developers.facebook.com/docs/threads/overview/)) | Read `threads_publishing_limit` right before sending; when `quota_usage >= quota_total`, nothing is sent. `--at` and `--next-slot` also count the channel's pending items in the same rolling 24 hours and refuse the one that would pass the total | `QUOTA_REACHED` (new) |
| API calls | 4,800 x impressions per 24 h per app and user, impressions at least 10 ([Overview](https://developers.facebook.com/docs/threads/overview/)) | Not checked: a post costs about 8 calls. A refusal for throttling maps to `REMOTE_REFUSED` with the hint to wait | |

The 500 limit is Meta's; Kongkow's counting rule is stricter than Meta's
on purpose, because the exact rule is not published (see "Not verified").

## Images

Threads does not take an upload. It downloads each image from a URL that
"must be on a public server" at the time of the request
([Posts](https://developers.facebook.com/docs/threads/posts/),
[Get started](https://developers.facebook.com/docs/threads/get-started/)).
Kongkow does not host files. So the person names a public folder where
their images already are, and before sending Kongkow checks that each URL
serves the post's file (what that check can and cannot prove is below).

- `--media-base URL` on the channel: an https address of a folder, such
  as `https://media.example.com/k/`. The URL of an image is the base plus
  the file's base name, percent-encoded. How the files get there is the
  person's (a static site, a bucket with public read).
- Refused when the base is set (`USAGE`): a scheme other than https, a
  user name or password in it, a query or a fragment (signed, expiring
  links leak and stop working), an IP literal, a host that does not
  resolve, or one that resolves to an address the link card refuses
  (private, loopback, link-local and the rest of the list in
  [bluesky-link-card.md](bluesky-link-card.md)).
- Before any container is made, and in a dry run, Kongkow fetches each
  image URL with the link card's fetch rules (address check at connect
  time, no proxy, at most 3 redirects, each checked, no cookies, no
  authorization header, 10 seconds, `User-Agent: Kongkow image check`).
  It reads at most 8 MiB plus one byte and compares the SHA-256 with the
  local file. A redirect may change the host; the final URL must still
  pass the address rules, and Kongkow sends Meta the original URL.
- Refused before sending (`MEDIA_NOT_ALLOWED`, the message names the
  file and the URL): no `--media-base` on the channel while the post has
  images; an answer that is not 2xx; a `Content-Type` that is not
  `image/jpeg` or `image/png`; different bytes; more than 8 MiB.
- What the byte check proves: only that the URL served the post's file
  to Kongkow at check time. It catches a stale or missing upload before a
  post goes out without its picture. It does not prove what Meta gets:
  the host can answer Meta's fetch differently, and the file can change
  between the check and Meta's fetch. The person has to trust their image
  host. A protected channel's approval covers the local files and the
  check result, not what the host serves later.
- A post with images sends no `link_attachment`; Meta makes links into a
  preview only on text posts.
- `--no-card` is a Bluesky flag. On Threads the first link of a text post
  becomes a preview by Meta's own rule, and the docs give no way to turn
  that off; `--dry-run` says so in `detail`, and the flag does not change
  what Threads gets.

## Token lifetime

Facts from [Long-lived tokens](https://developers.facebook.com/docs/threads/get-started/long-lived-tokens/):
a long-lived token lasts 60 days, can be refreshed once it is at least
24 hours old and not yet expired, and a refresh makes it last 60 days
from then. A refresh needs no app secret. The permission grant lasts 90
days, and a refresh extends it only for a public profile.

- The vault entry gets one new field, `ExpiresAt`, set from `expires_in`
  on exchange and refresh, or from `debug_token` on `add` and `test`.
  Additive: other kinds leave it empty.
- Kongkow refreshes when the token is at least 24 hours old (`UpdatedAt`)
  and has fewer than 30 days left. It checks this in `channel threads
  test`, `info`, before a publish, and in the scheduler's credential test
  before each round. The new value replaces the old one in the vault in
  one write; the old value is not kept.
- Refreshing is not a credential edit by the person: it keeps the same
  credential, provider and host, and only Meta's answer becomes the value.
  So an agent's publish or the scheduler may cause it. It is written to
  the audit log as `credential refreshed`, without the value.
- `doctor` warns when a Threads token has fewer than 7 days left or
  `debug_token` reports `data_access_expires_at` within 7 days (the 90-day
  grant of a private profile). Neither can be fixed by Kongkow: the
  person grants again in Meta and runs `credential token edit NAME
  --exchange`.
- A failed refresh does not stop a publish while the old token is valid;
  the result carries a `warning`.

## Errors

Meta's Threads pages show the Graph error body only by example. The
shared Graph API page documents the shape `{"error": {"message",
"type", "code", "error_subcode", "error_user_msg", "fbtrace_id"}}`
([Graph API, Handle errors](https://developers.facebook.com/docs/graph-api/guides/error-handling/)).
The token exchange answers in another shape: `{"error_type", "code",
"error_message"}` ([Get access tokens](https://developers.facebook.com/docs/threads/get-started/get-access-tokens-and-permissions/)).
Kongkow decodes both, keeps `code`, `error_subcode` and a cleaned
`message` (control characters out, the token and app secret replaced by
`hide`), and maps, in this order (the codes come before the type, because
Meta sends a throttle or a missing permission as an `OAuthException`
too):

| Meta answer | Kongkow code | Hint |
|---|---|---|
| No answer, refused connection, DNS failure | `CONNECT_FAILED` | |
| No answer in time (30 seconds per call; the poll has its own 3 minutes) | `TIMEOUT` | after `threads_publish`, one resend with the same container first |
| `code` 190, or subcode 463 or 467 | `REMOTE_REFUSED` | "the Threads token expired or was revoked; run kongkow credential token edit NAME --exchange" |
| `code` 4, 17, 341 | `REMOTE_REFUSED` | "Meta throttles this app now; try again later" |
| `code` 10 or 200 to 299 | `REMOTE_REFUSED` | names the permissions the app and token need (`test` names the missing one from `debug_token`) |
| `type` `OAuthException` without a subcode, and none of the codes above | `REMOTE_REFUSED` | as for code 190 |
| A message holding `THREADS_API__LINK_LIMIT_EXCEEDED` | `TOO_MANY_LINKS` | the local check should have caught it; the test suite pins that it does |
| Container status `ERROR` with `error_message` | `REMOTE_REFUSED` | the message, cleaned |
| Container status `EXPIRED` | `REMOTE_REFUSED` | "the Threads container expired; publish again" and `remote_ref` is cleared |
| Any other non-2xx | `REMOTE_REFUSED` | the cleaned message and the HTTP status |
| Exchange: short-lived token already expired | `REMOTE_REFUSED` | "the short-lived token has expired; make a new one" |

New codes, both added to section 8 of
[command-structure-v1.md](command-structure-v1.md) and to `schema`:

| Code | Exit | When |
|---|---|---|
| `TOO_MANY_LINKS` | 2 | a post has more unique links than the channel allows |
| `QUOTA_REACHED` | 5 | the network's own publishing quota is used up for now |

`fbtrace_id` goes into `detail` of a failed result (it helps Meta's
support), never anything from the request.

## Security

| Boundary | Rule |
|---|---|
| The token | Only in the vault, tied to provider `threads` and host `graph.threads.net`. Read through `needLogin` right before a call. Sent only in the `Authorization` header to that host, never in a URL, an argument, a log line, an error, `--dry-run` output or an agent's view. `show` names the credential only |
| The app secret | Read hidden, used for one exchange request over TLS to `graph.threads.net`, then dropped. Never stored, never in an argument. Meta's exchange takes it as a query parameter, so that request's URL is never printed: transport errors for it are rewritten to the host and the error kind |
| Hosts | Calls carrying the token go to `graph.threads.net` only: the base is a constant (a variable for tests, set only from `_test.go`), `CredentialHost` returns it, and a redirect from it is not followed. The image check goes to the `--media-base` host and its redirects only, with no token and the link card's address rules |
| Answers | Typed structs, 64 KiB cap per answer, IDs only digits (checked before they go into a path), `permalink` must be https on `threads.com` or `threads.net` or it is dropped with a warning |
| Text shown back | Account name and error messages are cleaned as feed text, as today |
| Agent guard | Unchanged rules: `channel threads add` with a credential, edits of `--credential`, `--media-base`, `--protected` are person only; a protected channel needs a person's `--yes` to publish. `credential token add/edit --exchange` is person only |
| Logging | Nothing new is logged except the audit line for a refresh and the publish result Kongkow already records (channel, time, URL, error code) |

## Scheduling

Threads has no scheduled publishing in the API pages read, so every
Threads item is `held_by: local`: the scheduler sends it when due, with
this computer on. The scheduler reads the variant and signature when it
sends, checks the length again, refreshes the token when due, and reads
the quota before sending, as above. A failed item stays `failed` and is
not retried silently; its `remote_ref` lets a person's resend reuse the
container for 24 hours.

## Code shape for the builder

- `store.Threads = "threads"` with its own case in `Publish`, `Test`,
  `accountInfo`, `CredentialHost`, `publishLimits` (500, 4, 8 MiB),
  `uploadsMedia` (false: Threads gets URLs, not uploads) and
  `vault.KindFor` (`Token`). The provider list in `internal/cli/channel.go`
  and the `--provider` choices of `credential token add` get `threads`.
- One file `internal/dest/threads.go` holds the calls above behind one
  entry point per command; the image check is a function beside
  `cardFetcher` in `card.go` that reuses its dialer and rules.
- The length rule for Threads is one function, `threadsLength(text)`,
  used by `CheckLength` for this provider only.
- `remote_ref` on the scheduled item is additive and empty for other
  providers. `ExpiresAt` on the vault entry likewise.
- New output fields (`remote_ref`, `remote_ref_at` and `remote_digest`
  on the scheduled item; `media_base` on the channel; `expires_at` on the
  credential; `posts_today` and `token_expires_at` and `scopes` from
  `info`; `token_expires_at`, `token_refreshed_at`, `scopes` and
  `warning` from `test`) are added to `internal/cli/data-fields.json`,
  which the contract test reads.
- Docs in the same pull request: section 5.2 provider table, 5.5 kinds
  table, section 8 codes, the `channel threads add --help` setup steps,
  README channel list, the agent skill's channel list.

## Tests the builder writes

Stand-in servers are `httptest` servers that answer with the shapes cited
above; `threadsBase` points at them from `_test.go`. No test calls Meta.

1. Text post: the calls in order (`/me`, quota, container, status,
   publish, permalink); the container body has `media_type=TEXT` and the
   exact text with signature; result `url` is the permalink.
2. One image and a carousel of 4: item containers carry
   `is_carousel_item=true` and `alt_text`; the carousel carries
   `children` in post order and the text; no `link_attachment` anywhere.
3. The token never appears in any request URL, in any error string, in
   `--dry-run` output, or in a captured log; the stand-in fails the test
   when a query holds `access_token`.
4. A stand-in that redirects `/me` to another host: no request reaches
   the other host, the call fails.
5. Length: a table of strings at 499, 500 and 501 by the Threads rule,
   with emoji, ZWJ sequences, flags, CJK, ©, ® and a keycap emoji
   (1 U+FE0F U+20E3); 501 gives `POST_TOO_LONG`
   and no request is sent.
6. Six unique links give `TOO_MANY_LINKS` before any request; five pass;
   a repeated link counts once.
7. Quota `250 of 250` gives `QUOTA_REACHED` and no container is made;
   `--at` with 249 used and 1 pending in the window is refused.
8. Status `IN_PROGRESS` twice then `FINISHED` publishes once; `ERROR`
   with `FAILED_DOWNLOADING_VIDEO`-style text fails with the cleaned text;
   the 3-minute cap runs on a fake clock.
9. `threads_publish` times out once: the resend carries the same
   `creation_id`, and exactly one post exists on the stand-in.
10. A failed scheduled item with a fresh `remote_ref` resent by a person
    makes no new container; one older than 24 hours makes a new one.
11. Image check: matching bytes pass; one changed byte, a 404, a
    `text/html` answer, 8 MiB plus one byte, a redirect to a private
    address, and a base with a query each give `MEDIA_NOT_ALLOWED` or
    `USAGE` with no container made.
12. GIF and WebP files are refused for Threads, still accepted for
    Bluesky.
13. Exchange: the app secret is read from stdin, never stored (the vault
    file does not contain it), and only the long-lived token is saved
    with `ExpiresAt`.
14. Refresh: a token 23 hours old is not refreshed; 25 hours old with 29
    days left is, and the vault holds only the new value; a failed
    refresh with a valid token still publishes, with a warning.
15. Error mapping: each row of the table above, from a stand-in body in
    each of the two error shapes.
16. Agent guard: an agent's `channel threads edit --media-base` is
    refused with `NEEDS_PERSON`; a protected Threads channel refuses an
    agent's publish with `PROTECTED_CHANNEL`.
17. Approval digest: an image changed after a person's yes holds the
    item, as on the other networks.
18. Non-digit IDs in an answer are refused before they reach a path.

## Left out, and why

| Left out | Why |
|---|---|
| Video | Kongkow posts hold images only; video needs its own media model and the long processing poll |
| More than 4 images | The post model caps at 4 for every network; raising it is a change to `post create`, not to this channel |
| Kongkow hosting or uploading images | Kongkow runs on the person's machine and holds no server; uploading to a host the person names would be a second credential and a second service to secure |
| An OAuth redirect flow in Kongkow | Needs a redirect URI registered on the app and a local web server; the tester token from Meta's tools plus `--exchange` does the same for a person with a role on their own app |
| Replies, reading posts and replies, feed, direct messages | Need `threads_read_replies` and `threads_manage_replies`; a later step, after publishing works |
| Insights, polls, topic tags, spoilers, GIFs, quote posts, reply control, location, cross-share to Instagram, AI label | Optional parameters with no counterpart in Kongkow's post today; each can be added as a field later |
| Deleting posts | Kongkow does not delete live posts on any network |
| `link_attachment` | Meta already turns the first link of a text post into a preview |
| `graph.threads.com` | Same API; one host keeps the credential binding simple |

## Not verified in Meta's docs

- The exact count for the 500-character limit: Meta says emojis count as
  their UTF-8 bytes, but does not define "emoji" or say how other
  characters count. Kongkow's rule is stricter than any reading of it.
- That `GET /refresh_access_token` and `GET /debug_token` accept the
  token in the `Authorization` header: Meta says the header works for
  API requests in general, and its examples for these two use the query
  parameter. The builder tries the header against Meta once by hand
  before release; if refresh needs the query, that one request's URL is
  treated as the exchange's is (never printed, errors rewritten).
- That `/me` works as the user ID in the publish paths: Kongkow does not
  rely on it; it reads the ID from `/me` and uses the number.
- A Threads-specific error code table: none was found; the mapping uses
  the Graph API table and the codes Threads pages name.
- Whether the App Dashboard offers a token generator for Threads testers
  besides the Graph API Explorer: the pages read name only the Explorer.
- From 2027-03-22 only public profiles of people aged 18 and over may use
  the API ([Overview](https://developers.facebook.com/docs/threads/overview/)).
  `test` cannot see this; `--help` and the README say it.

## Depends on

`internal/dest/social.go` (`needLogin`, `CredentialHost`,
`publishLimits`, `CheckLength`), `internal/dest/media.go`
(`uploadsMedia`, `loadImages`), `internal/dest/card.go` (`cardFetcher`,
`publicAddr`), `internal/dest/info.go`, `internal/vault/vault.go`
(`KindFor`, `entry`), `internal/cli/credential.go` (`binding`),
`internal/cli/channel.go`, `internal/cli/schedule.go` (`approval`,
`runItem`).
