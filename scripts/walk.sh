#!/bin/sh
# Walks kongkow as a person uses it, from a release archive, in a new data
# folder, and checks every result. It prints one line per step and stops at
# the first wrong result with the step's name.
#
#   scripts/walk.sh DIST              the archive of this OS and arch in DIST
#                                     (built by `make dist`): check, unpack,
#                                     then every command and edge below
#   scripts/walk.sh --home-free DIST  only what reads no data folder: the
#                                     archive, version, usage errors
#   scripts/walk.sh --install         install.sh with KONGKOW_VERSION=v0.6.0,
#                                     then the newest release, then again
#                                     (Linux and macOS; downloads from GitHub)
#
# Needs sh, jq, tar (on Windows its own tar.exe, or unzip), and sha256sum
# or shasum. It calls no social network: the only channel is a file
# channel. An AI agent's kongkow uses only ~/.kongkow, so the full walk
# refuses to run in an AI agent's shell; the agent stop itself is checked
# by setting CLAUDECODE=1 on single commands.
#
# Not covered: the signature of checksums.txt for an archive built by CI
# (a pull request run has no signing key; --install checks the signature
# of a real release through install.sh); folder privacy on Windows; a
# read-only data folder on Windows (Linux and macOS only).
set -eu

mode=walk
case "${1:-}" in
  --home-free) mode=home-free; shift ;;
  --install) mode=install; shift ;;
esac
if [ "$mode" != install ] && [ $# -ne 1 ]; then
  echo "usage: scripts/walk.sh [--home-free] DIST | scripts/walk.sh --install" >&2
  exit 2
fi

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  MINGW* | MSYS* | CYGWIN*) os=windows ;;
  *) echo "walk: no kongkow release for $(uname -s)" >&2; exit 2 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "walk: no kongkow release for $(uname -m)" >&2; exit 2 ;;
esac
command -v jq >/dev/null 2>&1 || { echo "walk: needs jq" >&2; exit 2; }

