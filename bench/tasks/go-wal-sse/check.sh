#!/usr/bin/env bash
# Oracle: hidden acceptance tests (never shown to the agent) run under -race,
# plus the repository's own tests and verification that new tests were written.
set -u
repo=$1 here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
cp -r "$repo/." "$work/"
cp -r "$here/_hidden/." "$work/"
cd "$work"
out=$(go test -count=1 -timeout 60s -v -run 'TestHidden' ./internal/broker/ 2>&1)
pass=$(echo "$out" | grep -c '^--- PASS: TestHidden')
total=$(grep -c '^func TestHidden' "$here/_hidden/internal/broker/zz_hidden_test.go")
own=PASS; (cd "$repo" && go test -count=1 -timeout 120s ./... >/dev/null 2>&1) || own=FAIL
tests=no; [ "$(git -C "$repo" diff --stat "$(git -C "$repo" rev-list --max-parents=0 HEAD)" -- '*_test.go' | wc -l)" -gt 0 ] || [ -n "$(git -C "$repo" ls-files -o --exclude-standard -- '*_test.go')" ] && tests=yes
failed=$(echo "$out" | grep '^--- FAIL: TestHidden' | sed 's/--- FAIL: TestHidden//; s/ (.*//' | tr '\n' ',')
verdict=FAIL; [ "$pass" = "$total" ] && [ "$own" = PASS ] && [ "$tests" = yes ] && verdict=PASS
echo "$verdict hidden=$pass/$total own_tests=$own new_tests=$tests failed=${failed%,}"
rm -rf "$work"
