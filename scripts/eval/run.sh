#!/usr/bin/env bash
# Runs one eval task with one axon binary and prints one line of metrics.
#
#   scripts/eval/run.sh AXON_BIN TASK MODEL OUT_DIR [LABEL]
#
# The task's fixture is copied into a fresh git repository, axon runs its
# prompt once (-prompt) with its own data dir, then the task's check.sh decides
# pass or fail. Metrics come from the session file: requests, tokens, cache
# hits, cost, and the shape of the work (tool calls per reply, tools used).
set -euo pipefail

bin=$1 task=$2 model=$3 out=$4 label=${5:-run}
here=$(cd "$(dirname "$0")" && pwd)
tdir=$here/tasks/$task
[ -d "$tdir/fixture" ] || { echo "no task $task" >&2; exit 2; }

# The first Python that runs: on Windows "python3" may be the Store stub.
PY=$(for c in python3 python; do "$c" -c "" >/dev/null 2>&1 && { echo "$c"; break; }; done)
[ -n "$PY" ] || { echo "no python" >&2; exit 2; }

run=$out/$task-$label-$(date +%H%M%S)
mkdir -p "$run/data"
cp -r "$tdir/fixture" "$run/repo"
(cd "$run/repo" && git init -q && git add -A && git -c user.email=eval@local -c user.name=eval commit -qm fixture)

cat > "$run/config.yaml" <<EOF
provider: openrouter
model: $model
EOF

export AXON_DATA_DIR="$run/data"
# Each run remembers what the user taught, never what earlier eval runs
# learned: it starts from a copy of the user's store without eval lessons
# (scope project:repo, the eval checkout's name) and writes only to that copy.
mem_src=${EVAL_MEMORY_SEED:-${LOCALAPPDATA:-$HOME/.local/share}/axon/memory.jsonl}
grep -v '"scope": *"project:repo"' "$mem_src" > "$run/memory.jsonl" 2>/dev/null || true
export AXON_MEMORY="$run/memory.jsonl"
# Each run gets its own config dir, so the model the user last picked in the
# editor (models.json) cannot replace the model under test. The user's axon
# settings, credentials and catalog are carried over; EVAL_AXON_YAML adds
# settings for this run only (e.g. a reasoning effort).
base=${XDG_CONFIG_HOME:-$HOME/.config}
mkdir -p "$run/xdg/axon"
{ cat "$base/axon/axon.yaml" 2>/dev/null; printf '%s\n' "${EVAL_AXON_YAML:-}"; } > "$run/xdg/axon/axon.yaml"
[ -f "$base/axon/.env" ] && cp "$base/axon/.env" "$run/xdg/axon/.env"
udir=$base/axon; [ -f "$udir/models.json" ] || udir=$base/axon
for f in "$udir"/catalog*.json; do [ -f "$f" ] && cp "$f" "$run/xdg/axon/"; done
route=$(sed -n "s|.*\"$model\": *\"\([^\"]*\)\".*|\1|p" "$udir/models.json" 2>/dev/null | head -1)
# The run thinks as hard as the user's own setting, so a baseline measures what they get.
effort=$(sed -n 's|.*"reasoning_effort": *"\([^"]*\)".*|\1|p' "$udir/models.json" 2>/dev/null | head -1)
printf '{"provider":"openrouter","model":"%s","route":"%s","browser":true,"mentor":true,"reasoning_effort":"%s"}\n' "$model" "$route" "$effort" > "$run/xdg/axon/models.json"
# council (frontier web-chat review, screenshots included) and the browser come
# from the mentor bridge; without it the prompt's visual review cannot happen.
bridge=$(cd "$(dirname "$0")/../../extension" && pwd)/mentor-bridge.cjs
[ -f "$bridge" ] && [ "${AXON_BROTHER:-}" = 1 ] && printf 'mcp_servers:
    mentor:
        command: node
        args: ["%s"]
' "$(cygpath -m "$bridge" 2>/dev/null || echo "$bridge")" >> "$run/config.yaml"
# No reviewer, no run: a run that cannot be judged stops instead of passing blind.
[ -f "$bridge" ] && [ "${AXON_BROTHER:-}" = 1 ] && printf 'review:
    required: true
    probe: council_status
    contract: CONTRACT.md
