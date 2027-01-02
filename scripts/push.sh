#!/usr/bin/env bash
# push.sh: tests HEAD here, pushes it with the proof, and has its release ready.
#
#   tests -> refs/tested/<tree> -> CI finds it and runs no tests
#   build -> a draft release    -> scripts/ship.sh only publishes it
#
# The proof is for the files themselves, not the commit: the same files are
# never tested twice. A piece is tested again only when it, or one it uses,
# changed. A push without this script is tested by CI.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
t0=$SECONDS
die() { echo "push: $*" >&2; exit 1; }
lap() { printf '%-22s %4ds\n' "$1" $((SECONDS - t0)); }

[ -z "$(git status --porcelain)" ] || die "commit first"
branch=$(git symbolic-ref --short HEAD) || die "not on a branch"
sha=$(git rev-parse HEAD) tree=$(git rev-parse 'HEAD^{tree}')
passed=$(git rev-parse --path-format=absolute --git-common-dir)/axon-tested
logs=$(mktemp -d); mkdir -p "$passed"
export GOWORK=off
trap 'kill $(jobs -p) 2>/dev/null || true' EXIT

# key names the files that paths hold, with the tools that test them.
tools="$(go version) $(node --version)"
key() { { echo "$tools"; for p in "$@"; do git rev-parse "HEAD:$p"; done; } | git hash-object --stdin; }

# once NAME "PATHS" COMMAND...: runs the command unless it passed on these paths.
once() {
  local name=$1 k; k=$(key scripts/push.sh $2); shift 2
  [ ! -e "$passed/$k" ] || { echo "same   $name"; return; }
  local s=$SECONDS log="$logs/${name//\//-}"
  if "$@" > "$log" 2>&1; then
    echo "$name" > "$passed/$k"; echo "ok     $name $((SECONDS - s))s"
  else
    echo "FAILED $name"; grep -vE '^(ok|✔|=== |--- (PASS|SKIP)|PASS| +--- (PASS|SKIP))|no test files' "$log" | tail -60; return 1
  fi
}

piece() { # a Go module by itself, with the systems it is released for
  cd "$1"; go vet ./...
  for os in linux darwin; do GOOS=$os CGO_ENABLED=0 go vet ./...; done
  go test -count=1 -timeout 5m ./...
}
desktop() { cd apps/desktop; go vet -tags production ./...; go test -count=1 ./conn ./internal/...; }
extension() {
  (cd apps/vscode; npm run -s lint; npm test -s)
  node --test tools/chrome/test/*.test.js
}
e2e() { # the real programs; what updates them goes last, by itself
  cd e2e; go vet .; go vet ./...
  go test -count=1 $(go list ./... | tail -n +2)
  local t=$logs/e2e.test.exe parts=() n=4 i
  go test -c -o "$t" .
  "$t" -test.list . | grep '^Test' > "$logs/list"
  for ((i = 0; i < n; i++)); do
    "$t" -test.timeout 5m -test.run "^($(grep -vE 'Soak|TheRealProgram' "$logs/list" | awk -v i=$i -v n=$n 'NR%n==i' | paste -sd'|'))\$" & parts+=($!)
  done
  for i in "${parts[@]}"; do wait "$i"; done
  "$t" -test.timeout 5m -test.run 'Soak|TheRealProgram'
}
# set -e does nothing inside an if, so each one runs in a shell of its own.
export logs; export -f piece desktop extension e2e
alone() { bash -euo pipefail -c '"$@"' _ "$@"; }

[ -z "$(gofmt -l $(git ls-files '*.go'))" ] || die "gofmt these: $(gofmt -l $(git ls-files '*.go') | tr '\n' ' ')"
python scripts/progress_check.py > /dev/null || die "docs/progress.json is not a clean measurement log"

if [ "$branch" = main ]; then scripts/prepare.sh > "$logs/prepare" 2>&1 & ready=$!; fi

if ! git ls-remote --exit-code origin "refs/tested/$tree" > /dev/null; then
  jobs=()
  next() { # at most three at once
    while [ "$(jobs -rp | wc -l)" -ge 4 ]; do sleep 0.2; done
    once "$@" & jobs+=($!)
  }
  next apps/vscode "apps tools/chrome" alone extension
  # The runtime's take longest, so they start first.
  for mod in runtime/go.mod $(git ls-files -- '*go.mod' ':!bench' ':!e2e' ':!runtime'); do
    p=$(dirname "$mod")
    uses=$(tr -d '\r' < "$mod" | sed -nE 's#.*=> (\.\./)+##p' | tr '\n' ' ')
    if [ "$p" = apps/desktop ]; then next "$p" "$p $uses" alone desktop; else next "$p" "$p $uses" alone piece "$p"; fi
  done
  bad=0; for j in "${jobs[@]}"; do wait "$j" || bad=1; done
  [ $bad = 0 ] || die "nothing was pushed"
  once e2e "e2e acp agents apps daemon launcher plugs runtime tools scripts go.work .github" alone e2e || die "nothing was pushed"
fi
lap tested

[ "$(git rev-parse HEAD)" = "$sha" ] && [ -z "$(git status --porcelain)" ] || die "the files changed while they were tested: again, please"
git push -q --atomic origin "$sha:refs/heads/$branch" "$sha:refs/tested/$tree"
lap pushed

if [ "$branch" = main ]; then
  wait "$ready" || { tail -20 "$logs/prepare" >&2; die "it is pushed, but its release is not ready"; }
  lap "$(tail -1 "$logs/prepare")"
fi
rm -rf "$logs"
