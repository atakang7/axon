#!/usr/bin/env bash
# Runs a benchmark: every task REPS times with one axon binary, PAR at a time.
#
#   scripts/eval/bench.sh BIN LABEL OUT_DIR [REPS] [PAR] [TASK...]
#
# Appends one JSON line per run to OUT_DIR/results.jsonl. Compare labels with
#   python scripts/eval/compare.py OUT_DIR/results.jsonl
# The default task set spans easy, moderate and hard work with oracles.
set -u
bin=$1 label=$2 out=$3 reps=${4:-1} par=${5:-4}
shift $(( $# < 5 ? $# : 5 ))
here=$(cd "$(dirname "$0")" && pwd)
tasks=${*:-"py-median go-rename go-pricing py-report-format go-health py-ratelimit py-semver go-tasks-api py-uriref py-cron"}
model=${EVAL_MODEL:-$(sed -n 's|.*"model": *"\([^"]*\)".*|\1|p' "${XDG_CONFIG_HOME:-$HOME/.config}/axon/models.json" | head -1)}
mkdir -p "$out"
export EVAL_PROGRESS=${EVAL_PROGRESS-0} EVAL_NO_COUNCIL=${EVAL_NO_COUNCIL-1} EVAL_TIMEOUT=${EVAL_TIMEOUT:-1800}
for r in $(seq 1 "$reps"); do for t in $tasks; do echo "$t $r"; done; done |
  xargs -P "$par" -L 1 bash -c 'line=$("$0"/run.sh "$1" "$5" "$2" "$3" "$4-$6" 2>>"$3/errors.log" | tail -1); [ -n "$line" ] && echo "$line" >> "$3/results.jsonl"; echo "done $5 $6 $line" | cut -c1-200' "$here" "$bin" "$model" "$out" "$label"
