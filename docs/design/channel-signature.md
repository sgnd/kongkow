# Channel signature (design)

Status: built on main, not yet in a release.
Issue: [#114](https://github.com/sgnd/kongkow/issues/114).

## Problem and goal

A person who posts to several networks often ends each post on one
network with the same line: a hashtag, a link, "sent with Kongkow". The
signature keeps that line on the channel, so every post published there
gets it without editing the post.

## Commands

```
kongkow channel PROVIDER add  NAME ... --signature TEXT
kongkow channel PROVIDER edit NAME --signature TEXT
kongkow channel PROVIDER edit NAME --signature ''    # clears it
kongkow post publish NAME --to CHANNEL --no-signature
```

- `--signature` is a shared flag of `add` and `edit`, beside `--notes`
  and `--tags`, on every provider. An empty value on `edit` clears it, as
  for `--slots`.
- Changing it is not a guarded edit: it does not change where a channel
  sends or how it logs in. On a protected channel it needs `--yes`, as
  every other field there.
- `channel PROVIDER show` prints it as the field `signature`.

## What is sent

- The body, an empty line, then the signature. A post with no body gets
  the signature as its body. On networks the title still comes first;
  on a file channel the signature is the last line of the Markdown, before
  the image list.
- The file channel gets it too: a folder is a channel like the others,
  and the file then shows what the networks got.
- `post publish` now, `--at`, `--next-slot` and the scheduler all build
  the text in one place (`contentFor` in `internal/cli/post.go`).
- `--no-signature` sends the post without it. A scheduled item keeps that
  choice in its field `no_signature`. The scheduler reads the channel's
  signature when it sends, so an edit made after scheduling counts.
- A direct message `reply` never gets the signature: it answers one
  person in a conversation, and is not a post.

## Checks

- Stored as typed, spaces and line breaks included. Refused (`USAGE`):
  a control character other than a line break or a tab, a character that
  reorders text (the post body check), a value of only spaces, and more
  than 500 characters.
- The length check counts it against each channel's limit. When the
  post fits without it, `POST_TOO_LONG` names the signature and the hint
  points to `--no-signature` or a shorter signature. Nothing is sent or
  scheduled.
- `--dry-run` prints in `text` what each channel would get, signature
  included.
- A protected channel's approval covers the post, not the signature: a
  signature edited after a person said yes is sent with the item.

## Depends on

`internal/cli/post.go` (`contentFor`, `checkLength`),
`internal/cli/common.go` (`checkSignature`), `internal/cli/schedule.go`.
