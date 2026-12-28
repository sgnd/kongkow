# Text per channel (design)

Status: built on main, not yet in a release.
Issue: [#111](https://github.com/sgnd/kongkow/issues/111).

## Problem and goal

One post often needs different words on different networks: a short
text for Bluesky, a longer one for Mastodon, a note for a Telegram chat.
A variant keeps that text on the post, so one post can go to every
channel without a copy per network.

## Commands

```
kongkow post edit NAME --for CHANNEL --body TEXT
kongkow post edit NAME --for CHANNEL --body-file FILE   # - reads stdin
kongkow post edit NAME --for CHANNEL --body ''          # clears it
```

- `--for` takes one channel and changes only that channel's text and
  images. It needs `--body`, `--body-file`, `--media`, `--alt` or
  `--no-media` ([media-per-channel.md](media-per-channel.md)); with
  `--title`, `--tags` or `--group` it is a usage error. An empty text clears the
  variant, as an empty value clears a field on `post edit`.
- `post show` prints the variants: in JSON the field `variants`, a map
  from channel name to text; in text one block per channel.

## What is sent

- `post publish` now, `--at`, `--next-slot` and the scheduler send the
  channel's variant where one exists, else the body. The title, images
  and alt text are the post's. The channel's signature is still added
  after it. All paths build the text in one place (`textFor` and
  `contentFor` in `internal/cli/post.go`).
- The scheduler reads the variant when it sends, so an edit made after
  scheduling counts, and checks the length again first.
- `--dry-run` prints in `text` what each channel would get.

## Checks

- A variant is stored as typed, with the checks of a body: a control
  character other than a line break or a tab, or a character that
  reorders text, is refused (`USAGE`); so is a text of only spaces.
- The length check runs on each channel's own text against that
  channel's limit. `POST_TOO_LONG` names the channel; nothing is sent or
  scheduled.
- A protected channel's approval covers the text sent to it, variant
  included. A variant changed after a person said yes holds the item: it
  fails with a message that names the channel's text, and nothing is sent
  until a person publishes it again with `--yes`. A variant for another
  channel does not touch the yes. Without a variant the digest is the one
  items approved before variants existed carry.

## Channels that are not there

- `--for` a channel that does not exist is refused with
  `CHANNEL_NOT_FOUND`: a typo would otherwise store a text nothing sends.
- `channel PROVIDER remove` drops every post's variant for that channel;
  `channel PROVIDER rename` moves it to the new name. A variant therefore
  never points at a missing channel, and publish has nothing to ignore.

## Depends on

`internal/cli/post.go` (`editVariant`, `textFor`, `contentFor`),
`internal/cli/schedule.go` (`approval`, `unapproved`),
`internal/cli/channel.go` (rename, remove).
