#!/usr/bin/env bash
# Human-judged task: Atakan decides pass or fail by playing it. This only
# rules out a run that produced nothing.
repo=$1
[ -f "$repo/index.html" ] || { echo "FAIL no index.html"; exit 0; }
grep -q three "$repo"/*.html "$repo"/*.js 2>/dev/null || { echo "FAIL no three.js"; exit 0; }
echo "REVIEW human verdict needed: $repo/index.html"