' >> "$run/xdg/axon/axon.yaml"
export XDG_CONFIG_HOME="$run/xdg"
# The run knows its wall-clock budget (axon adds the time to tool results);
# The hard kill (EVAL_TIMEOUT, default 4h) only catches a stuck run.
[ -n "${EVAL_TIME_BUDGET:-}" ] && export AXON_TIME_BUDGET=$EVAL_TIME_BUDGET  # no clock by default: the run ends when the judges pass it
start=$(date +%s)
set +e
(cd "$run/repo" && timeout ${EVAL_TIMEOUT:-14400} "$bin" -config "$run/config.yaml" -prompt "$(cat "$tdir/prompt.md")") 2>&1 | perl -MTime::HiRes=time -ne 'BEGIN{$|=1;$t0=time} printf "%7.1f %s", time-$t0, $_' > "$run/transcript.txt"
code=${PIPESTATUS[0]}
set -e
secs=$(( $(date +%s) - start ))
echo "$secs" > "$run/seconds"

verdict=$(bash "$tdir/check.sh" "$run/repo" "$tdir/fixture" 2>&1 | grep -v "^warning:" | tail -5 | tr '\n' ' ' || true)

# Keep the run's trace beside it and judge how its time was spent.
trace=$(sed -n 's/.*axon: trace: //p' "$run/transcript.txt" | head -1 | tr -d '\r')
obs='{}'
if [ -n "$trace" ] && [ -f "$trace" ]; then
  cp "$trace" "$run/trace.jsonl"
  obs=$("$PY" "$here/observe.py" "$run/trace.jsonl" 2>/dev/null || echo '{}')
fi
echo "$obs" > "$run/observe.json"

EVAL_HERE="$here" EVAL_BIN="$bin" EVAL_MODEL_ID="$model" "$PY" - "$run/data" "$task" "$label" "$secs" "$code" "$verdict" "$run/observe.json" <<'PY'
import glob, json, os, sys
data, task, label, secs, code, verdict, obsf = sys.argv[1:]
obs = json.load(open(obsf, encoding="utf-8"))
files = glob.glob(os.path.join(data, "sessions", "*.json"))
s = json.load(open(max(files, key=os.path.getsize), encoding="utf-8")) if files else {}
asst = [m for m in s.get("messages", []) if m.get("role") == "assistant"]
calls = [c["function"]["name"] for m in asst for c in (m.get("tool_calls") or [])]
tools = {}
for n in calls:
    tools[n] = tools.get(n, 0) + 1
prompt = s.get("prompt_tokens", 0)
print(json.dumps({
    "task": task, "label": label, "verdict": verdict.strip()[:160], "exit": int(code),
    "seconds": int(secs), "requests": s.get("requests", len(asst)), "replies": len(asst),
    "tool_calls": len(calls), "calls_per_reply": round(len(calls) / max(1, len(asst)), 2),
    "tools": tools, "prompt_tokens": prompt, "completion_tokens": s.get("completion_tokens", 0),
    "cache_hit": round(s.get("cached_tokens", 0) / prompt, 2) if prompt else 0,
    "cost": round(s.get("cost", 0), 4), "observe": obs,
}))
# Every measured run lands on the public progress page by itself.
if os.environ.get("EVAL_PROGRESS", "1") != "0":
    import subprocess
    w = verdict.strip().split()[0].upper() if verdict.strip() else "FAIL"
    result = w if w in ("PASS", "FAIL", "BUILT", "PARTIAL", "TIMEOUT") else "FAIL"
    subprocess.run([sys.executable, os.path.join(os.environ["EVAL_HERE"], "..", "progress_add.py"),
        "--bin", os.environ["EVAL_BIN"], "--model", os.environ["EVAL_MODEL_ID"], "--task", task,
        "--result", result, "--wall", secs, "--cost", str(s.get("cost", 0)),
        "--steps", str(s.get("requests", len(asst))), "--tool-calls", str(len(calls)),
        "--prompt-tokens", str(prompt)], stdout=sys.stderr)
PY
