# Media per channel (design)

Status: built, released in v1.2.0.
Read against the code on main at `825d038` (after the retry with a
waiting state) and the networks' media docs on 2026-12-28.
Issue: #135.

## Problem and goal

A post has one image list and one alt text list (`media`, `alt`), and
every channel gets them. Networks differ: Instagram takes only JPEG
between 4:5 and 1.91:1, Bluesky takes about 1 MB per image, LinkedIn
counts pixels and GIF frames. Today a person who wants a square crop for
Instagram and a wide one for LinkedIn needs two posts.

Goal:

- One post can hold its own image set and alt text for a channel, beside
  the post's own set.
- A channel without its own set gets the post's set, as today.
- Every channel's set is checked against that channel's limits before
  anything is sent or scheduled.
- A person's yes to a protected channel covers the images and alt text
  that channel gets.

This follows [text-per-channel.md](text-per-channel.md): same flag,
same key (the channel name), same handling on channel rename and remove.
A channel's set is stored on the post under `media_variants`, a map from
channel name to the Go type `store.MediaSet`.

## What the person does

### Once: nothing new

No new credential, permission or setting.

### The commands

```
kongkow post edit NAME --for CHANNEL --media a.jpg,b.jpg --alt "A" --alt "B"
kongkow post edit NAME --for CHANNEL --alt "A" --alt "B"     # alt only, on the channel's own set
kongkow post edit NAME --for CHANNEL --media ''              # clears the channel's set
kongkow post edit NAME --for CHANNEL --no-media              # this channel gets no images
kongkow post edit NAME --for CHANNEL --body TEXT --media a.jpg   # text and images in one write
```

- `--for CHANNEL` now takes `--media` and `--alt` as well as `--body` or
  `--body-file`. With `--title`, `--tags` or `--group` it stays a usage
  error.
- `--media` with `--for` replaces the channel's whole set and clears its
  alt texts, as `--media` does on the post. Paths are kept as full paths
  (`mediaFiles`), and each file must be there and be an image.
- `--alt` with `--for` and no `--media` sets the alt texts of the
  channel's own set. A channel with no own set gets `USAGE`: give
  `--media` first. It does not copy the post's set, because a copy would
  stop following later edits of the post's images.
- An empty `--media ''` with `--for` clears the channel's set; the channel
  falls back to the post's set.
- `--no-media` with `--for` stores an empty set that is present: that
  channel sends no images while the post has some. It excludes `--media`
  and `--alt` (`USAGE`); `--media ''` clears it like any set. Without
  `--for` it is a usage error. On Instagram, which needs an image, a
  `--no-media` set fails the publish check with `MEDIA_NOT_ALLOWED`.
- `post show` prints the sets: in JSON the field `media_variants`, a map
  from channel name to `{media, alt}`; in text one block per channel,
  after the text variants.

### Examples of output

`kongkow post publish launch --to ig,li` when the Instagram set has a
wide image:

```
MEDIA_NOT_ALLOWED: channel ig (instagram): media /home/me/wide.jpg: it is 2000x800; instagram takes an aspect ratio of 4:5 to 1.91:1
hint: change the images for this channel with `kongkow post edit NAME --for CHANNEL --media a.jpg,b.jpg`
```

`kongkow post publish launch --to ig,li --dry-run` (text; in JSON each
row has `media` and `media_from`, `channel` or `post`):

```
launch → ig  would_publish  ...
  images: /home/me/square.jpg (own set for ig)
launch → li  would_publish  ...
  images: /home/me/wide.jpg (the post's images)
```

## What is sent

- `contentFor` (`internal/cli/post.go`) is the one place that builds what
  a channel gets. It takes `Media` and `Alt` from the channel's own set
  when one exists, else from the post. Every send path already goes
  through it (`post publish` now, `--at`, `--next-slot`, the scheduler,
  `schedule retry`, `--resume`, the lost-send check), so none of them
  changes.
- A thread chain: `PublishChain` puts `c.Media` and `c.Alt` on part 1
  (`internal/dest/chain.go`). Since `c` comes from `contentFor`, part 1
  gets the channel's set with no change in `dest`.
- Networks that do not take images (folder, Telegram) list the media
  paths in the text, as today (`postText`). They list the channel's own
  set when it has one.
- The scheduler reads the set when it sends, so an edit made after
  scheduling counts, and checks it again first.