# The full walk needs the agent variables unset; it never unsets them.
if [ "$mode" = walk ]; then
  for v in KONGKOW_AGENT CLAUDECODE CODEX_THREAD_ID CURSOR_AGENT GEMINI_CLI; do
    if eval "[ -n \"\${$v+x}\" ]"; then
      echo "walk: $v is set, so this is an AI agent's shell and kongkow would stop every data command." >&2
      echo "walk: run it from your own terminal, or run scripts/walk.sh --home-free DIST." >&2
      exit 2
    fi
  done
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/kongkow-walk.XXXXXX")
# sched: the PID of the scheduler the walk started and has not seen exit
sched=
cleanup() {
  if [ -n "$sched" ]; then kill "$sched" 2>/dev/null || true; fi
  chmod -R u+w "$work" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT
# no setting of the computer running the walk reaches it
unset KONGKOW_OUTPUT KONGKOW_ACTOR KONGKOW_INSTALL_DIR KONGKOW_VERSION
export KONGKOW_HOME="$work/home"

name=
# step NAME: a new step; the output of the one before is not shown again.
step() {
  name=$1
  : >"$work/out"
  : >"$work/err"
}
fail() {
  echo "FAIL $name: $*" >&2
  if [ -s "$work/err" ]; then echo "--- stderr" >&2; cat "$work/err" >&2; fi
  if [ -s "$work/out" ]; then echo "--- stdout" >&2; head -c 4000 "$work/out" >&2; echo >&2; fi
  exit 1
}
ok() { echo "ok   $name"; }

# run WANT CMD...: runs CMD with stdout in $work/out and stderr in
# $work/err, and checks its exit code is WANT.
run() {
  want=$1
  shift
  set +e
  "$@" >"$work/out" 2>"$work/err" </dev/null
  got=$?
  set -e
  [ "$got" -eq "$want" ] || fail "exit $got, want $want: $*"
}

# is FILTER: the last stdout, as JSON, makes FILTER true.
is() { jq -e "$1" "$work/out" >/dev/null 2>&1 || fail "want $1"; }
# val FILTER: one value of the last stdout.
val() { jq -r "$1" "$work/out" | tr -d '\r'; }
# has TEXT FILE: FILE holds TEXT.
has() { grep -F -q -- "$1" "$2" || fail "$2 does not say: $1"; }
# hasnt TEXT FILE: FILE does not hold TEXT.
hasnt() { if grep -F -q -- "$1" "$2"; then fail "$2 says: $1"; fi; }

# count DIR: the number of entries in DIR.
count() { find "$1" -mindepth 1 -maxdepth 1 | wc -l | tr -d ' '; }

# A path kongkow prints, as this shell reads it (C:\... on Windows).
local_path() {
  if [ "$os" = windows ]; then cygpath -u "$1"; else printf '%s\n' "$1"; fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# local_time SECONDS FORMAT, utc_time SECONDS FORMAT: a Unix time written
# in local time or in UTC (GNU date, then BSD date).
local_time() { date -d "@$1" "+$2" 2>/dev/null || date -r "$1" "+$2"; }
utc_time() { date -u -d "@$1" "+$2" 2>/dev/null || date -u -r "$1" "+$2"; }
# minute_ahead: the Unix time of a whole minute 31 to 90 seconds from now,
# so a time typed as YYYY-MM-DD HH:MM is still ahead when kongkow reads it.
minute_ahead() { echo $((($(date +%s) + 90) / 60 * 60)); }
# wait_until SECONDS: sleep until that Unix time has passed.
wait_until() { while [ "$(date +%s)" -le "$1" ]; do sleep 2; done; }

# --- 1. install.sh ---------------------------------------------------------

if [ "$mode" = install ]; then
  [ "$os" != windows ] || { echo "walk: install.sh is for Linux and macOS" >&2; exit 2; }
  here=$(cd "$(dirname "$0")/.." && pwd)
  dir="$work/bin"
  export HOME="$work/home-dir"
  mkdir -p "$HOME"
  newest=$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/sgnd/kongkow/releases/latest)
  newest=${newest##*/}
  case "$newest" in v[0-9]*) ;; *) echo "walk: cannot read the newest release ($newest)" >&2; exit 1 ;; esac

  step "install.sh KONGKOW_VERSION=v0.6.0"
  run 0 env KONGKOW_INSTALL_DIR="$dir" KONGKOW_VERSION=v0.6.0 sh "$here/install.sh"
  run 0 "$dir/kongkow" version -o json
  [ "$(val .data.version)" = v0.6.0 ] || fail "installed $(val .data.version), want v0.6.0"
  ok

  step "install.sh newest ($newest) over v0.6.0"
  run 0 env KONGKOW_INSTALL_DIR="$dir" sh "$here/install.sh"
  run 0 "$dir/kongkow" version -o json
  [ "$(val .data.version)" = "$newest" ] || fail "installed $(val .data.version), want $newest"
  ok

  step "install.sh a second time"
  run 0 env KONGKOW_INSTALL_DIR="$dir" sh "$here/install.sh"
  run 0 "$dir/kongkow" version -o json
  [ "$(val .data.version)" = "$newest" ] || fail "installed $(val .data.version), want $newest"
  [ "$(count "$dir")" -eq 1 ] && [ -f "$dir/kongkow" ] || fail "$dir holds more than kongkow: $(find "$dir" -mindepth 1 | tr '\n' ' ')"
  ok

  step "install.sh a bad version"
  run 1 env KONGKOW_INSTALL_DIR="$dir" KONGKOW_VERSION='v0.0.1;id' sh "$here/install.sh"
  has "is not a kongkow version" "$work/err"
  ok
  echo "walk: install.sh passed"
  exit 0
fi

# --- archive ---------------------------------------------------------------

dist=$(cd "$1" && pwd)
archive=kongkow_${os}_${arch}.tar.gz
exe=kongkow
if [ "$os" = windows ]; then archive=kongkow_${os}_${arch}.zip; exe=kongkow.exe; fi

step "archive $archive matches checksums.txt"
[ -f "$dist/$archive" ] || fail "no $archive in $dist"
grep " $archive\$" "$dist/checksums.txt" >"$work/sum" || fail "checksums.txt does not list $archive"
[ "$(wc -l <"$work/sum" | tr -d ' ')" -eq 1 ] || fail "checksums.txt lists $archive more than once"
(cd "$dist" && sha256 -c "$work/sum") >"$work/out" 2>"$work/err" || fail "the archive does not match checksums.txt"
ok

