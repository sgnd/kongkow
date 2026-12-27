# Instagram channel (design)

Status: built (on main, not yet in a release). Read against Meta's
Instagram Platform docs on 2026-12-27.
Issue: #102.

## Problem and goal

A person who posts to Mastodon, Bluesky, Threads, LinkedIn and a
Facebook Page with Kongkow also wants the same post on their Instagram
professional account (Business or Creator), now or at a set time, and
wants to read that account's own posts and answer its direct messages,
without a browser and without a hosted service between them and Meta.
Meta's Instagram Platform lets a professional account be managed through
the person's own Meta developer app. "If your app only serves your
Instagram professional account or an account you manage, Standard Access
is all your app needs" ([Overview](https://developers.facebook.com/docs/instagram-platform/overview)).
So each person brings their own app, and Kongkow keeps that account's
Instagram user token in its vault, as it does for the other networks.

Version one:

- publish an image post or a carousel (up to 4 images, Kongkow's own cap)
  with a caption, hashtags in the caption, now or scheduled;
- `feed`: read the account's own media, newest first;
- `messages` and `reply`: read the account's Instagram direct
  conversations and answer one inside Meta's 24-hour window;
- `test`, `info`, and the checks and guards every channel already has.

Left out, with reasons, at the end. Every call below is one Meta
documents; nothing is scraped, no private endpoint is used, and no
browser session is automated.

### Which login: Instagram Login

Meta offers two setups: the Instagram API with Instagram Login (host
`graph.instagram.com`, permissions `instagram_business_*`) and with
Facebook Login (host `graph.facebook.com`, permissions `instagram_basic`,
`instagram_content_publish`, `pages_read_engagement`, and a linked
Facebook Page) ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)).
Kongkow uses **Instagram Login**, because:

- it "does not require a Facebook Page to be linked to the Instagram
  professional account"
  ([Instagram Login](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/)),
  so a Creator account without a Page works;
- it covers all three jobs: publishing, the account's media, and the
  messaging and conversations APIs on `graph.instagram.com`
  ([Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api),
  [Conversations API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/conversations-api));
- the App Dashboard generates a long-lived token for the person's own
  account directly, with a documented refresh, so no exchange and no app
  secret are needed (see "Token lifetime");
- the credential gets its own host, `graph.instagram.com`, apart from
  the Facebook channel's `graph.facebook.com`, so the vault's one-host
  binding keeps the two tokens apart.

What it costs: "This API setup cannot access ads or tagging" (same
page). Kongkow uses neither.

## What the person does

### Once: the Meta app and the token

Kongkow cannot do these steps; `kongkow channel instagram add --help`
lists them and links the Meta pages.

1. Turn the Instagram account into a professional account (Business or
   Creator) in the Instagram app. `/me` reports `account_type`
   `Business` or `Media_Creator`
   ([Get started](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/get-started)).
2. Create a Meta app of type Business ("If your current Meta app type is
   not a Business type app you will need to create a new app", same
   page) and add the Instagram product with the permissions
   `instagram_business_basic`, `instagram_business_content_publish` and,
   for messages, `instagram_business_manage_messages`.
3. In the App Dashboard: Instagram, API setup with Instagram business
   login, add the account, click Generate token next to it, log into
   Instagram, copy the token (same page). That token is long-lived:
   "valid for 60 days".
