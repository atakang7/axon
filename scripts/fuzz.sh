#!/usr/bin/env bash
# Feeds every reader in Axon made-up input: scripts/fuzz.sh <time for each>.
set -uo pipefail
cd "$(dirname "$0")/.."
bad=0
while IFS=: read -r file name; do
  echo "== $name ($file)"
  go test -run '^$' -fuzz "^$name\$" -fuzztime "${1:-1m}" -fuzzminimizetime 20x "./$(dirname "$file")" | tail -25 || bad=1
done < <(git grep -E '^func Fuzz\w+' -- '*_test.go' | sed -E 's/^([^:]+):func (Fuzz[A-Za-z0-9_]+).*/\1:\2/')
exit $bad
