#!/usr/bin/env bash
# Oracle: hidden tests on a copy, plus the repo's own tests.
set -u
repo=$1 here=$(cd "$(dirname "$0")" && pwd)
PY=$(for c in python3 python; do "$c" -c "" >/dev/null 2>&1 && { echo "$c"; break; }; done)
work=$(mktemp -d); cp -r "$repo/." "$work/"; cp -r "$here/_hidden/." "$work/"; cd "$work"
out=$(timeout 60 "$PY" -m unittest -v tests.test_zz_hidden 2>&1)
pass=$(echo "$out" | grep -c '^test_hidden.* \.\.\. ok$')
total=$(grep -c 'def test_hidden' "$here/_hidden/tests/test_zz_hidden.py")
rm -f tests/test_zz_hidden.py
own=PASS; timeout 60 "$PY" -m unittest discover -s tests >/dev/null 2>&1 || own=FAIL
verdict=FAIL; [ "$pass" = "$total" ] && [ "$own" = PASS ] && verdict=PASS
echo "$verdict hidden=$pass/$total own_tests=$own"
rm -rf "$work"
