"""Second-by-second profile of an eval run from cortex's trace (~/AppData/Local/cortex/trace).

usage: python prof.py RUN_DIR [N]
Prints where wall time went (model waits, each tool, gaps), then the N slowest steps.
"""
import glob
import json
import os
import sys
from datetime import datetime

run = os.path.abspath(sys.argv[1])
top = int(sys.argv[2]) if len(sys.argv) > 2 else 15
tdir = os.path.join(os.environ.get("LOCALAPPDATA", ""), "cortex", "trace")


def first(path):
    with open(path, encoding="utf-8") as f:
        return json.loads(f.readline() or "{}")


repo = os.path.normcase(os.path.join(run, "repo"))
since = os.path.getmtime(os.path.join(run, "config.yaml")) - 5
cands = [p for p in glob.glob(os.path.join(tdir, "*.jsonl")) if os.path.getmtime(p) >= since]
trace = next((p for p in cands
              if os.path.normcase(first(p).get("run", {}).get("cwd", "")) == repo), None)
if not trace:
    sys.exit("no trace for " + run)

ev = [json.loads(l) for l in open(trace, encoding="utf-8") if l.strip()]
def T(e):
    s = e["time"]
    head, tz = s[:-6], s[-6:]
    if "." in head:
        a, frac = head.split(".")
        head = a + "." + frac[:6].ljust(6, "0")
    return datetime.fromisoformat(head + tz).timestamp()
t0, tend = T(ev[0]), T(ev[-1])

steps = []  # (start, end, kind, label)
open_calls, api_at, reason = {}, None, 0
for e in ev:
    k, t = e["kind"], T(e)
    if k == "api_call":
        api_at, reason = t, 0
    elif k == "reasoning":
        reason += len(e.get("text", ""))
    elif k in ("tool_call", "assistant_end", "usage") and api_at is not None:
        steps.append((api_at, t, "model", f"think {reason} chars"))
        api_at = None
    if k == "tool_call":
        tl = e["tool"]
        args = json.dumps(tl.get("args", {}), ensure_ascii=False)[:100]
        open_calls[tl["id"]] = (t, tl["name"], args)
    elif k == "tool_result":
        tl = e["tool"]
        if tl["id"] in open_calls:
            a, n, args = open_calls.pop(tl["id"])
            res = str(tl.get("result", ""))
            bad = " ERR" if ("exit_code: 0" not in res and n == "bash") or "error" in res[:200].lower() else ""
            steps.append((a, t, "tool:" + n, args + bad))
    elif k in ("error", "retry"):
        steps.append((t, t, k, json.dumps(e)[:120]))

# wall-clock coverage: merge intervals so parallel tools are not double counted
busy, last = 0.0, t0
for a, b, _, _ in sorted(steps):
    if b > last:
        busy += b - max(a, last)
        last = b
total = tend - t0
by = {}
for a, b, k, _ in steps:
    s = by.setdefault(k, [0.0, 0])
    s[0] += b - a
    s[1] += 1
print(f"{os.path.basename(run)}  total {total:.0f}s  steps {len(steps)}  unaccounted {total - busy:.0f}s")
for k, (sec, n) in sorted(by.items(), key=lambda x: -x[1][0]):
    print(f"  {k:20s} {sec:7.1f}s {100 * sec / max(total, 1):5.1f}%  n={n:3d}  avg={sec / n:5.1f}s")
print(f"slowest {top}:")
for a, b, k, lab in sorted(steps, key=lambda x: x[0] - x[1])[:top]:
    print(f"  {b - a:6.1f}s @{a - t0:6.0f}  {k:15s} {lab}")
