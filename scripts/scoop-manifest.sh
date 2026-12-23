#!/bin/sh
# Writes the Scoop manifest of one kongkow release to stdout, from the
# release's checksums.txt. The release workflow runs it on every tag that
# is the highest version and pushes the result to sgnd/scoop-bucket
# (bucket/kongkow.json).
# Usage: scripts/scoop-manifest.sh vX.Y.Z dist/checksums.txt
set -eu

tag=$1
sums=$2
# the tag goes into URLs and JSON strings: nothing but vX.Y.Z
# (awk matches the whole value: grep would pass a second line after a good one)
TAG=$tag awk 'BEGIN { exit ENVIRON["TAG"] !~ /^v[0-9]+\.[0-9]+\.[0-9]+$/ }' || {
  echo "scoop-manifest: $tag is not vX.Y.Z" >&2
  exit 2
}

# sha prints the SHA-256 of one archive, as checksums.txt names it.
sha() {
  s=$(awk -v f="$1" '$2 == f { print $1 }' "$sums")
  # (awk checks the whole value: grep would pass a second sum line after a
  # good one; a length test, because not every awk knows {64})
  if S=$s awk 'BEGIN { s = ENVIRON["S"]; exit !(length(s) == 64 && s !~ /[^0-9a-f]/) }'; then
    echo "$s"
    return
  fi
  echo "scoop-manifest: $sums has no SHA-256 for $1" >&2
  exit 1
}

base="https://github.com/sgnd/kongkow/releases/download/$tag"
amd64=$(sha kongkow_windows_amd64.zip)
arm64=$(sha kongkow_windows_arm64.zip)

cat <<EOF
{
    "##": "Written by the release workflow of sgnd/kongkow (scripts/scoop-manifest.sh) from the signed checksums.txt of $tag. Do not edit by hand.",
    "version": "${tag#v}",
    "description": "Command-line tool that posts to Telegram, Mastodon, Bluesky and a folder",
    "homepage": "https://github.com/sgnd/kongkow",
    "license": "AGPL-3.0-only",
    "architecture": {
        "64bit": {
            "url": "$base/kongkow_windows_amd64.zip",
            "hash": "$amd64"
        },
        "arm64": {
            "url": "$base/kongkow_windows_arm64.zip",
            "hash": "$arm64"
        }
    },
    "bin": "kongkow.exe"
}
EOF
