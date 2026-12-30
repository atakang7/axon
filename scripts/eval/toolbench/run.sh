#!/usr/bin/env bash
# Usage: scripts/eval/toolbench/run.sh BIN [BENCH...] — runs the 4 tool benches in parallel on C:/ev/tb/repo.
bin=$1; here=$(cd "$(dirname "$0")" && pwd); out=/c/ev/tb/runs; mkdir -p $out
benches=${@:2}; for b in ${benches:-explore brother council browser}; do
  w=$out/$b; rm -rf $w; cp -r /c/ev/tb/repo $w
  printf 'provider: openrouter\nmodel: deepseek-v4.1-flash\nmcp_servers:\n    mentor:\n        command: node\n        args: ["%s"]\nexplorer:\n    provider: openrouter\n    model: deepseek-v4.1-flash\n' "$(cd $here/../../../extension && pwd -W)/mentor-bridge.cjs" > $out/$b.yaml
  (cd $w && "$bin" -config $out/$b.yaml -prompt "$(cat $here/$b.md)" > $out/$b.txt 2>&1) &
done
wait