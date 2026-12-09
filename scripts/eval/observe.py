"""Judges how one run spent its time, from its trace.

    python observe.py TRACE.jsonl            -> one JSON object

Counts what the harness expects never to happen, so a change that removes a
waste shows up as a smaller number here, next to pass/fail:

- slow_tools: tool calls over 5 s that are not themselves thinking (council,
  brother, subagents). A plain tool should answer in seconds.
- dup_calls: a tool call identical (name and arguments) to an earlier one.
- idle_checks: a test/build/check command run again with no edit since the
  last run of it: verification that cannot learn anything new.
- loop_score: the longest run of steps without any edit, after the first edit.
"""

import json
import re
import sys
from datetime import datetime

THINKING = re.compile(r"council|brother|mentor|judge|task|explore|ask_|subagent", re.I)
EDIT = re.compile(r"^(write|edit|multi_edit|apply_patch|replace|create_file|str_replace)", re.I)
CHECK = re.compile(r"\b(go (test|build|vet|run)|pytest|unittest|npm (test|run)|node |python[0-9]? |make\b|cargo (test|build)|curl )")


def ts(s):
    # Go writes nanoseconds; Python takes microseconds.
    s = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], s, count=1)
    return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()


def main(path):
    calls = {}
    order = []
    out = {"api_calls": 0, "usage": 0, "tool_errors": 0, "nudges": 0, "turns": 0,
           "edits": 0, "tool_calls": 0, "slow_tools": [], "dup_calls": 0,
           "idle_checks": 0, "loop_score": 0, "prompt_tokens": 0, "completion_tokens": 0}
    seen = set()
    last_check = {}
    edits_since = 0
    steps_since_edit = 0
    first = last = answer = None
    gap = 0.0
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            if len(line) > 1 << 20 or '"kind":"tool_arg_delta"' in line or '"kind":"wire_' in line:
                continue
            try:
                e = json.loads(line)
            except ValueError:
                continue
            t = ts(e["time"])
            if last is not None:
                gap = max(gap, t - last)
            first = first or t
            last = t
            k = e.get("kind")
            if k == "turn_end" and answer is None:
                answer = t
            if k == "api_call":
                out["api_calls"] += 1
            elif k == "usage":
                out["usage"] += 1
                u = e.get("usage") or {}
                out["prompt_tokens"] += u.get("prompt_tokens", 0)
                out["completion_tokens"] += u.get("completion_tokens", 0)
            elif k == "tool_error":
                out["tool_errors"] += 1
            elif k == "turn_start":
                out["turns"] += 1
            elif k == "info" and "nudging" in (e.get("text") or ""):
                out["nudges"] += 1
            elif k == "tool_call":
                tool = e.get("tool") or {}
                name, args = tool.get("name", ""), tool.get("args")
                out["tool_calls"] += 1
                calls[tool.get("id")] = (name, t, args)
                key = name + json.dumps(args, sort_keys=True)
                if key in seen:
                    out["dup_calls"] += 1
                seen.add(key)
                if EDIT.match(name):
                    out["edits"] += 1
                    edits_since += 1
                    steps_since_edit = 0
                else:
                    if out["edits"]:
                        steps_since_edit += 1
                        out["loop_score"] = max(out["loop_score"], steps_since_edit)
                cmd = (args or {}).get("command", "") if isinstance(args, dict) else ""
                if name == "bash" and CHECK.search(cmd):
                    c = re.sub(r"\s+", " ", cmd.strip())
                    if c in last_check and last_check[c] == out["edits"]:
                        out["idle_checks"] += 1
                    last_check[c] = out["edits"]
            elif k == "tool_result":
                tool = e.get("tool") or {}
                c = calls.pop(tool.get("id"), None)
                if c and THINKING.search(c[0]):
                    out["judge_s"] = out.get("judge_s", 0) + round(t - c[1])
                if c and t - c[1] > 5 and not THINKING.search(c[0]):
                    label = c[0]
                    if isinstance(c[2], dict):
                        label += ": " + str(c[2].get("command") or c[2].get("path") or c[2].get("url") or "")[:80]
                    out["slow_tools"].append([round(t - c[1], 1), label])
    # A trace silent for 10+ minutes means the machine slept or the run hung:
    # its times are not comparable with other runs.
    out["max_gap_s"] = round(gap)
    out["suspended"] = gap > 600
    out["failed_calls"] = max(0, out["api_calls"] - out["usage"])
    out["wall_s"] = round((last or 0) - (first or 0))
    # answer_s: until the user had the answer (first turn end); the rest is
    # post-answer work such as memory learning.
    out["answer_s"] = round((answer or last or 0) - (first or 0))
    out["slow_tools"].sort(reverse=True)
    out["slow_tool_s"] = round(sum(s for s, _ in out["slow_tools"]))
    out["slow_tools"] = out["slow_tools"][:8]
    return out


if __name__ == "__main__":
    print(json.dumps(main(sys.argv[1])))