step "a changed copy of the archive fails the check"
mkdir "$work/bad"
cp "$dist/$archive" "$work/bad/$archive"
printf 'x' >>"$work/bad/$archive"
if (cd "$work/bad" && sha256 -c "$work/sum") >/dev/null 2>&1; then fail "a changed archive passed the check"; fi
(cd "$dist" && sha256 -c "$work/sum") >"$work/out" 2>"$work/err" || fail "the archive itself changed"
ok

step "the archive holds only $exe"
mkdir "$work/unpacked"
# list and unpack: GNU tar in Git Bash cannot read a zip; Windows' own
# tar.exe (bsdtar) can, and Git Bash has no unzip on the GitHub runner
if [ "$os" = windows ]; then
  if command -v unzip >/dev/null 2>&1; then
    list() { unzip -Z1 "$1"; }
    unpack() { unzip -q "$1" -d "$2"; }
  else
    wintar=$(cygpath -u "${SYSTEMROOT:-C:\\Windows}")/System32/tar.exe
    [ -x "$wintar" ] || fail "no unzip and no $wintar to read the zip"
    list() { "$wintar" -tf "$1"; }
    unpack() { "$wintar" -xf "$1" -C "$2"; }
  fi
else
  list() { tar -tzf "$1"; }
  unpack() { tar -xzf "$1" -C "$2"; }
fi
list "$dist/$archive" >"$work/out" 2>"$work/err" || fail "cannot list $archive"
[ "$(tr -d '\r' <"$work/out")" = "$exe" ] || fail "the archive holds: $(tr '\r\n' '  ' <"$work/out")"
unpack "$dist/$archive" "$work/unpacked" >"$work/out" 2>"$work/err" || fail "cannot unpack $archive"
bin="$work/unpacked/$exe"
[ -x "$bin" ] || fail "$exe is not executable after unpacking"
ok

# --- 2. version, then the README and site flow -----------------------------

want_version=$(head -n 1 "$dist/checksums.txt" | tr -d '\r' | cut -d ' ' -f 2)

step "version (JSON when piped)"
run 0 "$bin" version
is '.ok == true and .command == "version"'
[ "$(val .data.version)" = "$want_version" ] || fail "version $(val .data.version), want $want_version (checksums.txt)"
[ "$(val .data.os)/$(val .data.arch)" = "$os/$arch" ] || fail "built for $(val .data.os)/$(val .data.arch)"
ok

# at_tty CMD...: runs kongkow at a pseudo-terminal (script), output in
# $work/out; on Windows, which has no script, with -o text instead.
tty=yes
[ "$os" = windows ] && tty=no
at_tty() {
  want=$1
  shift
  set +e
  case "$os" in
    linux) script -qec "'$bin' $*" /dev/null >"$work/out" 2>"$work/err" </dev/null ;;
    darwin) script -q /dev/null "$bin" "$@" >"$work/out" 2>"$work/err" </dev/null ;;
    windows) "$bin" "$@" -o text >"$work/out" 2>&1 </dev/null ;;
  esac
  got=$?
  set -e
  [ "$got" -eq "$want" ] || fail "exit $got, want $want: kongkow $*"
}

step "version as text at a terminal (pty: $tty)"
at_tty 0 version
has "kongkow $want_version" "$work/out"
hasnt '"ok"' "$work/out"
ok

# --- 5. usage errors (F1: plain text, no quoted whole message) -------------

usage() { # usage MESSAGE ENVELOPE ARGS...
  msg=$1 env_name=$2
  shift 2
  step "kongkow $* (JSON)"
  run 2 "$bin" "$@" -o json
  is '.ok == false and .error.code == "USAGE"'
  [ "$(val .command)" = "$env_name" ] || fail "command $(val .command), want $env_name"
  [ "$(val .error.message)" = "$msg" ] || fail "message $(val .error.message), want $msg"
  ok
  step "kongkow $* (text)"
  run 2 "$bin" "$@" -o text
  [ "$(head -n 1 "$work/err" | tr -d '\r')" = "Error: $msg" ] || fail "first line $(head -n 1 "$work/err"), want Error: $msg"
  has "(code USAGE, exit 2)" "$work/err"
  hasnt "characters)" "$work/err"
  ok
}
usage 'unknown command "nope" for kongkow' kongkow nope
usage 'unknown flag "--nope" for kongkow version' version version --nope

