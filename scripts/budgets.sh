#!/bin/sh
# Checks the kind 8 budgets in budgets.conf: builds the release archives
# with `make dist`, fails when one passes MAX_ARCHIVE_BYTES, then times
# `kongkow version` START_RUNS times and fails when the median passes
# MAX_START_MS. Linux only (GNU date for nanoseconds).
# Usage: scripts/budgets.sh BUDGETS_CONF SOURCE_DIR
set -eu
conf=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
src=$2
. "$conf"
cd "$src"

fail=0
make dist VERSION=budget >/dev/null
echo "archive sizes (limit $MAX_ARCHIVE_BYTES bytes):"
for f in dist/*.tar.gz dist/*.zip; do
  size=$(wc -c <"$f" | tr -d ' ')
  echo "  $(basename "$f") $size"
  if [ "$size" -gt "$MAX_ARCHIVE_BYTES" ]; then
    echo "::error::$(basename "$f") is $size bytes, over $MAX_ARCHIVE_BYTES"
    fail=1
  fi
done
echo "unpacked binary sizes (not checked, for the record):"
for b in bins/*/kongkow bins/*/kongkow.exe; do
  echo "  $b $(wc -c <"$b" | tr -d ' ')"
done

bin=bins/kongkow_linux_amd64/kongkow
home=$(mktemp -d)
trap 'rm -rf "$home"' EXIT
HOME=$home "$bin" version >/dev/null # warm-up: page cache
times=
i=0
while [ "$i" -lt "$START_RUNS" ]; do
  a=$(date +%s%N)
  HOME=$home "$bin" version >/dev/null
  b=$(date +%s%N)
  times="$times $(((b - a) / 1000000))"
  i=$((i + 1))
done
median=$(printf '%s\n' $times | sort -n | awk '{ v[NR] = $1 } END { print v[int((NR + 1) / 2)] }')
echo "kongkow version, ms per run:$times"
echo "median $median ms (limit $MAX_START_MS ms)"
if [ "$median" -gt "$MAX_START_MS" ]; then
  echo "::error::median start time $median ms is over $MAX_START_MS ms"
  fail=1
fi
exit "$fail"
