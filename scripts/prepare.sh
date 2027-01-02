#!/usr/bin/env bash
# prepare.sh: builds HEAD's release and uploads it as a draft nobody sees.
# scripts/push.sh runs it beside the tests; scripts/ship.sh publishes it.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
sha=$(git rev-parse HEAD)
last=$(git ls-remote --tags --refs origin 'v2.*' | sed 's#.*refs/tags/##' | sort -V | tail -1)
IFS=. read -r maj min pat <<<"${last#v}"
tag="v$maj.$min.$((pat + 1))"

# The drafts of this script are called "next <commit>" when whole, "next, uploading"
# until then. The commit itself may not be on GitHub yet.
drafts=$(gh api 'repos/{owner}/{repo}/releases?per_page=10' -q '.[]|select(.draft and (.name|startswith("next")))|[.id,.tag_name,.name]|@csv' | tr -d '"')
if grep -q ",$tag,next $sha\$" <<<"$drafts"; then echo "$tag is ready"; exit; fi

dist=$(mktemp -d); trap 'rm -rf "$dist"' EXIT
p=github.com/atakang7/axon/acp/piece
ldf="-s -w -X $p.Version=$tag -X $p.Commit=${sha:0:7} -X $p.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
mkdir "$dist/out" "$dist/ui"; out=$dist/out
pids=()
scripts/build.sh "$tag" "$out" & pids+=($!)
(cd apps/desktop && GOWORK=off GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath -ldflags "$ldf" -o "$out/axon-desktop_windows_amd64.exe" .) & pids+=($!)
# From a copy: its version goes into package.json, and the tests need a clean tree.
(vsce=$PWD/apps/vscode/node_modules/@vscode/vsce/vsce
 git archive "$sha:apps/vscode" | tar -x -C "$dist/ui"; cd "$dist/ui"; npm pkg set version="${tag#v}" > /dev/null
 node "$vsce" package --no-dependencies --out "$out/axon-ui.vsix" > /dev/null) & pids+=($!)
for p in "${pids[@]}"; do wait "$p" || { echo "prepare: build failed" >&2; exit 1; }; done
git archive --format=zip -o "$out/axon-chrome.zip" "$sha:apps/chrome"
cp settings.example.yaml "$out/axon.example.yaml" # the name Axon Web Embed downloads
(cd "$out" && sha256sum axon_* axon-*_* > checksums.txt)

for d in $(cut -d, -f1 <<<"$drafts"); do gh api -X DELETE "repos/{owner}/{repo}/releases/$d"; done
id=$(gh api 'repos/{owner}/{repo}/releases' -f tag_name="$tag" -f name='next, uploading' -F draft=true -q .id)
# One that stalls is sent again. gh finds a draft by its tag.
export tag
find "$out" -type f -print0 | xargs -0 -P 10 -I{} bash -c '
  for try in 1 2 3; do gh release upload "$tag" "$1" --clobber > /dev/null && exit; done; exit 1' _ {} ||
  { echo "prepare: upload failed" >&2; exit 1; }
gh api -X PATCH "repos/{owner}/{repo}/releases/$id" -f tag_name="$tag" -f name="next $sha" > /dev/null
echo "$tag is ready"
