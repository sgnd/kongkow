# Security

kongkow holds local drafts and destination credentials (API tokens, bot
tokens) on this computer. A security bug can expose them.

## Report a problem

Please don't open a public issue for a security problem. Report it privately instead:

1. Open the [Security tab](https://github.com/sgnd/kongkow/security) of this repo.
2. Click **Report a vulnerability**.

Include what you found, how to reproduce it, and what an attacker could do with it. You get an answer within a week. Once it is fixed, a new release says what changed.

## What counts

- A way to read a secret from the vault without a human approving it, for example through JSON output (`-o json`), an error message or a log.
- A way for an AI agent to publish or send a secret somewhere without a person's yes.
- Anything that lets an AI agent do more than the person allowed.

## How kongkow keeps you safe

- Passwords and tokens live in an encrypted vault in `~/.kongkow/`. An AI agent refers to a secret as `secret:NAME`. An AI agent runs as your user and can read your files, `~/.kongkow` included: kongkow does not stop that.
- An AI agent's kongkow uses your usual data folder, `~/.kongkow`. With another `KONGKOW_HOME` it stops (exit 6), and no flag lets it through. A link from `~/.kongkow` to your folder counts as the usual folder.
- No command prints a stored secret. `secret show` says only whether a secret is there, its host and when it was set.
- Each secret is set for one kind of destination and its host, and kongkow sends it to that host only. A destination that names a secret set for another host is refused when it is saved and when anything would send to it (exit 6), and no flag lets it through. To use a value with another host, a person sets it again with `secret set`. A Mastodon instance address must use https.
- Do not read `~/.kongkow`, `store.key` or `.env` files on this computer as an agent, and do not change `KONGKOW_HOME`.
- Releases are signed. The release workflow signs `checksums.txt` with the project's Ed25519 key (`checksums.txt.sig`); `checksums.txt` lists every archive and `install.sh`, and its first line names the version. [`install.sh`](install.sh) refuses a release whose signature does not match the public key written in it, or that names another version, and then checks the archive against `checksums.txt`. Releases up to v0.3.0 have no signature; `install.sh` installs one only with the exact `checksums.txt` it was released with, and, when no version is asked for, refuses a newest release older than v0.3.0.
- Every archive has build provenance from the release workflow. Check a download with `gh attestation verify kongkow_linux_amd64.tar.gz --repo sgnd/kongkow` (any archive name of the release).

## Privacy

kongkow has no telemetry. It sends nothing anywhere except the publish
or `dest test` you ask for, to the destination you named. There is no
kongkow account and no call home.

## Supported versions

Only the latest release gets security fixes. Update with the install script or from [Releases](https://github.com/sgnd/kongkow/releases).
