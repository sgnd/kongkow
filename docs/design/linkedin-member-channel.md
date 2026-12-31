# LinkedIn member channel (design)

Status: built, released in v1.2.0. Read against LinkedIn's docs
on Microsoft Learn on 2026-12-27. One place where the build is stricter:
changing `--visibility` on `edit` needs a person's `--yes` on every
channel, not only a protected one, as every guarded `channel edit` flag
does.

## Problem and goal

A person who posts to Mastodon, Bluesky and Threads with Kongkow also
wants the same post on their own LinkedIn profile, now or at a set time,
without a browser and without a hosted service between them and
LinkedIn. LinkedIn's "Share on LinkedIn" product is self-serve: any
developer app can add it and gets the scope `w_member_social`, "required
to create a LinkedIn post on behalf of the authenticated member"
([Share on LinkedIn](https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin)).
So each person brings their own LinkedIn app, and Kongkow keeps that
app's member token in its vault, as it does for the other networks.

Version one: publish a post as the member (text, links in the text, up to
4 images) now or scheduled, `test`, `info`, and the checks and guards
every channel already has. Company pages are out: posting as an
organization needs `w_organization_social`, which is not part of the
self-serve product. Left out, with reasons, at the end.

## What the person does

### Once: the LinkedIn app and the token

Kongkow cannot do these steps; `kongkow channel linkedin add --help`
lists them and links the LinkedIn pages.

1. Create a LinkedIn developer app, and on its Products tab add "Share on
   LinkedIn" (gives `w_member_social`) and "Sign In with LinkedIn using
   OpenID Connect" (gives `openid` and `profile`)
   ([Share on LinkedIn](https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin),
   [Sign In with OpenID Connect](https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/sign-in-with-linkedin-v2)).
