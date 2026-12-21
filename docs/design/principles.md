# kongkow design principles

In short: **local-first posts and channels, one way to do each thing,
safe when in doubt, and every error says what to do next.**

Related: [command-standard.md](command-standard.md), [message-style.md](message-style.md),
[code-layout.md](code-layout.md), [extensions.md](extensions.md),
[command-structure-v1.md](command-structure-v1.md) (the tree, built in v0.4.0).

## 1. What kongkow is

kongkow is a local-first CLI for posts, the channels they go to (Telegram,
Mastodon, Bluesky, a folder), scheduled items, groups and bookmarks. One
sealed store under `~/.kongkow` (`KONGKOW_HOME`), one vault for
credentials, one safety layer. It
is for two users equally:

- **a person** at a terminal;
- **an AI agent or a script**, which gives every argument and flag and gets
  JSON back; it is never asked anything.

kongkow is **not**:

- a thin client of efolusi.com or any cloud content API;
- an SSH / DevOps tool (that is [komando](https://github.com/sgnd/komando)).

### Core model

```
post            = local content (title, body, media paths, alt texts, tags)
channel         = where posts go (provider: telegram | mastodon | bluesky | file)
credential      = what a channel logs in with: a token, or a password with a user;
                  sealed in the vault, tied to one provider and host,
                  referenced as credential:NAME
scheduled item  = one post going to one channel at one time
group           = posts and channels by name; --to @GROUP publishes to its channels
```

## 2. Safety

- Credentials never appear in argv: a channel names one with
  `--credential NAME`, and its value is typed hidden or piped on stdin.
- `--yes` means a person said yes. `--yes` from an AI agent does not count.
- No command prints a stored credential value.
- A credential goes only to the provider and host it was added for; no
  flag changes that. Adding it again is the only way to move it.
- Protected channels need `--yes` to edit, remove or publish.
- The commands of the person-only table (command-structure-v1.md,
  section 6) refuse an AI agent with `NEEDS_PERSON`.
- Agents prefer JSON envelopes; people can use `-o text`.

## 3. Output contract

One JSON envelope per command (`ok`, `command`, `data`, `error`, `meta`).
Fields may be added; never renamed or removed within a contract. v0.4.0
is contract 2.
Exit codes match `internal/out`.

## 4. Dual licence

AGPL-3.0 for the open-source CLI; a commercial licence is available when
the AGPL does not fit. Contributions need the CLA.
