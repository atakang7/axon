#!/usr/bin/env bash
# here.sh: builds every program of Axon for this machine into a folder.
#   scripts/here.sh ~/.local/bin
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
mkdir -p "$1"; to=$(cd "$1" && pwd)
for cmd in $(git ls-files '*/cmd/axon*/main.go'); do
  echo "$cmd"
done | TO=$to xargs -P 4 -I{} sh -c 'cd "${1%/cmd/*}" && GOWORK=off go build -o "$TO/" "./cmd/$(basename "$(dirname "$1")")"' _ {}
