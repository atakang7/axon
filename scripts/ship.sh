#!/usr/bin/env bash
# ship.sh: publishes the release scripts/push.sh has ready for HEAD. It builds
# and tests nothing, so it takes seconds.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
sha=$(git rev-parse HEAD) tree=$(git rev-parse 'HEAD^{tree}')
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
git ls-remote origin "refs/tested/$tree" refs/heads/main 'refs/tags/v2.*' > "$work/refs" & refs=$!
gh api 'repos/{owner}/{repo}/releases?per_page=10' -q ".[]|select(.draft and .name==\"next $sha\")|[.id,.tag_name]|@tsv" > "$work/draft"
wait "$refs"
read -r id tag < "$work/draft" || { echo "ship: no release is ready for ${sha:0:8}: scripts/push.sh makes it" >&2; exit 1; }
grep -q "refs/tested/$tree" "$work/refs" || { echo "ship: ${sha:0:8} is not tested: scripts/push.sh does it" >&2; exit 1; }
grep -q "^$sha.refs/heads/main" "$work/refs" || { echo "ship: ${sha:0:8} is not what main is on GitHub" >&2; exit 1; }
! grep -q "refs/tags/$tag\$" "$work/refs" || { echo "ship: $tag is out already: scripts/push.sh makes the next" >&2; exit 1; }
notes=$(gh api 'repos/{owner}/{repo}/releases/generate-notes' -f tag_name="$tag" -f target_commitish="$sha" -q .body)
gh api -X PATCH "repos/{owner}/{repo}/releases/$id" -f tag_name="$tag" -f name="$tag" -f target_commitish="$sha" -f body="$notes" -F draft=false -f make_latest=true > /dev/null
echo "shipped $tag in ${SECONDS}s"
