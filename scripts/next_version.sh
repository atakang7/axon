#!/usr/bin/env bash
# next_version.sh <commit> [picked tag]: the version a commit ships as, as
# "tag=v2.X.Y", or "tag=" when there is nothing to ship.
set -euo pipefail
sha=$1 picked=${2:-}
say() { echo "next_version: $1" >&2; echo "tag=${2:-}"; exit 0; }

if [ -n "$picked" ]; then
  [[ $picked == v2.* ]] || { echo "next_version: run this on a v2 tag, not on $picked" >&2; exit 1; }
  say "picked by hand" "$picked"
fi
last=$(git tag -l 'v2.*' | grep -E '^v2\.[0-9]+\.[0-9]+$' | sort -V | tail -1)
[ -n "$last" ] || { echo "next_version: no release to count on from" >&2; exit 1; }
# Released already, or not built on the last release: never send machines backwards.
if [ "$(git rev-parse "$sha^{commit}")" = "$(git rev-parse "$last^{commit}")" ]; then say "$sha is $last"; fi
if ! git merge-base --is-ancestor "$last" "$sha"; then say "$sha does not have what is in $last"; fi
if git diff --quiet "$last" "$sha" -- . ':!docs' ':!.github' ':(exclude,glob)*.md'; then say "only words changed since $last"; fi
IFS=. read -r maj min pat <<<"${last#v}"
say "after $last" "v$maj.$min.$((pat + 1))"
