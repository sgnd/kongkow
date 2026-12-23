#!/bin/sh
# Runs the Manifests check of sgnd/scoop-bucket on the manifest files
# given, minus the install: valid JSON with only the keys the check
# allows (so no install script and no dependency), only release archives
# of sgnd/<name> at the manifest's version, and one url and one SHA-256
# in each architecture. The release workflow runs it before it pushes a
# manifest, because a push to the bucket's main runs that check only
# after the manifest is live. The commands are those of
# the step "Check every manifest" in the bucket's
# .github/workflows/check.yml; change both together.
# Usage: scripts/scoop-bucket-check.sh bucket/kongkow.json
set -u

command -v jq >/dev/null || { echo "::error::no jq on this machine" >&2; exit 1; }
status=0
for f in "$@"; do
  [ -e "$f" ] || { echo "scoop-bucket-check: no file $f" >&2; status=1; continue; }
  # (awk checks the whole file name, .json included: $(basename) would drop
  # a line break before .json, and grep would pass a second line)
  base=${f##*/}
  NAME=$base awk 'BEGIN { exit ENVIRON["NAME"] !~ /^[a-z0-9][a-z0-9-]*\.json$/ }' || { echo "::error file=$f::$base is not a tool name"; status=1; continue; }
  name=${base%.json}
  errs=$(jq -r --arg name "$name" '
    def str: type == "string" and length > 0;
    def archs: .architecture | objects | to_entries[];
    def urls: [archs | .value | objects | .url | select(. != null)];
    def hashes: [archs | .value | objects | .hash | select(. != null)];
    if type != "object" then "not a JSON object" else
      (["version", "description", "homepage", "license", "bin"][] as $k | select(.[$k] | str | not) | "no \($k)"),
      (select(.version | str and test("^[0-9]+\\.[0-9]+\\.[0-9]+$") | not) | "the version is not X.Y.Z"),
      (select(.architecture | type == "object" and length > 0 | not) | "no architecture"),
      (.architecture | objects | keys[] | select(IN("64bit", "arm64") | not) | "architecture \(.) is not 64bit or arm64"),
      (keys[] | select(IN("##", "version", "description", "homepage", "license", "architecture", "bin") | not) | "the key \(.) is not allowed"),
      (archs | .key as $a | .value | if type != "object" then "architecture \($a) is not an object" else
        (keys[] | select(IN("url", "hash") | not) | "architecture \($a): the key \(.) is not allowed"),
        (select(.url | str | not) | "architecture \($a) has no url"),
        (select(.hash | str | not) | "architecture \($a) has no hash")
      end),
      ((.version | tostring | gsub("\\."; "\\.")) as $v | urls[] | select(type != "string" or (test("^https://github\\.com/sgnd/\($name)/releases/download/v\($v)/[A-Za-z0-9_.-]+$") | not)) | "\(.) is not a release archive of sgnd/\($name) at the manifest version"),
      (hashes[] | select(type != "string" or (test("^[0-9a-f]{64}$") | not)) | "the hash \(.) is not 64 lower-case hex")
    end' "$f") || { echo "::error file=$f::not valid JSON"; status=1; continue; }
  # jq on Windows ends its lines with CR LF
  errs=$(printf '%s' "$errs" | tr -d '\r')
  if [ -n "$errs" ]; then
    printf '%s\n' "$errs" | while IFS= read -r e; do echo "::error file=$f::$e"; done
    status=1
  fi
done
[ $# -gt 0 ] || { echo "usage: scoop-bucket-check.sh MANIFEST.json..." >&2; status=2; }
exit $status
