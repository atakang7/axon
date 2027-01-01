"""Compares benchmark labels from bench.sh results: per task and overall.

    python compare.py results.jsonl [LABEL...]
"""
import collections, json, statistics, sys

rows = [json.loads(l) for l in open(sys.argv[1], encoding="utf-8") if l.strip()]

# Re-observe each run from its saved trace, so metrics added to observe.py
# later apply to old runs too.
import glob, os
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import observe
base = os.path.dirname(os.path.abspath(sys.argv[1]))
for r in rows:
    dirs = glob.glob(os.path.join(base, f'{r["task"]}-{r["label"]}-*'))
    tr = [os.path.join(d, "trace.jsonl") for d in dirs if os.path.exists(os.path.join(d, "trace.jsonl"))]
    if not tr and len(dirs) == 1 and os.path.exists(os.path.join(dirs[0], "transcript.txt")):
        for line in open(os.path.join(dirs[0], "transcript.txt"), encoding="utf-8", errors="replace"):
            if "axon: trace: " in line:
                p = line.split("axon: trace: ", 1)[1].strip()
                if os.path.exists(p):
                    tr = [p]
                break
    if len(tr) == 1:
        r["observe"] = observe.main(tr[0])
for r in rows:
    r["label"] = r["label"].rsplit("-", 1)[0] if r["label"].rsplit("-", 1)[-1].isdigit() else r["label"]
labels = sys.argv[2:] or sorted({r["label"] for r in rows})
by = collections.defaultdict(list)
for r in rows:
    by[(r["label"], r["task"])].append(r)

def agg(rs):
    # Times only from runs that were not suspended (machine slept, run hung).
    awake = [r for r in rs if not (r.get("observe") or {}).get("suspended")]
    timed = awake or rs
    o = [r.get("observe") or {} for r in timed]
    m = lambda f: statistics.mean(f(x) for x in o) if o else 0
    return {
        "n": len(rs), "pass": sum(r["verdict"].startswith("PASS") for r in rs),
        "secs": statistics.mean(r["seconds"] for r in timed),
        "calls": statistics.mean(r["tool_calls"] for r in rs),
        "cost": statistics.mean(r["cost"] for r in rs),
        "slow_s": m(lambda x: x.get("slow_tool_s", 0)), "dup": m(lambda x: x.get("dup_calls", 0)),
        "idle": m(lambda x: x.get("idle_checks", 0)), "loop": m(lambda x: x.get("loop_score", 0)),
        "judge": m(lambda x: x.get("judge_s", 0)), "answer": m(lambda x: x.get("answer_s", 0)),
        "nudge": m(lambda x: x.get("nudges", 0)), "fail": m(lambda x: x.get("failed_calls", 0)),
    }

fmt = "{:16} {:10} {:>6} {:>7} {:>6} {:>6} {:>6} {:>7} {:>6} {:>5} {:>5} {:>5} {:>5} {:>5}"
print(fmt.format("task", "label", "pass", "secs", "answer", "judgeS", "calls", "cost", "slowS", "dup", "idle", "loop", "nudge", "fail"))
tasks = sorted({t for _, t in by})
for t in tasks:
    for l in labels:
        rs = by.get((l, t))
        if not rs:
            continue
        a = agg(rs)
        print(fmt.format(t, l, f'{a["pass"]}/{a["n"]}', round(a["secs"]), round(a["answer"]), round(a["judge"]), round(a["calls"]), f'{a["cost"]:.3f}',
                         round(a["slow_s"]), round(a["dup"], 1), round(a["idle"], 1), round(a["loop"]), round(a["nudge"], 1), round(a["fail"], 1)))
print()
for l in labels:
    rs = [r for r in rows if r["label"] == l]
    if rs:
        a = agg(rs)
        print(fmt.format("ALL", l, f'{a["pass"]}/{a["n"]}', round(a["secs"]), round(a["answer"]), round(a["judge"]), round(a["calls"]), f'{a["cost"]:.3f}',
                         round(a["slow_s"]), round(a["dup"], 1), round(a["idle"], 1), round(a["loop"]), round(a["nudge"], 1), round(a["fail"], 1)))
susp = [f'{r["task"]}/{r["label"]}' for r in rows if (r.get("observe") or {}).get("suspended")]
if susp:
    print(f"\n{len(susp)} suspended run(s) left out of the times: " + ", ".join(susp))
