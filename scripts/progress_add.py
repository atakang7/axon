"""Appends one measured run to docs/progress.json, checks it, commits and pushes it.

Every eval runner calls this at its end, so atakangul.com/everyone-needs-their-own-harness
updates by itself. Usage:
  progress_add.py --bin AXON_BIN --model M --task T --result R --wall S --cost C
                  [--score 6/10] [--steps N] [--tool-calls N] [--prompt-tokens N] [--change TEXT]
--change defaults to the subject of the commit the binary was built from.
"""
import argparse, datetime, json, os, re, subprocess, sys

here = os.path.dirname(os.path.abspath(__file__))
repo = os.path.dirname(here)
p = os.path.join(repo, "docs", "progress.json")

a = argparse.ArgumentParser()
for k in ("bin", "model", "task", "result", "score", "change"):
    a.add_argument("--" + k)
for k in ("wall", "cost"):
    a.add_argument("--" + k, type=float, required=True)
for k in ("steps", "tool-calls", "prompt-tokens"):
    a.add_argument("--" + k, type=int)
o = a.parse_args()

out = subprocess.run([o.bin or "axon", "--version"], capture_output=True, text=True).stdout
m = re.search(r"(v\d+\.\d+\.\d+) \((\w+)", out)
if not m:
    sys.exit("progress_add: cannot read the version from " + repr(out))
version, commit = m.groups()
change = o.change or subprocess.run(["git", "-C", repo, "log", "-1", "--format=%s", commit],
                                    capture_output=True, text=True).stdout.strip()

subprocess.run(["git", "-C", repo, "pull", "-q", "--rebase", "--autostash"], check=False)
d = json.load(open(p, encoding="utf-8"))
d["runs"].append({
    "date": datetime.date.today().isoformat(), "version": version,
    "model": (o.model or "").split("/")[-1], "task": o.task, "result": o.result,
    "score": o.score, "wall_s": round(o.wall), "steps": o.steps, "tool_calls": o.tool_calls,
    "prompt_tokens": o.prompt_tokens, "cost_usd": round(o.cost, 4), "change": change,
})
json.dump(d, open(p, "w", encoding="utf-8"), indent=2)
open(p, "a").write("\n")
if subprocess.run([sys.executable, os.path.join(here, "progress_check.py"), p]).returncode:
    sys.exit("progress_add: entry rejected, not committed")
subprocess.run(["git", "-C", repo, "commit", "-q", "-m", f"progress: {o.task} {version} {o.result} {o.score or ''}".strip(), "--", "docs/progress.json"], check=True)
subprocess.run(["git", "-C", repo, "push", "-q"], check=False)
print(f"progress: logged {o.task} {version}")
