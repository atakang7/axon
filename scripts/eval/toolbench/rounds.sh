#!/usr/bin/env bash
# Usage: scripts/eval/toolbench/rounds.sh BIN [N]
# N parallel axon runs, one browser round each (a model quits a 10-round loop
# early). Each also calls screenshot, git_checkpoint and direction_checkpoint.
bin=$1; n=${2:-10}; here=$(cd "$(dirname "$0")" && pwd); out=/c/ev/tb/runs
for i in $(seq 1 "$n"); do
  w=$out/br$i; rm -rf "$w"; cp -r /c/ev/tb/repo "$w"
  p=$(sed -e "s/Do 10 rounds\./Do round $i only./" "$here/browser.md")
  p="$p
Then call screenshot on page.html, git_checkpoint with action list, and direction_checkpoint with note 'round $i done'."
  (cd "$w" && "$bin" -config "$out/browser.yaml" -prompt "$p" > "$out/br$i.txt" 2>&1) &
done
wait