## Limits and the checks before sending

### Per network

The values Kongkow checks today, and what the network's page says.

| Channel | Count | Types | Size per image | Pixels, ratio, frames | Alt text | Source doc |
|---|---|---|---|---|---|---|
| Mastodon | 4 | JPEG, PNG, GIF, WebP | 16 MiB | none checked; the server scales down to 8.3 megapixels | 1,500 | [Posting](https://docs.joinmastodon.org/user/posting/) ("Up to 4 images", "PNG, JPG, HEIF, WEBP, AVIF up to 16MB"); a server's own values are in `GET /api/v2/instance`, `configuration.media_attachments` ([Media](https://docs.joinmastodon.org/methods/media/)) |
| Bluesky | 4 | JPEG, PNG, GIF, WebP | 1,000,000 bytes | none checked | 1,500 (Kongkow's shared cap) | not read on the day; see "Not verified" |
| Threads | 4 (Kongkow's cap) | JPEG, PNG | 8 MiB | none checked today | 1,000 | [Overview](https://developers.facebook.com/docs/threads/overview/) (JPEG and PNG, "8 MB maximum", ratio "10:1", minimum width 320, carousel 2 to 20); [Publishing](https://developers.facebook.com/docs/threads/reference/publishing) ("maximum length of `alt_text` is 1,000 characters") |
| Instagram | 4 (Kongkow's cap) | JPEG | 8 MiB | ratio 4:5 to 1.91:1 | 1,000 | [IG User Media](https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media) (JPEG, "8 MB maximum", "4:5 to 1.91:1", width 320 to 1440 scaled, carousel up to 20, alt text "up to 1000 character") |
| Facebook Page | 4 (Kongkow's cap) | JPEG, PNG, GIF (Kongkow's choice) | 4 MiB | none | 1,500 (Kongkow's shared cap) | [Page photos](https://developers.facebook.com/docs/graph-api/reference/page/photos/) (.jpeg, .bmp, .png, .gif, .tiff; "4MB"; no count for a multi-photo post) |
| LinkedIn (member) | 4 (Kongkow's cap) | JPEG, PNG, GIF | 10 MiB (Kongkow's cap) | fewer than 36,152,320 pixels; GIF up to 250 frames | 4,086 | [Images API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api) |
| Telegram, Folder | no upload; paths listed in the text | | | | | local |

This design keeps these values. It moves no limit; it only applies the
existing checks (`loadImages`, `instagramImageCheck`,
`linkedinImageCheck`, `mediaImages`) to the set each channel gets. Where
a page allows more than Kongkow (Threads and Instagram carousels up to
20) the cap of 4 stays; raising it is separate work.

### The checks

| Check | When | Rule | Error |
|---|---|---|---|
| Files exist | `post edit --for --media` | Each path is a regular file (`mediaFiles`) | `USAGE` |
| Files are images | `post create --media`, `post edit --media`, with or without `--for` | JPEG, PNG, GIF or WebP by the first bytes, not the name (`dest.ImageFile`), whatever the channel. A post stored before this check keeps its file, shows and can be edited; `--media` replaces or removes it | `USAGE`, naming the file and its type |
| Text in paths and alt | `post edit --for` | No control character or one that reorders text (`checkTexts`) | `USAGE` |
| Alt count | `post edit --for` | At most one alt per image of that set (`checkAlt`) | `USAGE` |
| Alt without a set | `post edit --for --alt` | The channel has its own set | `USAGE` |
| Channel exists | `post edit --for` | `s.Channels[ch]` | `CHANNEL_NOT_FOUND` |
| Count, type, size, pixels, ratio, frames, alt length | every `post publish` (now, `--at`, `--next-slot`, `--dry-run`, `--resume`), the scheduler, `schedule retry` | `dest.CheckMedia` on the content `contentFor` builds for that channel | `MEDIA_NOT_ALLOWED`, naming the channel and the file |
| Instagram needs an image | as above | the set the channel gets holds at least one; a `--no-media` set holds none | `MEDIA_NOT_ALLOWED` |
| Image host serves the same bytes (Threads, Instagram) | send and `--dry-run` | `mediaImages` on the channel's set | `MEDIA_NOT_ALLOWED` |

One failing channel stops the whole command and nothing is sent, as
today. The scheduler today checks the text again before a send but not
the media; it gains `checkMedia` next to `checkSendText`, so a set
changed after scheduling fails its item before any upload. The builder
runs `checkMedia` before the `store.Update` that claims the item (it
reads files, and this design reads no file while the store is held).
There is no second digest compare inside the claim. The gap between the
check and the claim is covered by the send itself: every send in `dest`
runs `loadImages` again on the bytes it sends, so a set changed in
between still fails before any upload. That failure carries `dest`'s
own message (such as `media /x.png is text/plain; ...`) as the item's
result, not `MEDIA_NOT_ALLOWED` with the channel's hint: the scheduler's
check before the claim is what gives the code, and test 12 expects the
code only for a set changed before that check.

A waiting item (`schedule retry`, the scheduler's resend after a wait)
whose channel set changed since its send is refused first as a changed
post (`CONFIRM_REQUIRED`), because the set is in the digest of what was
sent; its media check runs after that one and so catches only limits
that changed, not a changed set. A protected item still goes
through `unapproved` in the claim exactly as today; that existing check
hashes files under the lock, and this design adds no such read.

`--resume` (`internal/cli/lost.go`, `sendItem` and the check around it)
builds its content through `sendContent` too. A set changed since the
lost send changes the digest, because the digest covers the file bytes,
so `--resume` stops at `CONFIRM_REQUIRED` before any media check or
upload.

## Errors

No new code.

| Case | Code | Exit |
|---|---|---|
| A channel's set breaks its network's limit | `MEDIA_NOT_ALLOWED` | 2 |
| Instagram with no image in either set | `MEDIA_NOT_ALLOWED` | 2 |
| `--for` with `--title`, `--tags` or `--group`; `--alt` with no set; `--no-media` with `--media` or `--alt`, or without `--for`; too many alt texts; a missing file, or one that is not an image | `USAGE` | 2 |
| `--for` names no channel | `CHANNEL_NOT_FOUND` | 3 |
| A set changed after a person's yes to a protected channel | `PROTECTED_CHANNEL` (the item fails, as for a changed text) | 6 |
| A set changed after a send whose answer was lost | `CONFIRM_REQUIRED` | 6 |

The hint of `MEDIA_NOT_ALLOWED` names `post edit NAME --for CHANNEL
--media` when the failing set is the channel's own, and `post edit NAME
--media` when it is the post's.

## Approval and the digests

- `approval` (`internal/cli/schedule.go`) hashes the post's `Media`,
  `Alt` and the bytes of each file. That part stays as it is, so the
  digests of items approved before this change still match.
- A channel with its own set adds one more entry,
  `{"media_for": [media, alt]}`, appended last to the hashed list, after
  the signature and `no_card`; the bytes of each file of the channel's
  set are hashed after the post's files. A `--no-media` set adds the
  entry with two empty lists and hashes no file of its own, so it
  differs from no override. A channel without its own set hashes exactly
  as today.
- Because the post's own images stay in every digest, editing them
  holds a protected channel's yes even when that channel has its own set
  and sends none of them. This holds more than it must; it never lets a
  change through. A person says yes again with `--yes`.
- `partsDigest` and `itemApproval` call `approval`, so a chain's yes
  covers part 1's images too.
- `SentDigest` is `approval` (`lost.go`), so the lost-send check sees a
  changed set as a changed post (`CONFIRM_REQUIRED`).
- A set for another channel does not touch a channel's yes.
- The message of `unapproved` already names "one of its image files";
  it adds "its images for channel X".

## Who may run it

`post edit --for` with media follows `post edit` in section 6 of
[command-structure-v1.md](command-structure-v1.md): an agent and a
person may both run it. A protected channel's item is held until a
person says yes again, as for a changed text.

## Security

| Boundary | Rule |
|---|---|
| Paths from the person | Turned into full paths at edit time and checked as regular files; read again at send. A path is a local file the person chose; Kongkow never deletes or writes it |
| Image bytes | Read with the size cap first (`os.Stat` before `os.ReadFile`), type from the bytes (`http.DetectContentType`), not the extension; pixel and frame counts from the header (`image.DecodeConfig`, the GIF frame walk with its stop at 250) |
| Alt text | Stored as typed, with the checks of a body; sent as a form field or JSON value, never built into a URL |
| Approval | The digest covers the bytes of each file the channel gets. A file swapped on disk after a yes holds the item |
| Image host fetch | Unchanged: the link card's fetch rules, no credential, same SHA-256 |
| Local files | An agent with edit rights can point an unprotected channel's set at any local image file. The same exposure exists today through the post's own `--media`; type detection from the bytes refuses anything that is not an image, and this design does not widen it |
| Abuse case | An agent with edit rights swaps a protected channel's images after a person's yes, to post other pictures: the digest differs and the item fails with `PROTECTED_CHANNEL` (test 9) |

## Code shape for the builder

- `internal/store/store.go`: on `Post`, `MediaVariants
  map[string]MediaSet` with `json:"media_variants,omitempty"`; `MediaSet`
  holds `Media []string` and `Alt []string` with the tags of the post's
  fields. A present key with an empty `Media` is a `--no-media` set; the
  map key, not the list, marks the override.
- `internal/cli/post.go`: `editVariant` accepts `--media` and `--alt` and
  writes text and set in one `store.Update`; `mediaFor(p, c)` returns the
  set a channel gets; `contentFor` uses it; `post show` prints
  `media_variants`; `--dry-run` prints which set each channel gets.
- `internal/cli/schedule.go`: `approval` as above; the scheduler and
  `retry.go` call `checkMedia` beside `checkSendText`.
- `internal/cli/channel.go`: rename moves and remove drops
  `MediaVariants[name]`, next to `Variants`.
- `internal/dest`: no change. `CheckMedia` and `loadImages` already take
  the content; the error gains the channel name in the CLI wrapper.
- No new dependency.
- Docs in the same pull request: section 5.3 of
  [command-structure-v1.md](command-structure-v1.md) (`post edit --for`
  with `--media` and `--alt`, `post show` `media_variants`, the publish
  check sentence), section 7 (the field), the README, the agent skill's
  post notes, and [text-per-channel.md](text-per-channel.md) (`--for` no
  longer refuses `--media` and `--alt`).

## Store change

None in the format. `media_variants` is an additive JSON field; the store
stays at format 4, and no migration step runs. Format 4 is in no release,
so no released binary reads a store that holds the field.

## Tests the builder writes

Stand-in servers as today; no test calls a network.

1. `post edit --for ig --media a.jpg --alt A` stores the set; `post show`
   prints it in JSON and text; `--media ''` clears it; a clear with no set
   reports `unchanged`.
2. `--for` with `--alt` and no set is `USAGE`; with `--title`, `--tags`
   or `--group` is `USAGE`; more alt texts than images is `USAGE`; a
   missing file, or one that is not an image by its content, is `USAGE`;
   an unknown channel is `CHANNEL_NOT_FOUND`.
3. `--for ch --body T --media a.jpg` writes both in one store write.
4. Fallback: a channel with no set gets the post's media and alt;
   a channel with a set gets only its own (each stand-in counts the
   uploads and checks the bytes and alt it received).
5. Per network, a set that breaks one limit and a post set that fits:
   Mastodon 5 images; Bluesky 1,000,001 bytes; Threads a GIF; Instagram a
   PNG, a 2000x800 JPEG and an alt of 1,001 characters; Facebook a WebP;
   LinkedIn 36,152,320 pixels and a GIF of 251 frames. Each is
   `MEDIA_NOT_ALLOWED`, names the channel, and no request goes out to
   any channel of the command.
6. The reverse: the post's set breaks Instagram's ratio but the
   Instagram channel's own set fits; the publish goes to both.
7. Instagram with an empty post set and an own set sends; with neither
   is `MEDIA_NOT_ALLOWED`.
8. Chain: `--thread` to Bluesky with an own set puts those images on
   part 1 only; later parts carry none.
9. Protected channel: a person's `--at --yes`; then the channel's set or
   one of its files changes; the scheduler fails the item with
   `PROTECTED_CHANNEL`. A change to another channel's set does not.
10. Old digests: an item approved before this change, on a post with no
    sets, still matches after it (a fixed digest in the test).
11. Lost send: a send `unknown`, then the channel's set changes; `--resume`
    gives `CONFIRM_REQUIRED`.
12. Scheduler: a set edited after scheduling to break the limit fails the
    item with `MEDIA_NOT_ALLOWED` and makes no upload; `schedule retry` of
    a waiting item whose set changed is refused with `CONFIRM_REQUIRED`
    before any send (see "The checks").
13. Channel rename moves the set; channel remove drops it.
14. Folder and Telegram list the channel's own paths in the text.
15. Threads and Instagram: `mediaImages` fetches the channel's set, not
    the post's (the stand-in image host logs the paths).
16. `--dry-run` prints which set each channel gets and sends nothing.
17. `--no-media`: stored as a present empty set (JSON `"ch": {}`); that
    channel's stand-in gets no upload while another channel gets the
    post's images; the approval digest differs from no override and from
    the post's set, and a protected item approved before `--no-media` is
    held; on Instagram the publish is `MEDIA_NOT_ALLOWED`; `--no-media`
    with `--media`, with `--alt`, or without `--for` is `USAGE`;
    `--media ''` clears it.

## Left out, and why

| Left out | Why |
|---|---|
| A set per channel kind (all Mastodon channels) | A second key space beside channel names: an order of precedence to learn, and a kind has no rename or remove to follow. A person can give the same set to each channel |
| Raising the cap of 4 to 20 for Threads and Instagram carousels | A change of limits, separate from where the set comes from |
| Reading each Mastodon server's limits from `/api/v2/instance` | Kongkow checks the documented defaults; a server's own values are separate work |
| Cropping or converting images | Kongkow sends the person's bytes; changing them is out of scope |
| Video | No channel sends video today |

## Decisions

- Key: the channel name, as text per channel.
- Flag: `--for CHANNEL` with `--media` and `--alt`, the same flags as on
  the post.
- Fallback: a channel with no set gets the post's set, whole. Alt texts
  never mix: a channel's set uses only its own alt texts.
- A chain's part 1 takes the set from `contentFor`; `dest` does not
  change.
- Store: one additive field, no format step.
- The approval digest covers the set a channel gets, and stays the same
  as before for a channel without one.
- No new error code.
- A channel can send no images while the post has some: `--no-media`,
  stored as an empty set that is present, covered by the digest.
- `--alt` alone on a channel with no set is `USAGE`; it does not copy the
  post's paths, because a copy would stop following later edits of the
  post's images.

## Not verified

- Bluesky: the image lexicon (`app.bsky.embed.images`) was not read on the
  day: the docs site redirected to a page that rendered empty, and the
  lexicon file addresses tried answered 404. The count of 4 and the
  1,000,000 bytes are Kongkow's current values, not a page read today.
  An alt text limit and an aspect ratio rule are not confirmed.
- Mastodon: no alt text length is stated on the pages read; 1,500 is
  Kongkow's current value. The posting guide allows one animated GIF per
  post; Kongkow's check allows a GIF anywhere within the 4 images and
  does not count GIFs, and this design does not add that check. The
  posting guide is for the default server; a server may set other
  limits.
- Threads: the 10:1 ratio and the 320 minimum width are stated but
  Kongkow checks neither today; this design does not add them.
- Facebook Page: no count for a multi-photo post and no pixel limit on
  the page read (served in Indonesian); whether alt text can be sent is
  not checked.
- LinkedIn: the 10 MiB cap is Kongkow's own, not a stated limit; the page
  read is the Marketing version of the Images API, and the member API
  is assumed to share its limits. The multi-image count is not stated.
- Telegram: the photo limits of `sendPhoto` were not read (the page was
  read only to 100,000 characters); Kongkow does not upload to Telegram
  today.

## Depends on

`internal/cli/post.go` (`editVariant`, `contentFor`, `contentOf`,
`checkMedia`, `mediaFiles`, `checkAlt`), `internal/cli/schedule.go`
(`approval`, `unapproved`), `internal/cli/chain.go` (`partsDigest`,
`itemApproval`), `internal/cli/lost.go`, `internal/cli/retry.go`,
`internal/cli/channel.go`, `internal/dest/media.go` (`CheckMedia`,
`loadImages`), `internal/dest/chain.go` (`PublishChain`),
`internal/dest/threads.go` (`mediaImages`), `internal/dest/instagram.go`,
`internal/dest/linkedin.go`, `internal/dest/facebook.go`,
`internal/store/store.go` (`Post`), `docs/design/text-per-channel.md`,
`docs/design/idempotent-publish.md`, `docs/design/retry-waiting.md`,
`docs/design/command-structure-v1.md` sections 5, 6, 7 and 8.
