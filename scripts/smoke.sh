#!/bin/sh
# Runs a built kongkow through its main commands in a new, empty data
# folder, and prints what each one says. Usage: scripts/smoke.sh ./bin/kongkow
set -eu

bin=$1
work=$(mktemp -d "${TMPDIR:-/tmp}/kongkow-smoke.XXXXXX")
trap 'rm -rf "$work"' EXIT
export KONGKOW_HOME="$work/home" KONGKOW_OUTPUT=json

step() {
  echo "== kongkow $*"
  "$bin" "$@"
  echo
}

# a tiny PNG header is enough for the image checks
printf '\211PNG\r\n\032\n\000\000\000\rIHDR' >"$work/pic.png"
mkdir -p "$work/out"

step version
"$bin" schema >/dev/null && echo "== kongkow schema: ok" && echo
step doctor
step channel file add out --dir "$work/out" --slots 09:00,18:00
step channel file list
step channel file test out
step post create hello --title Hi --body 'Hello from the smoke test' --media "$work/pic.png" --alt 'A test image'
step post edit hello --body 'Hello again'
step post publish hello --to out --dry-run
step post publish hello --to out
step post publish hello --to out --next-slot
# taken right before its one step, with room for a slow runner; the
# scheduler then waits until it has passed
soon=$(date -u -d '+15 seconds' '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u -v+15S '+%Y-%m-%dT%H:%M:%SZ')
step post publish hello --to out --at "$soon"
sleep 16
step schedule start --once
step schedule list
step status
step audit list --limit 3
step audit check

test "$(find "$work/out" -mindepth 1 -maxdepth 1 | wc -l)" -eq 2 || { echo "want 2 published files in $work/out"; exit 1; }
echo "smoke: all commands ran"