4. For messages from people who have no role on the app: request
   Advanced Access for `instagram_business_manage_messages`. Advanced
   Access "requires App Review and Business Verification"
   ([Overview](https://developers.facebook.com/docs/instagram-platform/overview)).

What Standard Access covers, and the step that is the account holder's:

| Need | Standard Access (no review) | Advanced Access |
|---|---|---|
| Publish to the own account, read its media | Works for an account the person owns or manages ([Overview](https://developers.facebook.com/docs/instagram-platform/overview)) | Not needed |
| Read and answer messages | Works for accounts the person owns or manages and has added in the App Dashboard, but "Some features may not work properly until your app has been granted Advanced Access"; testers "must have a role on your app" ([Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api)) | Named for apps that serve accounts "you don't own or manage"; App Review and Business Verification |

So publishing and `feed` work on Standard Access. Whether `messages` and
`reply` reach people with no role on the app on Standard Access is not
clear in the pages read (see "Not verified"); No documented
call on `graph.instagram.com` lists a token's permissions, so `test`
does not show them; a refusal names the permissions and the Advanced
Access step.
The pages read name no fee for either access level. Kongkow does not do
or automate the review request.

### The commands

```
kongkow credential token add NAME --provider instagram
kongkow credential token edit NAME
kongkow channel instagram add NAME --credential NAME --media-base URL [shared flags]
kongkow channel instagram edit NAME --media-base URL
kongkow channel instagram test NAME
kongkow channel instagram info NAME
kongkow channel instagram feed NAME [--limit N] [--cursor CURSOR]
kongkow channel instagram messages NAME [--conversation ID] [--limit N] [--cursor CURSOR]
kongkow channel instagram reply NAME --conversation ID --text TEXT
kongkow post publish NAME --to CHANNEL [--at TIME | --next-slot] [--dry-run]
```

- `credential token add --provider instagram` reads the token from step
  3 hidden at a terminal or from stdin, as for the other kinds. No
  `--exchange`: the dashboard token is already long-lived. The
  credential is tied to the host `graph.instagram.com`, so the vault
  refuses to hand it to any other host (`ResolveFor`). Person only, as
  every credential command.
- `channel instagram add` takes `--credential` (required, kind `token`,
  provider `instagram`) and `--media-base` (required: every Instagram
  post has an image). It calls `/me` once and stores `user_id` and
  `username` on the channel as `account`. Shared flags as every
  provider: `--slots`, `--protected`, `--signature`, `--notes`,
  `--tags`. With `--credential` it is person only.
- `--media-base` is the same field, the same check and the same guard as
  on Threads ([threads-channel.md](threads-channel.md), "Images"):
  `CheckMediaBase` runs on `add` and `edit` before the state lock is
  taken, so the DNS check happens before the store is updated; changing
  it is person only, and on a protected channel needs `--yes`.
- `feed`, `messages` and `reply` follow [read-feed.md](read-feed.md) and
  [direct-messages.md](direct-messages.md): same `--limit` (1 to 40,
  default 20), same `--cursor` rule, same output fields, same cleaning of
  text, same `untrusted: true`. `feed` here means the account's own
  media, not a home timeline: the API has none. Each item carries
  `media_type` and `permalink`.
- `channel instagram remove`, `rename`, `list` and `show` work as for
  every provider. Nothing on Instagram changes.
- `post publish --thread` to an Instagram channel is refused before
  anything is sent, with the shared refusal `NoChain` (`USAGE`): "instagram
  has no reply chain; leave out --thread or this channel". Instagram has
  no way to post a reply to one's own post as a linked chain; a comment
  under a post is a different thing and is left out.

### Examples of output

`kongkow channel instagram test shop`:

```
ok      shop  instagram  @example_shop
account 17841400000000000 (Business)
token   long-lived, expires 2027-02-24, refreshed 2026-12-26
posts   3 of 100 in the last 24 hours (from Meta)
```

`kongkow channel instagram info shop`:

```
account          @example_shop
text_limit       2200
hashtags         30
mentions         20
images           4
image_bytes      8388608
image_types      image/jpeg
aspect_ratio     4:5 to 1.91:1
api_version      v27.0
posts_today      3 of 100
```

`kongkow post publish launch --to shop --dry-run` with two images:

```
channel  shop (instagram)
text     Our new release is out. https://example.com/notes #release
detail   carousel of 2 images from https://media.example.com/k/;
         both served the same bytes; Instagram shows links in a caption
         as plain text
would    send now
```

A dry run sends nothing to Meta; it does fetch the image URLs from the
person's own host, as on Threads.

`kongkow post publish note --to shop` for a post with no image fails
with `MEDIA_NOT_ALLOWED`: "instagram needs at least one image".

## API calls

Base `https://graph.instagram.com/v27.0`, the version Meta's pages show on
2026-12-27 ([Get started](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/get-started)).
The version is a constant in the code and changes only in a Kongkow
release.

The token goes in an `Authorization: Bearer TOKEN` header, not the
`access_token` parameter, so it is never part of a URL. Meta's own
examples send `Authorization: Bearer` for the publishing calls
(`/{ig-id}/media`, `media_publish`;
[Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/))
and for sending a message
([Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api)).
For the reads (`/me`, `/{ig-id}/media`, conversations, the quota) the
examples pass `access_token`; whether they accept the header is in "Not
verified". The refresh call is documented with the token in the query.
Kongkow sends it with the header first, as for the Threads refresh
([threads-channel.md](threads-channel.md), "Not verified"), and falls
back to the query only when Meta answers 400 or 401 saying no token was
passed (Graph code 104, "An access token is required", or 2500, "An
active access token must be used"). Code 190 is never that: it is the
expired-token row of "Errors", and nothing is sent again. That one request's
URL is then never printed and its transport errors are rewritten to the
host and the error kind, as for the Threads exchange. Parameters go as a
form body.

| Step | Request | Answer used | Source |
|---|---|---|---|
| Who am I | `GET /me?fields=user_id,username,account_type` | `user_id` (the IG ID), `username`, `account_type` | [Get started](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/get-started) |
| Quota | `GET /{ig-id}/content_publishing_limit?fields=quota_usage,config` | `data[0].quota_usage`, `data[0].config.quota_total` (fields not confirmed) | [Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/) |
| One image | `POST /{ig-id}/media` with `image_url`, `caption`, `alt_text` | `id` (the container) | same; [IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media) |
| Carousel item | `POST /{ig-id}/media` with `image_url`, `is_carousel_item=true`, `alt_text` | `id` | same |
| Carousel | `POST /{ig-id}/media` with `media_type=CAROUSEL`, `children=ID,ID`, `caption` | `id` | same |
| Container status | `GET /{container-id}?fields=status_code` | `status_code`: `EXPIRED`, `ERROR`, `FINISHED`, `IN_PROGRESS`, `PUBLISHED` | [Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/) |
| Publish | `POST /{ig-id}/media_publish` with `creation_id` | `id` (the media) | same |
| Live link | `GET /{media-id}?fields=permalink` | `permalink` | [IG Media](https://developers.facebook.com/docs/instagram-platform/reference/instagram-media) |
| Feed | `GET /{ig-id}/media?fields=id,caption,media_type,permalink,timestamp,username&limit=N&after=CURSOR` | `data[]`, `paging.cursors.after` (cursor paging not confirmed) | [IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media), [IG Media](https://developers.facebook.com/docs/instagram-platform/reference/instagram-media) |
| Conversations | `GET /{ig-id}/conversations?platform=instagram` | `data[]`: `id`, `updated_time` | [Conversations API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/conversations-api) |
| Messages of one | `GET /{conversation-id}?fields=messages` | message IDs with `created_time`, newest first | same |
| One message | `GET /{message-id}?fields=id,created_time,from,to,message` | `from.id` (IGSID), `from.username`, `message` | same |
| Reply | `POST /{ig-id}/messages` JSON `{"recipient":{"id":IGSID},"message":{"text":TEXT}}` | `recipient_id`, `message_id` | [Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api) |
| Refresh | `GET https://graph.instagram.com/refresh_access_token?grant_type=ig_refresh_token`, bearer the token; the query `access_token=TOKEN` only after a 400 or 401 with code 104 or 2500 (no token passed) | `access_token`, `token_type`, `expires_in` | [Refresh access token](https://developers.facebook.com/docs/instagram-platform/reference/refresh_access_token) |

All calls go through the shared Graph call in `internal/dest/graph.go`
(`graphDo`, `graphError`), with `network: "instagram"`. Every answer is
decoded into a typed struct with the 64 KiB cap (`graphAnswer`), and IDs
are read as strings. An IG ID, container ID, media ID and IGSID must
match `^[0-9]{1,32}$`; a conversation ID and a message ID
`^[A-Za-z0-9_=-]{1,256}$` (form not confirmed; anything with `/`, `.`,
`?`, `%` or `&` is refused regardless), or the answer is refused before
the ID goes into a path or a body.

One message costs one call per message: `messages --conversation`
fetches at most 20 details, so it costs at most 21 calls. Whether the
nested form `fields=messages{id,created_time,from,to,message}` works on
this host, as it does for Facebook, is in "Not verified"; the builder
uses it when a hand check shows it does.

### The publish sequence

1. `/me` for the IG ID, then the quota (see "Limits").
2. The image check against `--media-base`, for every image (see
   "Images"). Nothing is made at Meta before it passes.
3. Create the containers: one for a single image; one per image, then
   the carousel, for 2 to 4 images.
4. Save the final container ID on the item before step 5: in
   `remote_ref`, with `remote_ref_at` and `remote_digest`, as Threads
   does. A publish now is kept as an item too. Since
   [idempotent-publish.md](idempotent-publish.md) these are the item
   part's `ref`, `handle_at` and `sent_digest`, and a `PUBLISHED`
   container found after a lost answer ends `done` by a lookup of the
   account's media instead of `REMOTE_REFUSED`.
5. Poll `status_code`: after 2 seconds, then every 10 seconds, at most 5
   minutes. `FINISHED` goes on; `ERROR` and `EXPIRED` fail the send.
   Meta recommends "querying a container's status once per minute, for
   no more than 5 minutes"
   ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/));
   images are usually ready at once, and the poll stops at `FINISHED`,
   so Kongkow polls sooner but never longer.
6. `media_publish` with the container ID. It is sent a second time in
   one case only: Meta answered the first with error code 9007, subcode
   2207027 ("not ready for publishing"). That answer says nothing was
   published, so Kongkow polls `status_code` again and, on `FINISHED`,
   sends `media_publish` once more, all within the same 5 minutes. After
   a timeout, a lost connection or any other unclear answer it is never
   sent again (below).
7. `permalink` for the result's `url`. A failure here keeps the send
   `ok`, with a `warning` and no link.

Meta documents no idempotency for `media_publish` with a repeated
`creation_id` on Instagram (Threads documents one; Instagram does not).
So step 6 is never resent after an unclear answer: a timeout or a connection lost
after the request was written fails the item with `TIMEOUT` (`graphReq`
with `post: true`) and the hint "the post may be on Instagram; run
kongkow channel instagram feed NAME before you publish again". A person
decides.

Resume: when a person sends a failed item again and its `remote_ref` is
younger than 24 hours with a matching `remote_digest`, Kongkow reads the
container's `status_code` first:

- `FINISHED`: it starts at step 6 with that container, making no new
  ones;
- `PUBLISHED`: it sends nothing and fails with `REMOTE_REFUSED`, "this
  post is already on Instagram; see kongkow channel instagram feed NAME",
  and clears `remote_ref`;
- `EXPIRED`, `ERROR` or an error 24/2207008 or -2/2207020: it clears
  `remote_ref` and starts from step 1.

Containers expire after 24 hours ("Containers expire after 24 hours",
[IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media)),
so a `remote_ref` older than that is never read. Steps 1 to 5 create
nothing visible; a failure there is safe to retry by publishing again.
Meta's own scheduled publishing is not used: the local scheduler holds
every network's items.

## Limits and the checks before sending

Every check runs for every channel in `--to` before anything is sent, as
`post publish` does today. One failing channel stops the command.

| Limit | Value | Kongkow checks | Error |
|---|---|---|---|
| At least one image | Instagram feed posts are media; the API has no text-only post ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)) | A post with no image is refused for this channel | `MEDIA_NOT_ALLOWED` |
| Caption length | "Maximum 2200 characters" ([IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media)) | The channel's text (title, body or variant, signature) counted in UTF-16 code units, which is never fewer than characters by any reading (see "Not verified") | `POST_TOO_LONG` |
| Hashtags | "30 hashtags" (same page) | `#` followed by a letter, digit or `_`, at the start or after a space, counted per occurrence; more than 30 refused | `POST_TOO_LONG`, the message names hashtags |
| Mentions | "20 @ tags" (same page) | `@` followed by a letter, digit, `_` or `.`, at the start or after a space; more than 20 refused | `POST_TOO_LONG`, the message names mentions |
| Images per post | Carousel up to 20 ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)) | Kongkow's post holds at most 4 (`maxImages`) | `MEDIA_NOT_ALLOWED` |
| Image file | "JPEG is the only image format supported" (same page); "8 MB maximum" ([IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media)) | Sniffed type `image/jpeg`; size at most 8 MiB. PNG, GIF and WebP are refused for Instagram | `MEDIA_NOT_ALLOWED` |
| Aspect ratio | "Must be within a 4:5 to 1.91:1 range" (same page) | Width and height from `image.DecodeConfig`; width/height from 0.8 to 1.91, both ends in | `MEDIA_NOT_ALLOWED` |
| Width | 320 to 1440, scaled by Meta when outside (same page) | Not checked: Meta scales it | |
| Carousel crop | "Carousel images are all cropped based on the first image", default 1:1 ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)) | Not refused; `--dry-run` says so in `detail` when the ratios differ | |
| Alt text | "up to 1000 character" ([IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media)) | Runes per alt text | `MEDIA_NOT_ALLOWED` |
| Posts per 24 h | "100 API-published posts within a 24-hour moving period"; the carousel section of the same page says 50; a carousel counts once ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)) | Read `content_publishing_limit` right before sending; when `quota_usage >= quota_total`, nothing is sent. Meta's answer decides, not either number. `--at` and `--next-slot` also count the channel's pending items in the same rolling 24 hours | `QUOTA_REACHED` |
| Containers per 24 h | "400 containers within a rolling 24 hour period" ([IG User media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media)) | Not checked: a post makes at most 5; a refusal maps as below | `QUOTA_REACHED` |
| API calls | "Calls within 24 hours = 4800 * Number of Impressions" ([Overview](https://developers.facebook.com/docs/instagram-platform/overview)) | The usage header, when Meta sends one, is read as for Facebook: at 80 a `warning`, at 95 no write (header not named on the pages read) | `QUOTA_REACHED` |
| Messages read | Details only for "the 20 most recent messages" ([Conversations API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/conversations-api)) | At most 20; `--limit` above 20 is clamped with a `warning` | |
| Reply text | "UTF-8 and be a 1000 bytes or less" ([Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api)) | UTF-8 bytes of `--text` | `POST_TOO_LONG` |
| Reply window | "For most user actions, it lasts 24 hours" (same page) | Read the conversation first; when the newest message from the other person is 24 hours old or more, nothing is sent | `REPLY_WINDOW_CLOSED` |

The 7-day window after a click-to-Direct ad and the 7-day Human Agent tag
are not used: Kongkow cannot see which ad opened a conversation, and the
tag has rules of its own. The 24-hour rule can only refuse early.

Links in a caption are not clickable on Instagram; Kongkow sends the text
as it is, and `--dry-run` says so. `--no-card` does not apply.

## Images

Instagram does not take an upload for images: "We will cURL your image
using the passed in URL so it must be on a public server", and media
"must be hosted on a publicly accessible server at the time of the
attempt" ([Content publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing/)).
So Instagram reuses the Threads design whole
([threads-channel.md](threads-channel.md), "Images"); `uploadsMedia` is
false.

- `--media-base URL` on the channel, checked by `CheckMediaBase`: https,
  no user name or password, no query or fragment, no IP literal, a host
  that resolves, and every address it resolves to public under the link
  card's rules. The check runs before the state lock and before the
  channel is written.
- The URL of an image is the base plus the file's base name,
  percent-encoded (`threadsImageURL`, renamed `mediaImageURL` in the
  build since both providers use it).
- Before any container is made, and in a dry run, `checkImage` fetches
  each URL with the link card's rules (address check at connect time, no
  proxy, at most 3 redirects, each checked, no cookies, no authorization
  header, 10 seconds) and compares the SHA-256 with the local file. For
  Instagram the allowed `Content-Type` is `image/jpeg` only: the build
  passes the type set to `checkImage` instead of the fixed Threads set.
- What the byte check proves: only that the URL served the post's file to
  Kongkow at check time. The host can answer Meta's fetch differently,
  and the file can change in between. The person has to trust their image
  host. A protected channel's approval covers the local files and the
  check result.
- Meta's own fetch failing (9004/2207052) or timing out (-2/2207003) is a
  refusal from Meta; see "Errors".

## Token lifetime

Facts from [Get started](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/get-started)
and [Refresh access token](https://developers.facebook.com/docs/instagram-platform/reference/refresh_access_token):
a dashboard token is long-lived, 60 days; it can be refreshed once it is
"at least 24 hours old but has not expired"; a refreshed token is "valid
for 60 days from the date at which they are refreshed"; refresh needs
`instagram_business_basic` and no app secret.

- The vault entry's `ExpiresAt` (added for Threads) is set on `add` to 60
  days from then, and from `expires_in` on each refresh.
- Kongkow refreshes when the token is at least 24 hours old (`UpdatedAt`)
  and has fewer than 30 days left, in `test`, `info`, before a publish or
  reply, and in the scheduler's credential test. The new value replaces
  the old in one write; it is audited as `credential refreshed`, without
  the value. Refreshing is not a credential edit by the person, so an
  agent's publish or the scheduler may cause it, as on Threads.
- `doctor` warns when an Instagram token has fewer than 7 days left. Past
  expiry Kongkow cannot refresh: the person generates a new token in the
  dashboard and runs `credential token edit NAME`.
- A failed refresh does not stop a publish while the old token is valid;
  the result carries a `warning`.

## Errors

The Graph error body `{"error": {"message", "type", "code",
"error_subcode", "error_user_msg", "fbtrace_id"}}`
([Graph API, Handle errors](https://developers.facebook.com/docs/graph-api/guides/error-handling/))
is decoded by the shared `graphError`, which keeps `code`,
`error_subcode` and a cleaned `message` (control characters out, the
token replaced by `hide`, through `scrubErr`). Mapping, subcodes first,
then codes, then the type. The Instagram codes come from
[Error codes](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/error-codes):

| Meta answer | Kongkow code | Hint |
|---|---|---|
| No answer, refused connection, DNS failure | `CONNECT_FAILED` | |
| No answer in time (30 seconds per call; the poll has its own 5 minutes) | `TIMEOUT` | after `media_publish`, the hint above; never resent |
| 9 / 2207042 (publishing limit reached) | `QUOTA_REACHED` | "Instagram's publishing limit for the last 24 hours is reached; try again later" |
| 4 / 2207051 (activity restricted as suspected spam) | `REMOTE_REFUSED` | "Instagram restricted this activity; do not retry at once" |
| 36003 / 2207009 (aspect ratio) | `MEDIA_NOT_ALLOWED` | the local check should have caught it |
| 36000 / 2207004 (image larger than 8 MiB) | `MEDIA_NOT_ALLOWED` | the image host serves a larger file than the local one |
| 36001 / 2207005 (image format) | `MEDIA_NOT_ALLOWED` | "Meta refused the image format; Instagram takes JPEG only" |
| 9004 / 2207052 (media could not be fetched) | `MEDIA_NOT_ALLOWED` | "Meta could not fetch the image from the media base; check that the host answers outside your network" |
| -2 / 2207003 (download took too long) | `REMOTE_REFUSED` | "Meta's download of the image timed out; publish again" |
| 9007 / 2207027 (not ready) | none: polled again, then one more `media_publish` on `FINISHED` (publish sequence, step 6) | `REMOTE_REFUSED` only after the 5 minutes |
| 24 / 2207008, -2 / 2207020 (container gone or expired) | `REMOTE_REFUSED` | "the Instagram container expired; publish again"; `remote_ref` is cleared |
| Container status `ERROR` | `REMOTE_REFUSED` | Meta's message, cleaned |
| `code` 190 | `REMOTE_REFUSED` | "the Instagram token expired or was revoked; generate a new one and run kongkow credential token edit NAME" (190 is the Graph API's code; not on the Instagram page) |
| `code` 4, 17, 613 without the subcodes above | `QUOTA_REACHED` | "Meta throttles this app now; try again later" |
| `code` 10 or 200 to 299 | `REMOTE_REFUSED` | names the permissions; for messages adds that people without a role on the app may need Advanced Access |
| Reply outside the window (code and subcode not found) | `REPLY_WINDOW_CLOSED` only from the local check; Meta's refusal maps to `REMOTE_REFUSED` with its message | |
| Any other non-2xx | `REMOTE_REFUSED` | the cleaned message and the HTTP status |

No new error code: `QUOTA_REACHED`, `REPLY_WINDOW_CLOSED`,
`MEDIA_NOT_ALLOWED`, `POST_TOO_LONG`, `REMOTE_REFUSED`, `TIMEOUT`,
`CONNECT_FAILED` and `USAGE` in section 8 of
[command-structure-v1.md](command-structure-v1.md) already cover every
row. The build adds `instagram` to the providers named beside
`QUOTA_REACHED` and `REPLY_WINDOW_CLOSED` there.

`fbtrace_id` goes into `detail` of a failed result, never anything from
the request.

## Security

| Boundary | Rule |
|---|---|
| The token | Only in the vault, tied to provider `instagram` and host `graph.instagram.com`. Read through `needLogin` right before a call. Sent only in the `Authorization` header to that host, never in a URL (except the refresh request, if Meta refuses the header there), an argument, a log line, an error, `--dry-run` output or an agent's view. `show` names the credential only |
| The refresh URL | Holds the token only in the fallback: never printed (`shown` without the query), transport errors rewritten to host and error kind, `scrubErr` given the old and the new value |
| Hosts | Calls carrying the token go to `graph.instagram.com` only: the base is a constant (a variable for tests, set only from `_test.go`), `CredentialHost` returns it, and a redirect is not followed (`graphDo`). The image check goes to the `--media-base` host and its checked redirects only, with no token |
| Answers | Typed structs, 64 KiB cap, IDs checked by pattern before they go into a path or a body, `permalink` must be https on `instagram.com` or `www.instagram.com` or it is dropped with a warning |
| Text read back | Captions, messages and user names are untrusted: cleaned as feed text ([read-feed.md](read-feed.md), "Feed text is data"), `untrusted: true` |
| Agent guard | `channel instagram add` with a credential and edits of `--credential`, `--media-base` and `--protected` are person only; a protected channel needs a person's `--yes` to publish or reply, and refuses an agent (`protectChannel`). `feed` and `messages` only read, so an agent may run them |
| Logging | The audit log gets each sent or failed post and reply with the channel and the conversation, never the text, and `credential refreshed` without the value |

## Scheduling

Every Instagram item is `held_by: local`: the scheduler sends it when
due, with this computer on, as for Threads and Facebook. It reads the
variant and signature when it sends, runs the length, hashtag, image and
quota checks and the image check again, and refreshes the token when
due. A failed item stays `failed` and is not retried silently; a
`TIMEOUT` after `media_publish` never is.

## Code shape for the builder

- `store.Instagram = "instagram"` with its own case in `Publish`, `Test`,
  `accountInfo`, `CredentialHost`, `publishLimits` (2200, 4, 8 MiB),
  `uploadsMedia` (false) and `vault.KindFor` (`Token`). The provider list
  in `internal/cli/channel.go` (field `media-base`) and the `--provider`
  choices of `credential token add` get `instagram`. The two
  `p.name == store.Threads` tests around `checkMediaBase` become "the
  provider's field is `media-base`", so both providers share one path.
- One file `internal/dest/instagram.go` holds the calls above behind one
  entry point per command, all through `graphDo`.
- Moves, each its own refactor commit with tests that pin Threads first:
  `threadsImageURL` to `mediaImageURL`; `checkImage` takes the allowed
  type set; the `remote_ref` resume helper of Threads is shared where its
  shape fits, with Instagram's status check before reuse.
- The caption rule is one function, `instagramCaption(text)`, returning
  the length, the hashtag count and the mention count, used by
  `CheckLength` for this provider only.
- `feed`, `messages` and `reply` plug into `internal/dest/feed.go` and
  `messages.go` (`CheckReplyArgs`, `SendReply`); the closed verb list
  does not grow. `--thread` reaches `NoChain` through the existing
  provider switch.
- New output fields (`account` on the channel; `media_type` on a feed
  item; `posts_today`, `hashtags`, `mentions`, `image_types`,
  `aspect_ratio` from `info`) are added to
  `internal/cli/data-fields.json`, which the contract test reads.
- Docs in the same pull request: section 5.2 provider table, 5.5 kinds
  table, the `feed`/`messages`/`reply` rows, section 8 provider notes,
  the `channel instagram add --help` setup steps with the Advanced Access
  note, README channel list, the agent skill's channel list.

## Tests the builder writes

Stand-in servers are `httptest` servers that answer with the shapes
cited above; each stand-in handler names the Meta page it copies in a
comment beside it, as the Threads and Facebook tests do. `instagramBase` points at them from
`_test.go`. No test calls Meta.

1. One image: calls in order (`/me`, quota, container, status, publish,
   permalink); the container body has `image_url` under the media base,
   the caption with signature and `alt_text`; result `url` is the
   permalink.
2. Carousel of 4: item containers carry `is_carousel_item=true` and no
   caption; the carousel carries `media_type=CAROUSEL`, `children` in
   post order and the caption.
3. A post with no image gives `MEDIA_NOT_ALLOWED` and no request.
4. The token never appears in a request URL (outside refresh), an error
   string, `--dry-run` output or a captured log; the stand-in fails the
   test when a non-refresh query holds `access_token`.
5. A stand-in that redirects any call to another host: no request
   reaches it, the call fails.
6. Caption: 2200 and 2201 UTF-16 units (with emoji); 30 and 31 hashtags;
   20 and 21 mentions; an email address and `#` inside a word are not
   counted.
7. Images: JPEG at 8 MiB passes; 8 MiB plus one byte, PNG, GIF, WebP, a
   fifth image, ratio 0.79 and 1.92 give `MEDIA_NOT_ALLOWED` with no
   request; ratios 0.8 and 1.91 pass.
8. Image check: a host serving `image/png` for a JPEG name, changed
   bytes, a 404 and a redirect to a private address give
   `MEDIA_NOT_ALLOWED` before any container.
9. `--media-base` on `add` and `edit`: a host that does not resolve or
   resolves to a private address is `USAGE`, and the store file is
   unchanged.
10. Quota `100 of 100` gives `QUOTA_REACHED` and no container; `--at`
    with 99 used and 1 pending in the window is refused.
11. Status `IN_PROGRESS` twice then `FINISHED` publishes once; 9007/
    2207027 on the first `media_publish`, then `FINISHED`, sends a
    second `media_publish` and the stand-in saw exactly two; the
    5-minute cap runs on a fake clock.
12. `media_publish` times out: the item fails with `TIMEOUT`, the
    stand-in saw exactly one publish request; the same for a connection
    closed after the request was written, and for a 5xx answer.
13. Resume: `remote_ref` with status `FINISHED` makes no new container
    and publishes; `PUBLISHED` sends nothing and clears it; `EXPIRED` and
    a ref older than 24 hours start over.
14. Refresh: 23 hours old is not refreshed; 25 hours old with 29 days
    left is, and the vault holds only the new value; the refresh URL is
    never in an error.
15. `feed`: fields mapped, text cleaned, `next_cursor` from
    `paging.cursors.after`, a cursor with `/` refused before any call.
16. `messages`: `platform=instagram` sent; at most 20 details;
    `--limit 40` clamped with a warning.
17. `reply`: newest message from the other side 23 hours old sends with
    the IGSID from `from.id`; 24 hours or older gives
    `REPLY_WINDOW_CLOSED` and no POST, on a fake clock; 1001 UTF-8 bytes
    give `POST_TOO_LONG`.
18. `post publish --thread` to an Instagram channel gives `USAGE` from
    `NoChain` before any request, also when other channels in `--to`
    take chains.
19. Agent guard: an agent's `edit --media-base` is `NEEDS_PERSON`; an
    agent's reply on a protected channel is refused; `feed` and
    `messages` work.
20. Error mapping: each row of the table above, from a stand-in body.
21. Non-matching IDs (a media ID with a letter, a conversation ID with
    `/`) are refused before they reach a path.
22. A `permalink` on a host other than `instagram.com` or
    `www.instagram.com`, or on http, is dropped with a warning.
23. Approval digest: an image changed after a person's yes holds the
    item, as on the other networks.

## Left out, and why

| Left out | Why |
|---|---|
| Thread chains (`--thread`) | Instagram has no reply to one's own post as a chain; refused with `NoChain` |
| Video, reels, stories | Kongkow posts hold images only |
| More than 4 images | The post model caps at 4 for every network |
| PNG, GIF, WebP | Instagram takes JPEG only; Kongkow does not convert images |
| Kongkow hosting or uploading images | Kongkow holds no server; the person's media base, as on Threads |
| Instagram API with Facebook Login | Needs a linked Facebook Page and a second host for the same account; Instagram Login does every job here |
| Comments (read, reply, hide) | Needs `instagram_business_manage_comments` and a comments model Kongkow does not have; a later step |
| Webhooks | Need a public server; Kongkow reads conversations on demand |
| Starting a conversation, the Human Agent tag, the 7-day ad window | A business may write only inside the window it was given |
| Image or link messages in `reply` | `reply` sends text, as on every network |
| Shopping tags, user tags, location, collaborators, insights | No counterpart in Kongkow's post today; tagging is not in Instagram Login |
| Meta's scheduled publishing | The local scheduler covers it |
| Editing or deleting posts | Kongkow does not edit or delete live posts on any network |
| An automatic resend of `media_publish` | No documented idempotency; a resend could post twice |
| An OAuth redirect flow in Kongkow | Needs a registered redirect and a local web server; the dashboard token does the same for the person's own account |
| Advanced Access, App Review, Business Verification | Steps in the App Dashboard that only the account holder can take |

## Not verified in Meta's docs

- That the reads on `graph.instagram.com` (`/me`, `/{ig-id}/media`,
  conversations and messages, `content_publishing_limit`) and the
  refresh accept the token in an `Authorization: Bearer` header: their
  examples pass `access_token`. The builder tries the header once by
  hand before release; a call that needs the query gets the refresh
  URL's rules.
- Whether `media_publish` sent again with the same `creation_id` posts
  twice; Kongkow never resends, so it does not depend on the answer.
- Whether a `PUBLISHED` container can be published again: Kongkow reads
  the status first and refuses.
- The publishing limit: the same page says 100 and 50 per 24 hours.
  Kongkow reads `content_publishing_limit` and follows Meta's answer.
- The answer fields of `content_publishing_limit` (`quota_usage`,
  `config.quota_total`): taken from the Threads endpoint of the same
  shape; its reference page returned 404 on 2026-12-27.
- How "2200 characters" is counted. UTF-16 units are never fewer than
  code points, so the check cannot pass a caption Meta would count
  longer by code points or UTF-16; a count by bytes would be stricter
  and is not used.
- The exact hashtag and mention rules Meta applies.
- That `caption` is returned by `/{ig-id}/media` on Instagram Login: the
  IG Media page marks it for Facebook Login. Without it a feed item has
  `text` empty and a `warning`.
- Cursor paging (`after`, `paging.cursors.after`) on `/{ig-id}/media`:
  the page names `since` and `until` only. If cursors are absent,
  `next_cursor` carries the `until` of the oldest item.
- The nested `fields=messages{...}` form on this host, and paging of
  conversations.
- The error code Meta sends for a reply outside the window.
- Whether Standard Access lets `messages` and `reply` reach people with
  no role on the app, and whether the conversations API works without a
  webhooks subscription (the page lists webhooks among requirements).
- A usage header (`X-Business-Use-Case-Usage` or another) on
  `graph.instagram.com` answers: the overview gives the formula only.
- Code 190 for an invalid token on this host, and codes 17 and 613: not
  on the Instagram error page; taken from the Graph API pages.
- The form of conversation and message IDs.
- The Instagram Tester role and how an invitation is accepted: the pages
  read name roles on the app but not the steps.
- The container reference page
  (`/docs/instagram-platform/reference/instagram-container`) returned 404;
  the status values come from the content publishing page.

## Depends on

`internal/dest/graph.go` (`graphDo`, `graphError`, `graphAnswer`),
`internal/dest/redact.go` (`scrubErr`), `internal/dest/threads.go`
(`CheckMediaBase`, `threadsImageURL`, `checkImage`, the `remote_ref`
resume), `internal/dest/card.go` (`cardFetcher`),
`internal/dest/chain_split.go` (`NoChain`), `internal/dest/social.go`
(`needLogin`, `CredentialHost`, `publishLimits`, `CheckLength`),
`internal/dest/media.go` (`uploadsMedia`, `loadImages`, `maxImages`),
`internal/dest/feed.go`, `internal/dest/messages.go`,
`internal/dest/info.go`, `internal/vault/vault.go` (`KindFor`,
`ExpiresAt`), `internal/store/store.go` (`MediaBase`, `RemoteRef`),
`internal/cli/credential.go` (`binding`), `internal/cli/channel.go`
(`providers`, `checkMediaBase`), `internal/cli/common.go`
(`protectChannel`), `internal/cli/doctor.go`,
`internal/cli/schedule.go` (`approval`, `runItem`).