2. Open the Developer Portal Token Generator, pick the app, the
   authorization code flow and the scopes `openid profile w_member_social`,
   approve the request as themselves, and copy the token
   ([Developer Portal tools](https://learn.microsoft.com/en-us/linkedin/shared/authentication/developer-portal-tools)).
   The token lasts 60 days
   ([Authorization code flow](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow)).

### How the token is got: the choice

| Way | What LinkedIn's docs say | Chosen |
|---|---|---|
| Token Generator in the Developer Portal, pasted into Kongkow | Documented for every app; the person approves their own app in LinkedIn's site; the token shows its scopes and lifetime ([Developer Portal tools](https://learn.microsoft.com/en-us/linkedin/shared/authentication/developer-portal-tools)) | Yes |
| PKCE with a loopback redirect on `127.0.0.1` | Documented for native apps, with `http://127.0.0.1:{port}` redirects and no client secret, but "please reach out to your point of contact at LinkedIn, and we will enable PKCE OAuth 2 flow for your app" ([Native PKCE](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow-native)). Not self-serve | No |
| Standard three-legged flow with a local redirect | Needs the client secret on every code exchange, and the redirect URL is added "via HTTPS to your server"; a loopback `http` URL is not named as allowed ([Authorization code flow](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow)) | No |

The Token Generator is the simplest safe way: Kongkow runs no web
server, opens no port, and never sees the client secret. The person
repeats step 2 every 60 days; see "Token lifetime".

### The commands

```
kongkow credential token add NAME --provider linkedin
kongkow credential token edit NAME
kongkow channel linkedin add NAME --credential NAME [--visibility public|connections] [shared flags]
kongkow channel linkedin test NAME
kongkow channel linkedin info NAME
kongkow channel linkedin edit NAME --visibility connections
kongkow post publish NAME --to CHANNEL [--at TIME | --next-slot] [--dry-run]
```

- `credential token add --provider linkedin` reads the token hidden at a
  terminal or from stdin, as for the other kinds. The credential is tied
  to the host `api.linkedin.com`, so the vault refuses to hand it to any
  other host (`ResolveFor`). It sets `ExpiresAt` to the add time plus
  60 days (see "Token lifetime"). Person only, as every credential
  command.
- `channel linkedin add` takes `--credential` (required, kind `token`,
  provider `linkedin`) and `--visibility` (optional, `public` when
  absent). It calls `userinfo` once and stores the member ID on the
  channel as `member`. Shared flags as every provider: `--slots`,
  `--protected`, `--signature`, `--notes`, `--tags`. With `--credential`
  it is person only, as for the other networks.
- `--visibility` is a guarded field, like `--server` and `--media-base`:
  it decides who sees every post, so changing it on `edit` is person
  only, and on a protected channel needs `--yes`. A value other than
  `public` or `connections` is `USAGE`.
- `channel linkedin remove`, `rename`, `list` and `show` work as for
  every provider. Nothing on LinkedIn changes.

### Examples of output

`kongkow channel linkedin test news`:

```
ok          news  linkedin  Example Name
member      urn:li:person:AbC123xYz
token       expires by 2027-02-25 (60 days from when it was added)
calls_today 3 of 150 (UTC day, counted by Kongkow)
```

`kongkow channel linkedin info news`:

```
account          Example Name
visibility       public
text_limit       3000
images           4
image_bytes      10485760
image_pixels     36152319
api_version      202611
calls_today      3 of 150 (UTC day, counted by Kongkow)
```

`kongkow post publish launch --to news --dry-run` with two images:

```
channel  news (linkedin)
text     Our new release is out. https://example.com/notes #release
detail   2 images (multi-image post), visibility public; costs 5 of the
         147 calls left today; LinkedIn makes no link card from the text
would    send now
```

A dry run sends nothing to LinkedIn and counts no call.

## API calls

Posting uses the versioned REST API under `https://api.linkedin.com/rest/`
with the headers `Linkedin-Version: YYYYMM` and
`X-Restli-Protocol-Version: 2.0.0`
([Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)).
The Share on LinkedIn page still shows the older `ugcPosts` and
`assets?action=registerUpload` calls; LinkedIn states that "the Posts API
replaces the ugcPosts API" and "the Images API replaces the Assets API",
and both new pages list `w_member_social` as enough for a member's post
([Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api),
[MultiImage API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/multiimage-post-api)).
Kongkow uses the new calls only.

The version is a constant in the code, the newest on the day the builder
starts (`202611` on 2026-12-27), and changes only in a Kongkow release.
Each version is "supported for a minimum of one (1) year"
([Versioning](https://learn.microsoft.com/en-us/linkedin/marketing/versioning)).

The token goes in an `Authorization: Bearer TOKEN` header on every call
([Authorization code flow](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow),
step 4). It is never part of a URL.

| Step | Request | Answer used | Source |
|---|---|---|---|
| Who am I | `GET https://api.linkedin.com/v2/userinfo` | `sub` (the member ID), `name` | [Sign In with OpenID Connect](https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/sign-in-with-linkedin-v2) |
| Start an image upload | `POST /rest/images?action=initializeUpload` `{"initializeUploadRequest":{"owner":"urn:li:person:SUB"}}` | `value.uploadUrl`, `value.image` (`urn:li:image:...`), `value.uploadUrlExpiresAt` | [Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api) |
| Upload the bytes | `PUT` the file to `uploadUrl`, bearer the same token | HTTP 201 | [Vector Asset API, Upload the image](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/vector-asset-api) ("The upload call requires a valid OAuth token in the 'Authorization' header") |
| Text post | `POST /rest/posts` with `author`, `commentary`, `visibility`, `distribution.feedDistribution: MAIN_FEED`, `lifecycleState: PUBLISHED`, `isReshareDisabledByAuthor: false` | 201, header `x-restli-id` (`urn:li:share:N` or `urn:li:ugcPost:N`) | [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api) |
| One image | the same, plus `content.media: {id: IMAGE_URN, altText}` | same | [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api), [Post schema](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/post-api-schema) |
| 2 to 4 images | the same, plus `content.multiImage.images: [{id, altText}, ...]` | same | [MultiImage API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/multiimage-post-api) |
| Live link | none: built as `https://www.linkedin.com/feed/update/URN/` | | [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api) (URL shape given for `ugcPost`) |

Bodies are JSON (`Content-Type: application/json`). Decode every answer
into a typed struct with a byte cap (64 KiB). `x-restli-id` must match
`^urn:li:(share|ugcPost):[0-9]+$` and `sub` must match
`^[A-Za-z0-9_-]{1,64}$`, or the answer is refused before either goes
into a body or a link.

### The publish sequence

1. The member ID from the channel (`member`); only when it is empty,
   `userinfo` first.
2. The call count (see "Limits"): refuse before any call when the post
   would pass the day's limit.
3. For each image, in post order: `initializeUpload`, then `PUT` the
   bytes to `uploadUrl`. The upload URL is checked before the PUT (see
   "Security").
4. `POST /rest/posts` once.
5. The result's `url` from `x-restli-id`. A missing or malformed header
   keeps the send `ok`, with a `warning` and no link.

LinkedIn documents no idempotency key for `POST /rest/posts`, and a
token with only `w_member_social` cannot read the member's posts
(`r_member_social` "is restricted and is available to approved users
only", [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)).
So Kongkow cannot learn whether a post went out after a timeout. Step 4
is never resent by Kongkow: a timeout or a connection lost after the
request was written fails the item with `TIMEOUT` and the hint "the post
may be on LinkedIn; look at your profile before you publish again". A
person decides whether to send it again. Steps 1 to 3 create nothing
visible, so a failure there is safe to retry by publishing again.
Kongkow keeps no image URN between sends: images uploaded before a post
was refused are uploaded again by the next send, 2 calls each.

## Limits and the checks before sending

Every check runs for every channel in `--to` before anything is sent, as
`post publish` does today. One failing channel stops the command.

| Limit | Value | Kongkow checks | Error |
|---|---|---|---|
| Text | 3,000 characters. Not stated in the API pages read; the Posts API answers `FIELD_LENGTH_TOO_LONG` past "the allowed maximum" ([Posts API, errors](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)) | The channel's own text (title, body or variant, signature) counted in UTF-16 code units, before escaping (see "Text format"); a count by code units is never lower than a count by characters | `POST_TOO_LONG`, names the channel and the signature as today |
| Calls per day | 150 requests per member per app, 100,000 per app, UTC day ([Share on LinkedIn, Rate limits](https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin)); limits "reset at midnight UTC" ([Rate limits](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/rate-limits)) | Kongkow counts every call it makes with a credential, per UTC day, in the store. A post costs 1 plus 2 per image (plus 1 when `member` is empty). When `calls_today + cost > 150`, nothing is sent. `--at` and `--next-slot` also add the cost of the pending items, on every channel that uses the same credential, due on the same UTC day, and refuse the one that would pass 150 | `QUOTA_REACHED` |
| Images per post | Multi-image 2 to 20 ([MultiImage API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/multiimage-post-api)) | Kongkow's post holds at most 4 images (`maxImages`) | `MEDIA_NOT_ALLOWED` |
| Image file | JPG, GIF or PNG, fewer than 36,152,320 pixels, GIF up to 250 frames ([Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api)) | Sniffed type `image/jpeg`, `image/png` or `image/gif`; width times height from `image.DecodeConfig` below 36,152,320; GIF frame count at most 250. WebP is refused for LinkedIn | `MEDIA_NOT_ALLOWED` |
| Image bytes | Not stated by LinkedIn | Kongkow's own cap of 10 MiB, so one post cannot send an unbounded upload | `MEDIA_NOT_ALLOWED` |
| Alt text | At most 4,086 characters ([MultiImage API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/multiimage-post-api), [Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api)) | Runes per alt text, for one image and for many | `MEDIA_NOT_ALLOWED` |
| Token age | 60 days | `ExpiresAt` in the past refuses the send before any call | `REMOTE_REFUSED`, hint to make a new token |

The call count is Kongkow's own record. LinkedIn does not offer a call
to read the member's remaining requests; its Developer Portal shows
usage on the app's Analytics tab only
([Rate limits](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/rate-limits)).
Calls made with the same token outside Kongkow are not counted, so a
`429` can still come; it maps to `QUOTA_REACHED` as well.

### Text format

`commentary` is in LinkedIn's "little text" format. "All reserved
characters need to be escaped with a backslash, even if those characters
are not used in one of the supported elements"; the reserved characters
are `| { } @ [ ] ( ) < > # \ * _ ~`
([Little text format](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/little-text-format)).

- Kongkow escapes every reserved character in the post text with one
  function, `linkedinEscape(text)`, with one exception: a `#` at the
  start of the text or right after whitespace, and directly followed by
  a letter or digit, is left as is, so `#release` stays a hashtag
  (`HashtagElement ::= '#' SINGLE_WORD`). Every other `#` is escaped, so
  the `#section` of a URL and `C#x` stay plain text.
- The fullwidth hashtag sign `＃` (U+FF03) is escaped too, wherever it
  stands. LinkedIn names it only as a sign of `HashtagTemplate`, not in
  the reserved list; escaping it keeps it plain text either way.
- An `@` is always escaped. Kongkow makes no mentions: a mention needs
  the other member's URN, which this product cannot look up.
- Links stay plain text in `commentary`. The Posts API "does not support
  URL scraping for article post creation"; an article post needs a title
  and a thumbnail set by the caller. So no link card is made, and
  `--dry-run` says so in `detail`. `--no-card` does not change what
  LinkedIn gets.

## Images

LinkedIn takes an upload, so Kongkow sends the post's own files; no
public folder is needed (unlike Threads).

- Before any call, each file passes the checks above.
- `initializeUpload` sends the body in the table above. The answer's
  `uploadUrl` must pass the upload URL rule in "Security", or the send
  stops with `REMOTE_REFUSED` before the token is sent there.
- The `PUT` carries the file bytes with the sniffed `Content-Type`, the
  bearer token and a 60-second timeout. Any answer other than 2xx fails
  the send; nothing is posted.
- The Images API has no synchronous upload ("SYNCHRONOUS_UPLOAD is not
  supported in Images API"), and a token with only `w_member_social`
  "would be unable to perform a GET call for rest/images" on the
  versioned API ([Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api)).
  So Kongkow cannot poll the image status. It waits 3 seconds after the
  last upload, then posts. The builder checks by hand before the first
  release that a 4-image post made this way shows every image (see "Not
  verified").

## Token lifetime

Facts from [Authorization code flow](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow):
"Currently, all access tokens are issued with a 60-day lifespan", and
"LinkedIn does not generate long-lived access tokens". Refresh tokens
"are available for a limited set of partners"
([Programmatic refresh tokens](https://learn.microsoft.com/en-us/linkedin/shared/authentication/programmatic-refresh-tokens)),
not for a self-serve app. The token introspection call needs the client
secret ([Token introspection](https://learn.microsoft.com/en-us/linkedin/shared/authentication/token-introspection)).

- No refresh: the person makes a new token in the Token Generator and
  runs `kongkow credential token edit NAME`.
- `ExpiresAt` is set on `add` and `edit` to that moment plus 60 days,
  with `vault.SetExpiring`. It is an upper bound: a token made earlier
  and pasted later expires sooner. `test` and `info` say "expires by".
- Kongkow does not call `introspectToken`, because that needs the client
  secret, which it never holds.
- `doctor` warns when a LinkedIn token has fewer than 7 days left by
  `ExpiresAt`, without the network, as it does for Threads.
- A `401` from LinkedIn means the token expired or was revoked (the
  member can revoke it in their privacy settings,
  [Error handling](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/error-handling)).
- A new token with different scopes invalidates the earlier ones: "If you
  request a different scope than the previously granted scope, all the
  previous access tokens are invalidated"
  ([Authorization code flow](https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow)).
  `--help` tells the person to keep the same three scopes.

## Errors

LinkedIn's error body is `{"message", "serviceErrorCode", "status"}`
([Error handling](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/error-handling)).
The Posts API names its error messages per status, such as
`FIELD_LENGTH_TOO_LONG` and `ACCESS_DENIED`
([Posts API, errors](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)).
Kongkow decodes the body with a 64 KiB cap, keeps `status`,
`serviceErrorCode` and a cleaned `message` (control characters out, the
token replaced by `hide`), and maps in this order:

| LinkedIn answer | Kongkow code | Hint |
|---|---|---|
| No answer, refused connection, DNS failure | `CONNECT_FAILED` | |
| No answer in time (30 seconds per call, 60 for an upload) | `TIMEOUT` | after `POST /rest/posts`: "the post may be on LinkedIn; look at your profile before you publish again" |
| `401` | `REMOTE_REFUSED` | "the LinkedIn token expired or was revoked; make a new one in the Token Generator and run kongkow credential token edit NAME" |
| `403` | `REMOTE_REFUSED` | "the token lacks w_member_social, or the app lacks Share on LinkedIn; make a token with openid profile w_member_social"; when the call named the member stored on the channel, also that the token may belong to another member, which `channel linkedin test NAME` tells |
| `429` | `QUOTA_REACHED` | "LinkedIn's daily limit is reached; it resets at midnight UTC" |
| `426` | `REMOTE_REFUSED` | "this Kongkow uses a LinkedIn API version that LinkedIn retired; update Kongkow" ([Error handling](https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/error-handling)) |
| `400` with `FIELD_LENGTH_TOO_LONG` | `POST_TOO_LONG` | the local check should have caught it; the test suite pins that it does |
| `400` or `422` with another message | `REMOTE_REFUSED` | the cleaned message and the status |
| `409` | `REMOTE_REFUSED` | "a write conflict; publish again" (LinkedIn: "Retry the request") |
| `500`, `503` | `REMOTE_REFUSED` | the status; Kongkow does not retry `POST /rest/posts` |
| An `uploadUrl` that fails the host rule | `REMOTE_REFUSED` | "LinkedIn returned an upload address Kongkow does not send the token to" |
| `x-restli-id` missing or malformed on a 201 | ok, with `warning` | no link |

No new error codes: `QUOTA_REACHED` (exit 5) already exists for a
network's own quota, and every other case fits a code in section 8 of
[command-structure-v1.md](command-structure-v1.md). The section 8 row
for `QUOTA_REACHED` gets "and `linkedin`" beside "new, with `threads`".

## Security

| Boundary | Rule |
|---|---|
| The token | Only in the vault, tied to provider `linkedin` and host `api.linkedin.com`. Read through `needLogin` right before a call. Sent only in the `Authorization` header, to the hosts in the next row, never in a URL, an argument, a log line, an error, `--dry-run` output or an agent's view. `show` names the credential only |
| Hosts | Calls carrying the token go to `api.linkedin.com` (a constant; a variable for tests, set only from `_test.go`), and the upload `PUT` to the `uploadUrl` only when it is `https`, has no user info, and its host and path start are one of `api.linkedin.com/mediaUpload/` or `www.linkedin.com/dms-uploads/` (the two shapes LinkedIn's pages show). That list is a constant beside the base. No redirect is followed from any of them |
| The client secret | Never asked for, never stored. No Kongkow command takes it |
| Answers | Typed structs, 64 KiB cap per answer; `sub` and `x-restli-id` checked against the patterns in "API calls" before use; the image URN must match `^urn:li:image:[A-Za-z0-9_-]+$` before it goes into a post body |
| Text sent | Escaped by `linkedinEscape`, so post text cannot make a mention or a template |
| Text shown back | The member name and error messages are cleaned as feed text, as today |
| Agent guard | Unchanged rules: `channel linkedin add` with a credential, edits of `--credential`, `--visibility` and `--protected` are person only; a protected channel needs a person's `--yes` to publish. `credential token add/edit` is person only |
| Logging | Nothing new is logged except the publish result Kongkow already records (channel, time, URL, error code) |

## Scheduling

LinkedIn's member post API has no scheduled publishing in the pages read,
so every LinkedIn item is `held_by: local`: the scheduler sends it when
due, with this computer on. The scheduler reads the variant and
signature when it sends, checks the length and the call count again, and
refuses a token past `ExpiresAt`. A failed item stays `failed` and is
not retried silently; after a `TIMEOUT` on the post call it never is,
because the post may exist.

## Code shape for the builder

- `store.LinkedIn = "linkedin"` with its own case in `Publish`, `Test`,
  `accountInfo`, `CredentialHost` (`api.linkedin.com`), `publishLimits`
  (3000, 4, 10 MiB), `uploadsMedia` (true) and `vault.KindFor`
  (`Token`). The provider list in `internal/cli/channel.go` gets
  `linkedin` with field `visibility`, optional, and a `linkedinSetup`
  help text; `--provider` of `credential token add` gets `linkedin`.
- The channel gets two fields: `visibility` (`public` or `connections`,
  empty means `public`) and `member` (the `sub`). Additive: other
  providers leave them empty.
- One file `internal/dest/linkedin.go` holds the calls above behind one
  entry point per command, `linkedinEscape`, the upload URL rule and the
  UTF-16 length rule `linkedinLength(text)` used by `CheckLength` for
  this provider only.
- The call count is one small record per credential in the store:
  `{day: "YYYY-MM-DD" (UTC), calls: N}`, incremented before each call
  and reset when the UTC day changes. It is written in the same store
  transaction style as the scheduled items.
- `storeValue` in `internal/cli/credential.go` sets `ExpiresAt` for
  `linkedin` as described; `doctor` extends its 7-day check to
  `linkedin`.
- New output fields (`visibility` and `member` on the channel;
  `calls_today`, `api_version`, `image_pixels` and `token_expires_at`
  from `info`; `member`, `token_expires_at`, `calls_today` and `warning`
  from `test`) are added to `internal/cli/data-fields.json`, which the
  contract test reads.
- Docs in the same pull request: section 5.2 provider table and its
  `channel P edit` row (add `--visibility` to the person-only flags),
  the section 15 row on `CONFIRM_REQUIRED` for the guarded `channel
  edit` flags (add `--visibility`), 5.5 kinds
  table, the section 8 `QUOTA_REACHED` row, the `channel linkedin add
  --help` setup steps, README channel list, the agent skill's channel
  list.

## Tests the builder writes

Stand-in servers are `httptest` servers that answer with the shapes cited
above; the LinkedIn base and the upload host list point at them from
`_test.go`. No test calls LinkedIn.

1. Text post: one `POST /rest/posts` with `Linkedin-Version`,
   `X-Restli-Protocol-Version: 2.0.0`, `author` `urn:li:person:SUB`,
   `visibility` from the channel, the escaped text with signature; the
   result `url` is built from `x-restli-id`.
2. One image and four images: `initializeUpload` with the exact body
   `{"initializeUploadRequest":{"owner":"urn:li:person:SUB"}}`, a `PUT` per image with the bytes, then one post with
   `content.media` (one) or `content.multiImage.images` in post order
   (four), each with `altText`.
3. The token never appears in any request URL, in any error string, in
   `--dry-run` output, or in a captured log; the stand-in fails the test
   when a query holds the token.
4. Hosts: an `uploadUrl` on another host, on `http`, with user info, or
   on `www.linkedin.com` outside `/dms-uploads/` receives no request and
   the send fails with no post made; a redirect from the API host is not
   followed.
5. Length: strings at 2,999, 3,000 and 3,001 UTF-16 units, with emoji,
   flags, CJK and many reserved characters; 3,001 gives `POST_TOO_LONG`
   and no request is sent; the length is counted before escaping.
6. Escaping: every reserved character comes out with a backslash; `#tag`
   stays a hashtag at the start and after a space; `# tag`, `#` at the
   end, `C#`, `C#x`, `a#b` inside a URL (`https://example.com/a#b`) and
   `＃tag` are escaped; `@name` is escaped; a URL with `_` and `(` is escaped as text.
7. Call count: 146 calls used and a post with 2 images (cost 5) gives
   `QUOTA_REACHED` with no request; the count resets at the UTC day
   change on a fake clock; `--at` with pending items on two channels
   that share the credential, on the same UTC day, is refused when their sum passes 150; a `429` maps to
   `QUOTA_REACHED`.
8. Images: a WebP file, a PNG of 36,152,320 pixels, a GIF of 251 frames,
   a file of 10 MiB plus one byte and an alt text of 4,087 characters
   each give `MEDIA_NOT_ALLOWED` with no request; a non-2xx `PUT` fails
   the send with no post.
9. `POST /rest/posts` times out: no second post request is sent, the item
   is `failed` with `TIMEOUT` and the hint, and the scheduler does not
   send it again.
10. `member` empty: `userinfo` is called once, the `sub` is stored; a
    `sub` with a `/` or longer than 64 characters is refused.
11. Malformed `x-restli-id` on 201: `ok` with a `warning` and no `url`.
12. Error mapping: each row of the table above, from a stand-in body in
    LinkedIn's shape.
13. Token age: `ExpiresAt` set to add time plus 60 days; a token past it
    is refused before any call; `doctor` warns at 6 days and not at 8.
14. Agent guard: an agent's `channel linkedin edit --visibility` is
    refused with `NEEDS_PERSON`; a protected LinkedIn channel refuses an
    agent's publish with `PROTECTED_CHANNEL`.
15. Approval digest: an image changed after a person's yes holds the
    item, as on the other networks.
16. `--visibility everyone` is `USAGE`; absent is `public`.

## Left out, and why

| Left out | Why |
|---|---|
| Company pages | Need `w_organization_social` and a page role; not part of the self-serve product |
| An OAuth flow inside Kongkow | PKCE needs LinkedIn to enable it per app; the standard flow needs the client secret and an `https` redirect; the Token Generator gives the same token with no server and no secret |
| Refresh tokens | Only for approved partners; a self-serve app gets none |
| Mentions | Need the other member's URN, which `w_member_social` cannot look up |
| Link cards (article posts) | The Posts API does not scrape URLs; a card needs a title and a thumbnail set by the caller, which Kongkow's post does not hold |
| Video, documents, polls | Kongkow posts hold images only |
| More than 4 images | The post model caps at 4 for every network |
| Reading, editing or deleting posts | Reading needs `r_member_social`, which is restricted; Kongkow does not edit or delete live posts on any network |
| An automatic resend after a timeout | No idempotency key and no way to read the member's posts; a resend could post twice |
| The older `ugcPosts` and `assets` calls | Replaced by the Posts and Images APIs |

## Not verified in LinkedIn's docs

- The 3,000-character limit of `commentary`: the API pages read give no
  number, only `FIELD_LENGTH_TOO_LONG`. Kongkow uses 3,000 and counts in
  UTF-16 units; the builder posts 3,000 and 3,001 by hand once before
  release and adjusts the constant if LinkedIn's answer differs.
- Whether the length is counted before or after little-text escaping.
- Whether the 150-a-day member limit counts the image upload `PUT`.
  Kongkow counts it, which can only refuse early.
- Whether a post made right after an upload shows the image, since
  status cannot be read with `w_member_social`; the 3-second wait is a
  guess to check by hand.
- That `sub` from `userinfo` is the ID in `urn:li:person:ID`: the Share
  on LinkedIn page says to get the Person URN through OpenID Connect,
  but does not spell out the mapping.
- The link shape for `urn:li:share:N`: the docs give
  `https://www.linkedin.com/feed/update/urn:li:ugcPost:<id>/` only.
- Whether an escaped URL in `commentary` is still made a link.
- Whether the Token Generator offers the scopes `openid` and `profile`
  together with `w_member_social`; the page says "select OAuth flow and
  permission scopes" without listing them.
- The image upload byte limit: none is published; 10 MiB is Kongkow's.

## Depends on

`internal/dest/social.go` (`needLogin`, `CredentialHost`,
`publishLimits`, `CheckLength`), `internal/dest/media.go`
(`uploadsMedia`, `loadImages`, `maxImages`), `internal/dest/info.go`,
`internal/vault/vault.go` (`KindFor`, `SetExpiring`),
`internal/cli/credential.go` (`binding`, `storeValue`),
`internal/cli/channel.go` (`providers`), `internal/cli/doctor.go`,
`internal/cli/schedule.go` (`approval`, `runItem`).
