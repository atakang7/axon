#!/usr/bin/env bash
# ship.sh: release HEAD from this machine in seconds.
#   tests (go's cache makes an unchanged package instant) -> next patch tag ->
#   5 binaries, Desktop for Windows, the VS Code and Chrome extensions built in parallel -> one GitHub release.
# Usage: scripts/ship.sh            (vet + build; FULL_TESTS=1 runs the whole suite)
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
t0=$(date +%s%N)
lap() { printf "%-8s %5.1fs\n" "$1" "$(( ($(date +%s%N) - t0) / 100000000 ))e-1"; }

[ -z "$(git status --porcelain)" ] || { echo "ship: commit first" >&2; exit 1; }
sha=$(git rev-parse HEAD)
git push -q origin HEAD:main 2>/dev/null & push=$!
go vet ./... || { echo "ship: vet failed" >&2; exit 1; }
python scripts/progress_check.py >/dev/null || { python scripts/progress_check.py >&2; echo "ship: docs/progress.json is not a clean measurement log" >&2; exit 1; }
if [ "${FULL_TESTS:-}" = 1 ]; then go test ./... >/dev/null || { echo "ship: tests failed" >&2; go test ./... 2>&1 | grep -E "^(--- FAIL|FAIL)" ; exit 1; }; fi
lap tests

last=$(git ls-remote --tags --refs origin 'v2.*' | sed 's#.*refs/tags/##' | sort -V | tail -1)
IFS=. read -r maj min pat <<<"${last#v}"
tag="v$maj.$min.$((pat + 1))"

dist=$(mktemp -d)
ldf="-s -w -X main.version=$tag -X main.commit=${sha:0:7} -X main.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
pids=()
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
  os=${target%/*}; arch=${target#*/}; ext=""; [ "$os" = windows ] && ext=.exe
  GOOS=$os GOARCH=$arch GOARM=6 CGO_ENABLED=0 go build -trimpath -ldflags "$ldf" -o "$dist/axon_${os}_${arch}${ext}" ./cmd/axon &
  pids+=($!)
done
( cd desktop && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath -ldflags "$ldf" -o "$dist/axon-desktop_windows_amd64.exe" . ) &
pids+=($!)
( cd extension && cp package.json "$dist/pkg.bak" && npm pkg set version="${tag#v}" >/dev/null \
  && node_modules/.bin/vsce package --no-dependencies --out "$dist/axon-ui.vsix" >/dev/null; rc=$?; cp "$dist/pkg.bak" package.json; rm "$dist/pkg.bak"; exit $rc ) &
pids+=($!)
for p in "${pids[@]}"; do wait "$p" || { echo "ship: build failed" >&2; exit 1; }; done
wait "$push" || { echo "ship: push failed" >&2; exit 1; }
git archive --format=zip -o "$dist/axon-chrome.zip" "$sha:chrome-extension"
cp settings.example.yaml "$dist/axon.example.yaml" # the name Axon Web Embed downloads
(cd "$dist" && sha256sum axon_* axon-desktop_* > checksums.txt)
lap build

# A draft first, every file uploaded at once, then published: one upload at a
# time is most of the wait.
gh release create "$tag" --target "$sha" --generate-notes --draft >/dev/null
up=(); for f in "$dist"/*; do gh release upload "$tag" "$f" >/dev/null & up+=($!); done
for p in "${up[@]}"; do wait "$p" || { echo "ship: upload failed" >&2; exit 1; }; done
gh release edit "$tag" --draft=false --latest >/dev/null
lap release
echo "shipped $tag"
rm -rf "$dist"
