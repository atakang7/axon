#!/usr/bin/env bash
# build.sh: every program of a release, for every system, into a folder.
#   scripts/build.sh v2.17.300 dist
# The launcher is axon_<os>_<arch>, as it always was, so an old axon can update
# to it. The others are axon-<name>_<os>_<arch>.gz, and the launcher gets them.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
tag=$1; mkdir -p "$2"; DIST=$(cd "$2" && pwd)
p=github.com/atakang7/axon/acp/piece
export LDF="-s -w -X $p.Version=$tag -X $p.Commit=$(git rev-parse --short=7 HEAD) -X $p.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
export DIST CGO_ENABLED=0 GOARM=6 GOWORK=off

one() { # one <os> <arch> <the program's main.go>
  export GOOS=$1 GOARCH=$2
  local name; name=$(basename "$(dirname "$3")")
  to="$DIST/${name}_${1}_${2}"
  [ "$name" != axon ] || [ "$1" != windows ] || to="$to.exe"
  (cd "${3%/cmd/*}" && go build -trimpath -ldflags "$LDF" -o "$to" "./cmd/$name")
  [ "$name" = axon ] || gzip -9 "$to"
}
export -f one

# A system's first build compiles what its others share.
for target in "linux amd64" "linux arm64" "windows amd64" "darwin amd64" "darwin arm64"; do
  for main in $(git ls-files '*/cmd/axon*/main.go'); do echo "$target $main"; done
done | xargs -P "${JOBS:-6}" -L 1 bash -c 'one "$@"' _
