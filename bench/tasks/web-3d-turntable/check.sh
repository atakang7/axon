#!/usr/bin/env bash
# Open-ended task: no automatic verdict. Judged from screenshots.
repo=$1
[ -f "$repo/index.html" ] && echo "BUILT files=$(cd "$repo" && git status --porcelain | wc -l)" || echo "FAIL no index.html"