step "kongkow nope at a terminal (pty: $tty)"
at_tty 2 nope
has 'Error: unknown command "nope" for kongkow' "$work/out"
ok

step "kongkow version -o xml"
run 2 "$bin" version -o xml
is '.ok == false and .error.code == "USAGE"'
[ "$(val .error.message)" = '-o is json or text, not "xml"' ] || fail "message $(val .error.message)"
ok

step "KONGKOW_OUTPUT=bogus is not a format: piped output stays JSON"
run 0 env KONGKOW_OUTPUT=bogus "$bin" version
is '.ok == true'
ok

step "KONGKOW_OUTPUT=text"
run 0 env KONGKOW_OUTPUT=text "$bin" version
has "kongkow $want_version" "$work/out"
ok

if [ "$mode" = home-free ]; then
  echo "walk: home-free steps passed (the data steps did not run)"
  exit 0
fi

usage 'unknown command "nope" for kongkow post' post post nope

# --- 2. the README and site flow, as typed --------------------------------

cd "$work"
out_dir="$work/out-local"

step "doctor in a new data folder"
run 0 "$bin" doctor
is '.ok == true and ([.data.checks[].ok] | all)'
ok

step "post create hello --title Hi --body 'Hello from kongkow'"
run 0 "$bin" post create hello --title Hi --body 'Hello from kongkow'
is '.data.name == "hello" and .data.action == "created"'
ok

step "channel file add local --dir DIR"
run 0 "$bin" channel file add local --dir "$out_dir"
is '.data.name == "local" and .data.provider == "file" and .data.action == "added"'
ok

step "channel file test local names the missing folder, makes nothing"
run 0 "$bin" channel file test local
is '.data.ok == true and .data.channel == "local" and (.data.detail | contains("does not exist"))'
# a test writes nothing (sgnd/kongkow#70); the first publish makes the folder
[ ! -e "$out_dir" ] || fail "the test made $out_dir"
ok

step "doctor as text at a terminal (pty: $tty)"
at_tty 0 doctor
has "All good: Kongkow is ready." "$work/out"
ok

step "post publish hello --to local --dry-run"
run 0 "$bin" post publish hello --to local --dry-run
is '.meta.dry_run == true and .data.results[0].status == "would_publish"'
[ ! -e "$out_dir" ] || fail "a dry run made $out_dir"
ok

step "post publish hello --to local"
run 0 "$bin" post publish hello --to local
is '.data.results[0].status == "done"'
f=$(local_path "$(val '.data.results[0].path')")
printf '# Hi\n\nHello from kongkow\n' >"$work/want"
cmp -s "$f" "$work/want" || fail "$f is not the post"
[ "$(count "$out_dir")" -eq 1 ] || fail "want 1 file in $out_dir"
ok

step "post show hello"
run 0 "$bin" post show hello
is '.data.name == "hello" and .data.title == "Hi" and .data.body == "Hello from kongkow" and .data.published[0].channel == "local"'
ok

step "post show hello as text at a terminal (pty: $tty)"
at_tty 0 post show hello
has "Hello from kongkow" "$work/out"
has "published to local" "$work/out"
ok

# a local time as a person types it, the next whole minute or the one after
due=$(minute_ahead)
at=$(local_time "$due" '%Y-%m-%d %H:%M')
step "post publish hello --to local --at '$at'"
run 0 "$bin" post publish hello --to local --at "$at"
is '.data.results[0].status == "scheduled"'
item=$(val '.data.results[0].id')
ok

step "schedule list"
run 0 "$bin" schedule list
jq -e --arg id "$item" '.data.items[] | select(.id == $id) | .status == "pending" and .channel == "local" and .post == "hello"' "$work/out" >/dev/null || fail "item $item is not pending"
ok

