#!/usr/bin/env bash
# each.sh: runs a go command in every piece by itself, as if the others weren't here.
#   scripts/each.sh vet ./...
# SKIP names pieces to leave out. Desktop needs a window system and is always out.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
export GOWORK=off
# Without this go looks again at every file the tests touched, to remember the
# result: a minute for the daemon's.
[ "$1" != test ] || set -- test -count=1 "${@:2}"
for mod in $(git ls-files -- '*go.mod' ':!bench' ':!apps/desktop'); do
  piece=$(dirname "$mod")
  case " ${SKIP:-} " in *" $piece "*) ;; *) echo "$piece" ;; esac
done | xargs -P "${JOBS:-4}" -I{} bash -c '
  cd "$1"; shift
  out=$(go "$@" 2>&1) || { echo "FAIL $PWD"; echo "$out" | grep -vE "no test files|^ok "; exit 1; }
  echo "ok   ${PWD##*/axon/}"' _ {} "$@"
