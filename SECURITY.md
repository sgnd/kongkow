# Security

Kongkow holds local posts and channel credentials (access tokens, bot
tokens, app passwords) on this computer. A security bug can expose them.

## Report a problem

Please don't open a public issue for a security problem. Report it privately instead:

1. Open the [Security tab](https://github.com/sgnd/kongkow/security) of this repo.
2. Click **Report a vulnerability**.

Include what you found, how to reproduce it, and what an attacker could do with it. You get an answer within a week. Once it is fixed, a new release says what changed.

## What counts

- A way to read a credential from the vault without a human approving it, for example through JSON output (`-o json`), an error message or a log.
- A way for an AI agent to send a credential to a host it was not added for.
- A way for an AI agent that Kongkow recognises (see the agent stops below) to publish or to change a channel without a person's yes.
- Anything that lets an AI agent do more than the person allowed.

## How Kongkow keeps you safe

- Passwords and tokens live in an encrypted vault in `~/.kongkow/`. A channel names its credential (`--credential NAME`, `credential:NAME` in JSON); no command takes a value as an argument. An AI agent runs as your user and can read your files, `~/.kongkow` included: Kongkow does not stop that.
- By default the vault key is a file Kongkow makes, `~/.kongkow/store.key`. With `KONGKOW_VAULT_PASS` set when the store is made, the key comes from that passphrase (scrypt) instead, and it is only as strong as the passphrase you choose. Kongkow refuses to make a store with a passphrase shorter than 15 characters; `kongkow doctor` warns about an older store made with a shorter one. A store opened without its passphrase, or with another one, gives `VAULT_LOCKED` and changes nothing.
- Adding a credential or a networked channel, changing where a channel sends, renaming or removing a channel, publishing to a protected channel and changing a safety setting are a person's: an AI agent gets `NEEDS_PERSON` (exit 6), and `--yes` from an agent does not count. These agent stops are experimental and best effort: Kongkow knows an AI agent only by the variables its tool sets (`KONGKOW_AGENT`, `CLAUDECODE`, `CODEX_THREAD_ID`, `CURSOR_AGENT`, `GEMINI_CLI`), and an agent that removes them counts as a person. They catch an agent's mistake, not an agent that sets out to get past them.
- An AI agent's Kongkow uses your usual data folder, `~/.kongkow`. With another `KONGKOW_HOME` it stops (exit 6), and no flag lets it through. A link from `~/.kongkow` to your folder counts as the usual folder. Like the stops above, this one knows an agent only by those variables: a program that leaves them out counts as a person, so it catches the mistakes of an agent that announces itself.
- `kongkow audit check` finds an entry of the audit log that was changed, removed or put out of order inside the store by something that does not hold the store key. With the default key file, a program that runs as you can read that key, so the log records what Kongkow did; it does not prove it against your own account. It does not find an older copy of the whole store put back in its place (from a backup, for one): nothing outside the store remembers how far its log went. Keep your own copy of `kongkow audit export` when you need that.
- No command prints a stored credential. `credential KIND show` says its kind, its host, when it changed and the channels that use it.
- Each credential is added for one provider and its host, and Kongkow sends it to that host only. A channel that names a credential added for another host is refused when it is saved and when anything would send to it (exit 6 from the command that names the channel; `test`, `doctor` and `schedule start --once` report it and exit 1; the running scheduler marks the item failed and goes on), and no flag lets it through. To use a value with another host, a person adds it again under a name of its own. A Mastodon instance address must use https.
- Do not read `~/.kongkow`, `store.key` or `.env` files on this computer as an agent, and do not change `KONGKOW_HOME`.
- Releases are signed. The release workflow signs `checksums.txt` with the project's Ed25519 key (`checksums.txt.sig`); `checksums.txt` lists every archive and `install.sh`, and its first line names the version. [`install.sh`](install.sh) refuses a release whose signature does not match the public key written in it, or that names another version, and then checks the archive against `checksums.txt`. To check by hand, see "Check a download by hand" below. Releases up to v0.3.0 have no signature; `install.sh` installs one only with the exact `checksums.txt` it was released with, and, when no version is asked for, refuses a newest release older than v0.3.0.
- Every archive has build provenance from the release workflow. Check a download with `gh attestation verify kongkow_linux_amd64.tar.gz --repo sgnd/kongkow` (any archive name of the release).
- After a release is published, the `verify-release` workflow, run by hand with the tag, checks its signature, sums and build provenance on clean GitHub runners, installs it with `install.sh`, Homebrew and Scoop, compares the installed version with the tag, runs the first commands of the README, and rolls back to the release before.

## Check a download by hand

`install.sh` does these checks for you. To make them yourself on an archive
from [Releases](https://github.com/sgnd/kongkow/releases), download the
archive, `checksums.txt` and `checksums.txt.sig` into one folder and run,
with your archive's name in the last line. Each line goes on only when the
one before it passed:

```sh
printf '%s\n' '-----BEGIN PUBLIC KEY-----' 'MCowBQYDK2VwAyEAzR1BPYqMvHg6VN4YNP/srBX8svRTvIUQXZiTrxcscck=' '-----END PUBLIC KEY-----' >kongkow.pub &&
head -n 1 checksums.txt.sig | openssl base64 -d -A >checksums.txt.bin &&
openssl pkeyutl -verify -pubin -inkey kongkow.pub -rawin -in checksums.txt -sigfile checksums.txt.bin &&
grep ' kongkow_linux_amd64.tar.gz$' checksums.txt | shasum -a 256 -c
```

The first three lines check that the Kongkow project signed `checksums.txt`
(OpenSSL 3 prints `Signature Verified Successfully`; the `openssl` of macOS
is LibreSSL, which cannot check this signature, so use OpenSSL 3 from
Homebrew). No `Signature Verified Successfully` means the signature was not
checked, and the archive line does not run. The key is the one in
[`install.sh`](install.sh). The last line checks the archive against it and
prints `kongkow_linux_amd64.tar.gz: OK`.
It picks the archive's line with `grep` because the first line of
`checksums.txt` names the version (`kongkow-release v1.0.0 2026-12-22`), and
`shasum -c` on the whole file warns that this line is "improperly
formatted". On Linux, `sha256sum -c` in place of `shasum -a 256 -c` does the
same. Check the first line yourself too: it must name the version you
downloaded.

## Privacy

Kongkow has no telemetry. It sends nothing anywhere except the publish,
test or account read you ask for (`post publish`, `test`,
`channel PROVIDER test`, `channel PROVIDER info`, `channel PROVIDER feed`,
`channel PROVIDER messages`, `channel PROVIDER reply`, the scheduler and
`doctor`), to the channel you named. There is no
Kongkow account and no call home.

## Supported versions

Only the latest release gets security fixes. Update with the install script or from [Releases](https://github.com/sgnd/kongkow/releases).
