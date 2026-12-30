# Contributing

Thank you for helping. Please write issues, pull requests and docs in English.

Kongkow is open source under the [AGPL-3.0](LICENSE), and is also sold under a
[commercial license](COMMERCIAL_LICENSE.md) that pays for its work. Before your
first pull request is merged, please sign the
[Contributor License Agreement](CLA.md): type its
sentence in the pull request description (every commit author signs), and a
check looks for it. You keep the copyright of what you wrote.

Kongkow is a local-first CLI for posts and publish channels, for people and
their AI agents. It stays simple on purpose: one static binary, no menus or
windows, safe by default.

## Report a bug or suggest a feature

Open a GitHub issue. For a security problem, see [SECURITY.md](SECURITY.md) instead.

## Before you add something

A change fits when all of these are true:

- It is about local posts, publish channels or the local vault, not SSH,
  servers or DevOps (that is [Komando](https://github.com/sgnd/komando)).
- It works as a command, for a person and for an AI agent.
- It is safe by default: it only reads unless the user says otherwise.
- It needs no new dependency, or the dependency is small and well kept.
- It does not talk to efolusi.com unless the feature is an explicit, optional
  extension point documented in [docs/design](docs/design).

For a bigger feature, open an issue first. Every feature follows
[docs/design/principles.md](docs/design/principles.md) and the
[command standard](docs/design/command-standard.md).

## Build and test

You need [Go](https://go.dev/dl/) (the version in [`go.mod`](go.mod) or newer),
`make` and `git`.

```bash
make build    # compile ./bin/kongkow
make test     # unit tests
make lint     # gofmt + go vet + staticcheck
```

`make help` lists everything.

## The walk

The jobs `Walk (ubuntu-latest)`, `Walk (macos-latest)` and `Walk
(windows-latest)` run [`scripts/walk.sh`](scripts/walk.sh) on the archives
`make dist` builds (job `Walk (build archives)`) in the workflow
[`walk.yml`](.github/workflows/walk.yml), the way a person uses
Kongkow. Each one checks its archive against `checksums.txt`, unpacks it,
and in a new `KONGKOW_HOME` runs the README flow with a file channel, the
scheduler (stopped by `schedule stop`, by a kill and, on Linux and macOS, by
Ctrl-C), the agent skill with `--project`, odd input (empty and 1 MiB
bodies, bad names, Arabic and Japanese text, shell code), usage errors, a
read-only data folder (Linux and macOS), and the stop of an AI agent's
commands (`CLAUDECODE=1`). Output is checked as JSON and as text at a
terminal. On Linux and macOS it also runs `install.sh` (v0.6.0, then the
newest release, then again). No step calls a social network.

`Walk (macos-latest)` runs on the Intel runner `macos-15-intel`, so it walks
the darwin/amd64 archive. Walk darwin/arm64 by hand, or before a release.

Not covered: the signature of `checksums.txt` for the archives CI builds
(a pull request run has no signing key; the `install.sh` step checks the
signature of the real release), folder privacy on Windows, and a
read-only data folder on Windows.

To run it by hand, from your own terminal (in an AI agent's shell Kongkow
stops every data command, so the walk refuses to start):

```bash
make dist                      # every archive and checksums.txt in dist/
make dist PLATFORMS=darwin/arm64   # only the archive of this Mac, and its checksum
sh scripts/walk.sh dist        # the walk, on this computer's archive
sh scripts/walk.sh --install   # install.sh; downloads from GitHub
```

`sh scripts/walk.sh --home-free dist` runs only the steps that need no data
folder (the archive, `version`, usage errors); it also runs in an AI
agent's shell. The walk needs `jq`.

## Mutation testing

The workflow [`mutation.yml`](.github/workflows/mutation.yml) mutates the
guard files' lines changed since v1.1.0, one file per job, and runs only
the tests that reach that file's code (the job's `run` list in the matrix). It runs only when a maintainer starts it:

```bash
gh workflow run mutation.yml -f ref=<sha>
```

Logs and artifacts of this repository are public, so each job prints and
uploads counts only (killed, lived, not covered, timed out, not viable, and
the efficacy) as `counts-<file>.json`, kept 14 days. The job never prints or
uploads the per-mutant report. A job prints `LIVED>0` when mutants lived
or timed out; that does not fail it. To see which mutants lived, re-run that
one file locally with gremlins v0.5.0 and keep the report private.

## Budgets

The workflow [`budgets.yml`](.github/workflows/budgets.yml) runs
[`scripts/budgets.sh`](scripts/budgets.sh) on every pull request: it builds
the release archives with `make dist` and fails when an archive passes its
size limit, or when the median start time of `kongkow version` passes its
limit. The limits, and how they were set, are in
[`budgets.conf`](budgets.conf). To check a tag against them:

```bash
gh workflow run budgets.yml -f ref=v1.2.0
```

## Add or change a command

Commands live in `internal/cli/`. Print results only via `out.P.Print`. Never
prompt an agent: missing input is an error with a `hint`. Typed errors use
`out.Errf`. Messages follow [docs/design/message-style.md](docs/design/message-style.md).
Where code goes is in [docs/design/code-layout.md](docs/design/code-layout.md).

## Say which version brings a feature

In `README.md`, `docs/plan.md`, `docs/credentials.md` and the agent skill,
write "comes with vX.Y.Z" for something that is only on main, with the
version it will ship in, and "since vX.Y.Z" for something released. A test
in `internal/cli/docs_release_test.go` compares both with the newest version
in `CHANGELOG.md`.

For maintainers, before a release: the pull request that adds the
`## vX.Y.Z` heading to `CHANGELOG.md` also removes every "comes with vX.Y.Z"
of that version, or changes it to "since vX.Y.Z". Until it does, the test
fails. `grep -rnF vX.Y.Z README.md docs skills`, with that version, finds
them.

## Merging outside pull requests

For maintainers. When a co-author signs by a comment, re-run the CLA check
on the pull request: it runs on pull request events, not on comments.
GitHub maps a commit to a login by its email, which it does not verify; the
person who opened the pull request must still sign, so nothing unsigned is
merged.

Squash-merge a pull request from outside, and add one trailer per signer to
the merge commit, so git keeps the CLA record:

```
CLA-Signed-By: <login> (#<number>, <YYYY-MM-DD>)
```

Never delete the `cla-signatures` branch: it holds the signatures given to
the old bot before 2026-11-23.

## The Homebrew formula

For maintainers. `brew install sgnd/tap/kongkow` reads
`Formula/kongkow.rb` in [sgnd/homebrew-tap](https://github.com/sgnd/homebrew-tap).
The [release workflow](.github/workflows/release.yml) writes that file on
every tag that is the highest version, with
[`scripts/homebrew-formula.sh`](scripts/homebrew-formula.sh) and the
`checksums.txt` it has just signed. Before it pushes, it runs
[`scripts/homebrew-tap-check.sh`](scripts/homebrew-tap-check.sh), the
same commands as the tap's own Formulae check (valid Ruby, only release
archives of `sgnd/kongkow`, one SHA-256 per url); a formula that fails is
not pushed. When the tap's check changes, change that script with it.

The push uses a deploy key that can write to the tap only. Its private
half is the secret `HOMEBREW_TAP_DEPLOY_KEY` of the environment
`release`. Nobody edits the formula by hand. The workflow tries the clone
and the push three times, each from a fresh clone; when all three fail,
the release is out but the formula is not. The Scoop manifest has its
own step, which runs whether this one passed or failed, so check it on
its own. Then, in a clone of
sgnd/homebrew-tap, write the formula with
`scripts/homebrew-formula.sh vX.Y.Z checksums.txt >Formula/kongkow.rb`
from that release's `checksums.txt` and open a pull request on the tap,
where its own check runs. To make a new key: `ssh-keygen -t ed25519 -N "" -f KEY`,
add `KEY.pub` as a deploy key with write access on the tap, store `KEY`
with `gh secret set HOMEBREW_TAP_DEPLOY_KEY --repo sgnd/kongkow --env release < KEY`,
then delete both files.

## The Scoop manifest

For maintainers. `scoop install sgnd/kongkow` reads `bucket/kongkow.json`
in [sgnd/scoop-bucket](https://github.com/sgnd/scoop-bucket). The
[release workflow](.github/workflows/release.yml) writes that file on
every tag that is the highest version, right after the Homebrew formula,
with [`scripts/scoop-manifest.sh`](scripts/scoop-manifest.sh) and the
`checksums.txt` it has just signed. Before it pushes, it runs
[`scripts/scoop-bucket-check.sh`](scripts/scoop-bucket-check.sh), the
same commands as the bucket's own Manifests check without the install
(valid JSON with only the keys the check allows, so no install script
and no dependency, only release archives of `sgnd/kongkow` at the
manifest's version, one url and one SHA-256 in each architecture); a
manifest that fails is not pushed. The bucket's check then
installs it with Scoop on Windows and runs `kongkow version`. When the
bucket's check changes, change that script with it.

The push uses a deploy key that can write to the bucket only. Its private
half is the secret `SCOOP_BUCKET_DEPLOY_KEY` of the environment
`release`. Nobody edits the manifest by hand. The workflow tries the clone
and the push three times, each from a fresh clone; when all three fail,
the release is out but the manifest is not. The Homebrew formula has its
own step, which runs before this one, and this step runs whether that
one passed or failed, so check the formula on its own. Then, in a
clone of sgnd/scoop-bucket, write the manifest with
`scripts/scoop-manifest.sh vX.Y.Z checksums.txt >bucket/kongkow.json`
from that release's `checksums.txt` and open a pull request on the
bucket, where its own check runs. To make a new key: `ssh-keygen -t ed25519 -N "" -f KEY`,
add `KEY.pub` as a deploy key with write access on the bucket, store `KEY`
with `gh secret set SCOOP_BUCKET_DEPLOY_KEY --repo sgnd/kongkow --env release < KEY`,
then delete both files.

## The release signing key

For maintainers. [`install.sh`](install.sh) installs a release after v0.3.0
only when its `checksums.txt` is signed with a key whose public half is
on the `KEYS="..."` line of `install.sh`. The private half is the secret
`RELEASE_SIGNING_KEY` of the GitHub environment `release`, which only `v*`
tags may use. The [release workflow](.github/workflows/release.yml) signs
with it and writes `checksums.txt.sig`; it stops before it publishes
anything when the secret is missing, when its public key is not on the
`KEYS` line, or when the `UNSIGNED` list of `install.sh` still holds
`PIN-GOES-HERE`.

Releases v0.0.1 to v0.3.0 have no signature. The `UNSIGNED` list of
`install.sh` holds the sha256 of the `checksums.txt` each was released
with, and `install.sh` installs one of them only with exactly that file.
Each pinned file is kept in `scripts/releasesig/testdata/<version>/`, and
a test checks that the file and the pin agree. To check a pin against the
file GitHub serves today:

```bash
gh release download v0.3.0 --repo sgnd/kongkow --pattern checksums.txt --dir /tmp/kongkow-pin --clobber
shasum -a 256 /tmp/kongkow-pin/checksums.txt
```

Set the key up once, in a terminal in this repository (Go and `gh`
installed, `gh auth login` done):

1. Make the key. The private key goes into the file you name, never on the
   screen:

   ```bash
   go run ./scripts/releasesig new ~/kongkow-release.key
   ```

   It prints the public key (44 characters ending in `=`). Put it on the
   `KEYS="..."` line of `install.sh` with a pull request, merged before the
   tag.
2. Make the environment `release`, usable only by `v*` tags:

   ```bash
   gh api -X PUT repos/sgnd/kongkow/environments/release -F 'deployment_branch_policy[protected_branches]=false' -F 'deployment_branch_policy[custom_branch_policies]=true'
   gh api -X POST repos/sgnd/kongkow/environments/release/deployment-branch-policies -f name='v*' -f type=tag
   ```
3. Store the private key as the environment's secret:

   ```bash
   gh secret set RELEASE_SIGNING_KEY --env release --repo sgnd/kongkow < ~/kongkow-release.key
   ```
4. Keep a copy of the key file in a password manager, then delete the file:

   ```bash
   rm ~/kongkow-release.key
   ```
   GitHub never shows the secret again. Without the key, no later release
   can be signed with the key that `install.sh` holds.
