#!/bin/sh
# Rehearses the move of a v0.3.0 store to v0.4.0 with the real binaries: the
# old one writes a store, the new one moves it, and the old one must then
# refuse it. Usage: scripts/rehearse-move.sh ./old-kongkow ./bin/kongkow
set -eu

old=$1
new=$2
work=$(mktemp -d "${TMPDIR:-/tmp}/kongkow-move.XXXXXX")
trap 'rm -rf "$work"' EXIT
export KONGKOW_HOME="$work/home"
mkdir -p "$work/out"

fail() {
  echo "rehearse-move: $*" >&2
  exit 1
}

echo "== v0.3.0 writes a store"
"$old" secret set tg_bot --kind telegram --value 123456:rehearsal-not-a-token >/dev/null
"$old" dest add tg --kind telegram --target 1001 --secret-ref secret:tg_bot >/dev/null
"$old" dest add local --kind file --target "$work/out" >/dev/null
"$old" post draft hello --title Hi --body 'Hello from the rehearsal' >/dev/null
"$old" post schedule hello --to local --at 2030-01-01T09:00:00Z >/dev/null

echo "== v0.4.0 moves it"
"$new" doctor
[ -f "$KONGKOW_HOME/backup-before-v0-4-0/store.db" ] || fail "no backup of the old store"

echo "== what moved"
export KONGKOW_OUTPUT=json
"$new" channel telegram list | grep -q '"tg"' || fail "channel tg did not move"
"$new" channel file list | grep -q '"local"' || fail "channel local did not move"
"$new" credential list | grep -q '"tg_bot"' || fail "credential tg_bot did not move"
"$new" post show hello | grep -q 'Hello from the rehearsal' || fail "post hello did not move"
"$new" schedule list | grep -q '"local"' || fail "the scheduled item did not move"
"$new" credential list | grep -q 'rehearsal-not-a-token' && fail "a credential value is in the output"

echo "== v0.3.0 refuses the moved store"
if "$old" dest list >"$work/old.out" 2>&1; then
  fail "v0.3.0 opened the moved store"
fi
grep -q STORE_NEWER "$work/old.out" || fail "v0.3.0 failed without STORE_NEWER: $(cat "$work/old.out")"

echo "rehearse-move: ok"
