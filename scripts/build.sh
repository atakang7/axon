#!/usr/bin/env bash
# build.sh: every program of a release, for every system, into a folder.
#   scripts/build.sh v2.17.300 dist
# The launcher is axon_<os>_<arch>, as it always was, so an old axon can update
# to it. The others are axon-<name>_<os>_<arch>.gz, and the launcher gets them.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
tag=$1 dist=$2
p=github.com/atakang7/axon/v2/acp/piece
export LDF="-s -w -X $p.Version=$tag -X $p.Commit=$(git rev-parse --short=7 HEAD) -X $p.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
export DIST=$dist CGO_ENABLED=0 GOARM=6

one() { # one <os> <arch> <folder in cmd/>
  export GOOS=$1 GOARCH=$2
  to="$DIST/${3}_${1}_${2}"
  [ "$3" != axon ] || [ "$1" != windows ] || to="$to.exe"
  go build -trimpath -ldflags "$LDF" -o "$to" "./cmd/$3"
  [ "$3" = axon ] || gzip -9 "$to"
}
export -f one

# A system's first build compiles what its others share.
for target in "linux amd64" "linux arm64" "windows amd64" "darwin amd64" "darwin arm64"; do
  for cmd in cmd/axon*/; do echo "$target $(basename "$cmd")"; done
done | xargs -P "${JOBS:-6}" -L 1 bash -c 'one "$@"' _