step "status shows the next item"
run 0 "$bin" status
jq -e --arg id "$item" '.data.scheduler.running == false and .data.next[0].id == $id' "$work/out" >/dev/null || fail "status does not name $item"
ok

step "schedule start --once before the time sends nothing"
run 0 "$bin" schedule start --once
is '(.data.ran | length) == 0 and .data.pending == 1'
ok

wait_until "$due"

step "schedule start --once after the time"
run 0 "$bin" schedule start --once
jq -e --arg id "$item" '.data.ran[0].id == $id and .data.ran[0].status == "done"' "$work/out" >/dev/null || fail "item $item did not run"
cmp -s "$(local_path "$(val '.data.ran[0].result')")" "$work/want" || fail "the scheduled file is not the post"
[ "$(count "$out_dir")" -eq 2 ] || fail "want 2 files in $out_dir"
ok

# start_scheduler: `schedule start --every 1m` in the background; its PID
# in $sched. earlier is yes when a scheduler the walk started before still
# runs (a step that went wrong), so a refusal is not blamed on the race.
start_scheduler() {
  earlier=no
  if [ -n "$sched" ] && kill -0 "$sched" 2>/dev/null; then earlier=yes; fi
  "$bin" schedule start --every 1m >"$work/sched.out" 2>"$work/sched.err" </dev/null &
  sched=$!
}

# running: up to 30 s until `status` says a scheduler runs, while the one
# start_scheduler started still runs.
#
# It guards against a return of sgnd/kongkow#72, fixed by #73: `status`
# and `schedule stop` took the scheduler lock for a moment to see whether
# one ran, and a scheduler starting in that moment was refused with
# SCHEDULER_RUNNING (exit 8), so none ran. Checks now take only a shared
# lock on .scheduler.live (store.SchedulerRuns). The walk names a refusal
# as that race only when no other scheduler of the walk holds the lock.
running() {
  i=0
  while [ $i -lt 30 ]; do
    if ! kill -0 "$sched" 2>/dev/null; then
      set +e
      wait "$sched"
      code=$?
      set -e
      sched=
      cp "$work/sched.out" "$work/out"
      cp "$work/sched.err" "$work/err"
      if [ "$code" -eq 8 ] && grep -q SCHEDULER_RUNNING "$work/out"; then
        "$bin" status >"$work/status.json" 2>/dev/null || true
        if [ "$earlier" = no ] && jq -e '.data.scheduler.running == false' "$work/status.json" >/dev/null 2>&1; then
          fail "regression of #72: the scheduler was refused (SCHEDULER_RUNNING) while only a status check ran; no scheduler runs"
        fi
        fail "the scheduler was refused (SCHEDULER_RUNNING): another scheduler holds the lock (one the walk started before still runs: $earlier)"
      fi
      fail "the scheduler exited $code before status saw it run"
    fi
    if "$bin" status >"$work/out" 2>"$work/err" && jq -e '.data.scheduler.running == true' "$work/out" >/dev/null 2>&1; then return 0; fi
    sleep 1
    i=$((i + 1))
  done
  echo "--- scheduler stdout" >&2
  cat "$work/sched.out" >&2
  echo "--- scheduler stderr" >&2
  cat "$work/sched.err" >&2
  fail "after 30 s status still says no scheduler runs, while process $sched does"
}
# gone PID: up to 30 s until PID has exited; its exit code in $code.
gone() {
  i=0
  while kill -0 "$1" 2>/dev/null && [ $i -lt 30 ]; do sleep 1; i=$((i + 1)); done
  if kill -0 "$1" 2>/dev/null; then fail "process $1 still runs after 30 s"; fi
  set +e
  wait "$1"
  code=$?
  set -e
}

step "schedule start --every 1m, stopped by schedule stop"
start_scheduler
running
ok

step "a second schedule start while one runs (SCHEDULER_RUNNING)"
run 8 "$bin" schedule start --once
is '.error.code == "SCHEDULER_RUNNING"'
ok

step "schedule stop"
run 0 "$bin" schedule stop
is '.data.action == "asked_to_stop"'
gone "$sched"
sched=
[ "$code" -eq 0 ] || fail "the scheduler exited $code after schedule stop"
run 0 "$bin" status
is '.data.scheduler.running == false'
run 0 "$bin" schedule stop
is '.data.action == "none_running"'
ok

