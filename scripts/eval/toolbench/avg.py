"""Average time per tool from axon traces.

Usage: python scripts/eval/toolbench/avg.py TRACE.jsonl [...]
A tool's time runs from its call (first event naming its id) to its result.
"""
import json
import sys
from collections import defaultdict
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from observe import ts  # noqa: E402  (7-digit fractions)

start, took = {}, defaultdict(list)
for path in sys.argv[1:]:
    for line in open(path, encoding="utf-8"):
        if '"tool"' not in line:
            continue
        e = json.loads(line)
        tool = e.get("tool") or {}
        tid, name = tool.get("id"), tool.get("name", "")
        if not tid:
            continue
        t = ts(e["time"])
        start.setdefault(tid, t)
        if e.get("kind") == "tool_result":
            took[name].append(t - start[tid])

print(f"{'tool':28} {'n':>3} {'avg s':>8} {'max s':>8}")
for name, ds in sorted(took.items(), key=lambda kv: -sum(kv[1]) / len(kv[1])):
    print(f"{name:28} {len(ds):3d} {sum(ds) / len(ds):8.2f} {max(ds):8.2f}")
