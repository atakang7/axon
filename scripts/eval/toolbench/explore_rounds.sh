#!/usr/bin/env bash
# Usage: scripts/eval/toolbench/explore_rounds.sh BIN
# 10 parallel axon runs, each makes exactly one explore call (a model asked for
# 10 in one run skips the tool and reads files itself).
bin=$1; out=/c/ev/tb/runs
qs=(
  "How does a run decide it may finish? Trace loop.go, verify and the gates."
  "List every gate that can refuse a write and its condition."
  "How does brother's spec call run in the background and get delivered?"
  "How is memory loaded, scored and injected into the prompt?"
  "How are tool calls grouped and run in parallel?"
  "How is the context pruned when it grows?"
  "How are traces written and what does each event kind hold?"
  "How are council reviews required and checked?"
  "How does the timemap package build its heatmap?"
  "How do expectations (runWatch) detect misses?"
)
for i in "${!qs[@]}"; do
  n=$((i+1)); w=$out/ex$n; rm -rf "$w"; cp -r /c/ev/tb/repo "$w"
  p="Tool speed benchmark. Your first and only tool call must be the explore tool (not read_file, not grep) with question: ${qs[$i]} After its result arrives, reply with the single word DONE. Do not write any file."
  (cd "$w" && "$bin" -config "$out/explore.yaml" -prompt "$p" > "$out/ex$n.txt" 2>&1) &
done
wait