if [ "$os" != windows ]; then
  step "schedule start --every 1m, stopped by SIGINT"
  start_scheduler
  running
  kill -INT "$sched"
  gone "$sched"
  sched=
  [ "$code" -eq 0 ] || fail "the scheduler exited $code after SIGINT"
  ok
fi

# --- 6. state edges --------------------------------------------------------

# killed between rounds: a kill in the middle of a send leaves an item
# running, which doctor names only after 10 minutes (unit tests cover it)
step "a scheduler killed (SIGKILL), then status, doctor and a new round"
start_scheduler
running
kill -9 "$sched"
gone "$sched"
sched=
run 0 "$bin" status
is '.data.scheduler.running == false'
run 0 "$bin" doctor
is '[.data.checks[].ok] | all'
run 0 "$bin" schedule start --once
is '.ok == true'
ok

step "the output folder removed before a scheduled publish"
run 0 "$bin" post publish hello --to local --at "$(local_time "$(minute_ahead)" '%Y-%m-%d %H:%M')"
item=$(val '.data.results[0].id')
rm -rf "$out_dir"
# doctor tests the folder of every channel with a pending item and names a
# missing one as a warning (exit 0), without making it: the publish makes
# it (sgnd/kongkow#70)
run 0 "$bin" doctor
is '[.data.checks[] | select(.name == "channel local")][0] | .ok == false and (.detail | contains("does not exist"))'
[ ! -e "$out_dir" ] || fail "doctor made $out_dir"
soon=$(($(date +%s) + 5))
run 0 "$bin" schedule edit "$item" --at "$(utc_time "$soon" '%Y-%m-%dT%H:%M:%SZ')"
wait_until "$soon"
run 0 "$bin" schedule start --once
jq -e --arg id "$item" '.data.ran[0].id == $id and .data.ran[0].status == "done"' "$work/out" >/dev/null || fail "item $item did not run"
[ "$(count "$out_dir")" -eq 1 ] || fail "the publish did not write into a new $out_dir"
ok

if [ "$os" = windows ]; then
  # Windows folder rights are not mode bits; this step checks no privacy there
  step "a missing parent of KONGKOW_HOME is made"
else
  step "a missing parent of KONGKOW_HOME is made, private"
fi
run 0 env KONGKOW_HOME="$work/new/parent/home" "$bin" post list
is '.ok == true and (.data.posts | length) == 0'
[ -d "$work/new/parent/home" ] || fail "no $work/new/parent/home"
if [ "$os" != windows ]; then
  [ -n "$(find "$work/new/parent/home" -maxdepth 0 -perm 700)" ] || fail "the new data folder is not private (mode 700)"
fi
ok

if [ "$os" != windows ]; then
  step "a read-only KONGKOW_HOME refuses a write and keeps the store"
  chmod -R a-w "$KONGKOW_HOME"
  set +e
  "$bin" post create ro --body x >"$work/out" 2>"$work/err" </dev/null
  got=$?
  set -e
  chmod -R u+w "$KONGKOW_HOME"
  [ "$got" -ne 0 ] || fail "post create in a read-only data folder exited 0"
  is '.ok == false'
  run 3 "$bin" post show ro
  ok
fi

# --- 4. input edges --------------------------------------------------------

# publish_check POST WANT_FILE: publishes POST to local and compares the file.
publish_check() {
  run 0 "$bin" post publish "$1" --to local
  is '.data.results[0].status == "done"'
  cmp -s "$(local_path "$(val '.data.results[0].path')")" "$2" || fail "the published file of $1 is not $2"
}

step "a post with no title, text or image is refused"
run 2 "$bin" post create empty --body ''
is '.error.code == "USAGE" and (.error.message | contains("needs a --title"))'
ok

step "a body of 1 MiB from stdin (--body-file -)"
head -c 1048576 /dev/zero | tr '\0' a >"$work/big"
set +e
"$bin" post create big --body-file - <"$work/big" >"$work/out" 2>"$work/err"
got=$?
set -e
[ "$got" -eq 0 ] || fail "exit $got"
{ cat "$work/big"; printf '\n'; } >"$work/want"
publish_check big "$work/want"
ok

