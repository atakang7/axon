"""Rejects docs/progress.json unless every run is a complete, real measurement.

atakangul.com/everyone-needs-their-own-harness renders this file as is, so a
run with no version, no change or no numbers would show up as noise there.
"""
import json, re, sys

REQ = ("date", "version", "model", "task", "result", "wall_s", "cost_usd", "change")
p = sys.argv[1] if len(sys.argv) > 1 else "docs/progress.json"
d = json.load(open(p, encoding="utf-8"))
bad = []
if d.get("schema") != "axon-progress/1":
    bad.append("schema must be axon-progress/1")
last = {}
for i, r in enumerate(d.get("runs", [])):
    tag = f"run {i} ({r.get('task')} {r.get('version')})"
    for k in REQ:
        if r.get(k) in (None, ""):
            bad.append(f"{tag}: {k} missing")
    if r.get("version") and not re.fullmatch(r"v\d+\.\d+\.\d+", r["version"]):
        bad.append(f"{tag}: version must look like v2.17.171")
    if not re.fullmatch(r"\d{4}-\d{2}-\d{2}", str(r.get("date", ""))):
        bad.append(f"{tag}: date must be YYYY-MM-DD")
    if r.get("result") not in ("PASS", "FAIL", "BUILT", "PARTIAL", "TIMEOUT"):
        bad.append(f"{tag}: result must be PASS|FAIL|BUILT|PARTIAL|TIMEOUT")
    v = tuple(map(int, re.findall(r"\d+", r.get("version") or "0.0.0")))
    if r.get("task") in last and v < last[r["task"]]:
        bad.append(f"{tag}: older than the run before it for this task")
    last[r.get("task")] = v
for i, x in enumerate(d.get("decisions", [])):
    for k in ("date", "version", "decision", "reason"):
        if not x.get(k):
            bad.append(f"decision {i}: {k} missing")
    if x.get("reason", "").count(". ") > 0:
        bad.append(f"decision {i}: reason must be one sentence")
if not d.get("decisions"):
    bad.append("decisions: every major decision needs a dated, versioned entry with a one-sentence reason")
print("\n".join(bad) or f"ok: {len(d['runs'])} runs")
sys.exit(1 if bad else 0)
