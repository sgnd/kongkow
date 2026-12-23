#!/bin/sh
# Writes the Homebrew formula of one kongkow release to stdout, from the
# release's checksums.txt. The release workflow runs it on every tag and
# pushes the result to sgnd/homebrew-tap (Formula/kongkow.rb).
# Usage: scripts/homebrew-formula.sh vX.Y.Z dist/checksums.txt
set -eu

tag=$1
sums=$2
# the tag goes into URLs and Ruby strings: nothing but vX.Y.Z
# (awk matches the whole value: grep would pass a second line after a good one)
TAG=$tag awk 'BEGIN { exit ENVIRON["TAG"] !~ /^v[0-9]+\.[0-9]+\.[0-9]+$/ }' || {
  echo "homebrew-formula: $tag is not vX.Y.Z" >&2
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
  echo "homebrew-formula: $sums has no SHA-256 for $1" >&2
  exit 1
}

base="https://github.com/sgnd/kongkow/releases/download/$tag"
darwin_arm64=$(sha kongkow_darwin_arm64.tar.gz)
darwin_amd64=$(sha kongkow_darwin_amd64.tar.gz)
linux_arm64=$(sha kongkow_linux_arm64.tar.gz)
linux_amd64=$(sha kongkow_linux_amd64.tar.gz)

cat <<EOF
# Written by the release workflow of sgnd/kongkow (scripts/homebrew-formula.sh)
# from the signed checksums.txt of $tag. Do not edit by hand.
class Kongkow < Formula
  desc "Command-line tool that posts to Telegram, Mastodon, Bluesky and a folder"
  homepage "https://github.com/sgnd/kongkow"
  license "AGPL-3.0-only"

  on_macos do
    on_arm do
      url "$base/kongkow_darwin_arm64.tar.gz"
      sha256 "$darwin_arm64"
    end
    on_intel do
      url "$base/kongkow_darwin_amd64.tar.gz"
      sha256 "$darwin_amd64"
    end
  end

  on_linux do
    on_arm do
      url "$base/kongkow_linux_arm64.tar.gz"
      sha256 "$linux_arm64"
    end
    on_intel do
      url "$base/kongkow_linux_amd64.tar.gz"
      sha256 "$linux_amd64"
    end
  end

  def install
    bin.install "kongkow"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/kongkow version")
  end
end
EOF
