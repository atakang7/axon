#!/usr/bin/env bash
# Oracle: no GetUsr left anywhere, GetUser exists, builds, tests pass.
set -u
cd "$1"
left=$(grep -rn 'GetUsr\b' --include='*.go' --include='*.md' . | grep -v 'GetUser' | wc -l)
grep -q 'func GetUser(' users/users.go || { echo "FAIL: no func GetUser"; exit 1; }
[ "$left" = 0 ] || { echo "FAIL: $left GetUsr left"; exit 1; }
go build ./... 2>&1 | tail -3 || true
out=$(go test -count=1 ./... 2>&1) || { echo "FAIL: go test"; echo "$out" | tail -5; exit 1; }
echo "PASS"