step "a body of 1 MiB and 1 byte from stdin is refused"
printf a >>"$work/big"
set +e
"$bin" post create big2 --body-file - <"$work/big" >"$work/out" 2>"$work/err"
got=$?
set -e
[ "$got" -eq 2 ] || fail "exit $got, want 2"
is '.error.code == "USAGE"'
ok

step "a body from --body-file FILE"
printf 'From a file\n' >"$work/body.txt"
run 0 "$bin" post create fromfile --body-file "$work/body.txt"
publish_check fromfile "$work/body.txt"
ok

for bad in 'my post' '😀' '../x' ''; do
  step "post name '$bad' is refused"
  run 2 "$bin" post create "$bad" --body x
  is '.error.code == "USAGE"'
  ok
done
step "no refused name was stored"
run 0 "$bin" post list
is '[.data.posts[].name] | sort == ["big", "fromfile", "hello"]'
ok

step "an Arabic body is published as typed"
run 0 "$bin" post create arabic --body 'مرحبا من كونغكو'
printf '%s\n' 'مرحبا من كونغكو' >"$work/want"
publish_check arabic "$work/want"
ok

step "a Japanese body is published as typed"
run 0 "$bin" post create japanese --body 'こんにちは、コンコウから'
printf '%s\n' 'こんにちは、コンコウから' >"$work/want"
publish_check japanese "$work/want"
ok

step "a body of shell code lands as text"
mkdir "$work/x"
# shellcheck disable=SC2016 # the body is the literal text
run 0 "$bin" post create shell --body '$(id); rm -rf x'
# shellcheck disable=SC2016
printf '%s\n' '$(id); rm -rf x' >"$work/want"
publish_check shell "$work/want"
[ -d "$work/x" ] || fail "the folder x is gone"
ok

step "a body with a terminal escape is refused"
run 2 "$bin" post create esc --body "$(printf 'a\033[31mb')"
is '.error.code == "USAGE"'
ok

step "channel file add with ../ in --dir keeps a full path"
mkdir -p "$work/a"
run 0 "$bin" channel file add up --dir "$work/a/../out-up"
run 0 "$bin" channel file show up
d=$(val .data.dir)
case "$d" in *..*) fail "the folder is kept as $d" ;; esac
case "$d" in *out-up) ;; *) fail "the folder is kept as $d" ;; esac
run 0 "$bin" post publish hello --to up
[ "$(count "$work/out-up")" -eq 1 ] || fail "nothing in $work/out-up"
ok

step "--media of a missing file is refused"
run 2 "$bin" post create pic --body x --media "$work/none.png"
is '.error.code == "USAGE" and (.error.message | contains("no such file"))'
ok

step "--media of a file that is no image is refused, whatever its name"
printf 'not an image\n' >"$work/notes.png"
run 2 "$bin" post create notes --body x --media "$work/notes.png"
is '.error.code == "USAGE" and (.error.message | contains("notes.png") and contains("JPEG, PNG, GIF or WebP"))'
run 2 "$bin" post edit hello --media "$work/notes.png"
is '.error.code == "USAGE"'
ok

step "--media of an image goes to a file channel as a path"
printf '\211PNG\r\n\032\n\000\000\000\rIHDR' >"$work/logo.png"
run 0 "$bin" post create logo --body x --media "$work/logo.png"
run 0 "$bin" post publish logo --to local
f=$(local_path "$(val '.data.results[0].path')")
has "## Media" "$f"
has "logo.png" "$f"
ok

# --- 3. the agent skill ----------------------------------------------------

proj="$work/project"
mkdir "$proj"
in_proj() { (cd "$proj" && "$bin" "$@"); }
step "agent skill install --project"
run 0 in_proj agent skill install --project
is '(.data.files | length) == 2 and ([.data.files[].action] | all(. == "created"))'
[ -f "$proj/.claude/skills/kongkow/SKILL.md" ] || fail "no .claude/skills/kongkow/SKILL.md"
[ -f "$proj/.agents/skills/kongkow/SKILL.md" ] || fail "no .agents/skills/kongkow/SKILL.md"
ok

