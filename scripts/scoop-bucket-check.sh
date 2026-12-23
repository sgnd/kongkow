#!/bin/sh
# Runs the Manifests check of sgnd/scoop-bucket on the manifest files
# given, minus the install: valid JSON with the fields Scoop needs, no
# install scripts, only release archives of sgnd/<name> at the manifest's
# version, and one SHA-256 for each url. The release workflow runs it
# before it pushes a manifest, because a push to the bucket's main runs
# that check only after the manifest is live. The commands are those of
# the step "Check every manifest" in the bucket's
# .github/workflows/check.yml; change both together.
# Usage: scripts/scoop-bucket-check.sh bucket/kongkow.json
set -u

status=0
for f in "$@"; do
  [ -e "$f" ] || { echo "scoop-bucket-check: no file $f" >&2; status=1; continue; }
  name=$(basename "$f" .json)
  printf '%s\n' "$name" | grep -Eqx '[a-z0-9][a-z0-9-]*' || { echo "::error file=$f::$name is not a tool name"; status=1; continue; }
  errs=$(jq -r --arg name "$name" '
    def str: type == "string" and length > 0;
    def urls: [.url?, (.architecture? | .[]? | .url?)] | flatten | map(select(. != null));
    def hashes: [.hash?, (.architecture? | .[]? | .hash?)] | flatten | map(select(. != null));
    if type != "object" then "not a JSON object" else
      (["version", "description", "homepage", "license", "bin"][] as $k | select(.[$k] | str | not) | "no \($k)"),
      (select(.version | str and test("^[0-9]+\\.[0-9]+\\.[0-9]+$") | not) | "the version is not X.Y.Z"),
      (select(.architecture | type == "object" and length > 0 | not) | "no architecture"),
      (.architecture | objects | keys[] | select(IN("64bit", "arm64") | not) | "architecture \(.) is not 64bit or arm64"),
      ([.. | objects | keys[]] | unique[] | select(IN("installer", "uninstaller", "pre_install", "post_install", "pre_uninstall", "post_uninstall", "checkver", "autoupdate")) | "has \(.)"),
      (urls as $u | hashes as $h | select(($u | length) == 0 or ($u | length) != ($h | length)) | "\($u | length) urls but \($h | length) hashes"),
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