step "agent skill install --project again keeps no .bak"
run 0 in_proj agent skill install --project
is '[.data.files[].action] | all(. == "unchanged")'
[ ! -e "$proj/.claude/skills/kongkow/SKILL.md.bak" ] || fail "an unchanged skill left a .bak"
ok

step "agent skill install --project over a changed file keeps it as .bak"
printf 'my own notes\n' >"$proj/.claude/skills/kongkow/SKILL.md"
run 0 in_proj agent skill install --project
is '[.data.files[] | select(.action == "updated")] | length == 1'
[ "$(cat "$proj/.claude/skills/kongkow/SKILL.md.bak")" = 'my own notes' ] || fail "the .bak does not hold the changed file"
cmp -s "$proj/.claude/skills/kongkow/SKILL.md" "$proj/.agents/skills/kongkow/SKILL.md" || fail "the skill was not written again"
ok

step "agent skill uninstall --project"
run 0 in_proj agent skill uninstall --project
is '[.data.files[].action] | all(. == "removed")'
[ ! -e "$proj/.claude/skills/kongkow/SKILL.md" ] || fail "SKILL.md stayed"
[ ! -e "$proj/.agents/skills/kongkow" ] || fail "the empty kongkow folder stayed"
[ -f "$proj/.claude/skills/kongkow/SKILL.md.bak" ] || fail "the .bak was removed"
ok

step "agent skill install --dry-run in a scratch home writes nothing"
mkdir "$work/scratch-home"
run 0 env HOME="$work/scratch-home" USERPROFILE="$work/scratch-home" "$bin" agent skill install --dry-run
is '.meta.dry_run == true and (.data.files | length) == 2 and ([.data.files[].action] | all(. == "created"))'
[ -z "$(ls -A "$work/scratch-home")" ] || fail "a dry run wrote into the home folder"
ok

# --- 7. the agent stop -----------------------------------------------------

run 0 "$bin" audit check
entries=$(val .data.entries)
for cmd in "doctor" "status" "post list" "post show hello" "post create agent --body x" \
  "post publish hello --to local" "channel file list" "channel file add agent --dir $work/agent" \
  "schedule list" "schedule start --once" "schedule stop" "audit list" "audit check" \
  "agent skill install --project"; do
  step "CLAUDECODE=1 kongkow $cmd stops (OTHER_HOME, exit 6)"
  # shellcheck disable=SC2086 # each command is split into its words on purpose
  run 6 env CLAUDECODE=1 "$bin" $cmd
  is '.ok == false and .error.code == "OTHER_HOME"'
  ok
done
step "CLAUDECODE=1 still runs version and schema"
run 0 env CLAUDECODE=1 "$bin" version
run 0 env CLAUDECODE=1 "$bin" schema
is '.ok == true'
ok
step "the stopped commands changed nothing, and without CLAUDECODE they run"
run 0 "$bin" audit check
[ "$(val .data.entries)" = "$entries" ] || fail "the audit log went from $entries to $(val .data.entries) entries"
run 3 "$bin" post show agent
[ ! -e "$work/agent" ] || fail "a stopped channel add made $work/agent"
[ ! -e "$work/.claude" ] || fail "a stopped skill install wrote files"
run 0 "$bin" status
ok

step "audit list --limit 10 and audit check"
run 0 "$bin" audit list --limit 10
is '(.data.entries | length) == 10 and ([.data.entries[].record.command] | any(. == "post publish"))'
run 0 "$bin" audit check
is '.data.ok == true and .data.entries > 10'
ok

# --- 8. uninstall ----------------------------------------------------------

step "uninstall: remove the binary; the data and the .bak stay"
rm "$bin"
[ ! -e "$bin" ] || fail "the binary is still there"
[ -f "$KONGKOW_HOME/store.db" ] || fail "the store is gone"
[ -f "$proj/.claude/skills/kongkow/SKILL.md.bak" ] || fail "the .bak is gone"
[ "$(count "$out_dir")" -ge 1 ] || fail "the published files are gone"
ok

echo "walk: every step passed"
