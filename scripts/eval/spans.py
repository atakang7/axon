"""Reads an axon trace file as a list of events, in the order they happened.

Traces are spans (one finished step each, OpenTelemetry names). Files from
before that are such a list already. This tells what the eval scripts need;
internal/tracefile/read.go does the same for axon's own maps.
"""

import json
import re
from datetime import datetime


def ts(s):
    # Go writes nanoseconds; Python takes microseconds.
    s = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], s, count=1)
    return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()


def lines(path):
    """The events of a trace file, without its streaming lines."""
    spans = []
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            old = not line.startswith('{"trace_id"')
            if old and (len(line) > 1 << 20 or '"kind":"tool_arg_delta"' in line or '"kind":"wire_' in line):
                continue
            try:
                e = json.loads(line)
            except ValueError:  # cut off by a crash
                continue
            if old:
                yield e
            else:
                spans.append(e)
    yield from events(spans)


def text_of(messages):
    return "\n".join(p.get("content", "") for m in messages or [] for p in m.get("parts", []) if p.get("type") == "text")


def reasoning_of(messages):
    return "".join(p.get("content", "") for m in messages or [] for p in m.get("parts", []) if p.get("type") == "reasoning")


def events(spans):
    known = {s["span_id"] for s in spans}
    op = lambda s: s["attributes"].get("gen_ai.operation.name")
    top = lambda s: s.get("parent_span_id") not in known
    turns = {s["span_id"] for s in spans if op(s) == "invoke_agent" and top(s)}
    turns |= {s["parent_span_id"] for s in spans if op(s) != "invoke_agent" and top(s)}  # still going on, or cut off
    out = []

    def add(time, kind, **rest):
        out.append({"time": time, "kind": kind, **rest})

    spans.sort(key=lambda s: ts(s["start_time"]))
    if spans:
        r = spans[0]["resource"]
        add(spans[0]["start_time"], "run", run={"version": r.get("service.version"), "cwd": r.get("process.working_directory")})
    for s in spans:
        a, start, end = s["attributes"], s["start_time"], s["end_time"]
        mine = s.get("parent_span_id") in turns
        if s["span_id"] in turns:
            add(start, "turn_start")
            add(start, "user_input", text=text_of(a.get("gen_ai.input.messages")))
            for e in s.get("events") or []:
                add(e["time"], e["name"].removeprefix("axon."), **(e.get("attributes") or {}))
            add(end, "turn_end")
        elif op(s) == "chat":
            if mine and a.get("axon.role") == "main":
                add(start, "api_call")
                add(start, "reasoning", text=reasoning_of(a.get("gen_ai.output.messages")))
            if "gen_ai.usage.input_tokens" in a:
                add(end, "usage", usage={
                    "prompt_tokens": a["gen_ai.usage.input_tokens"],
                    "completion_tokens": a.get("gen_ai.usage.output_tokens", 0),
                    "cost": a.get("axon.cost", 0)})
        elif op(s) == "execute_tool" and mine:
            args = a.get("gen_ai.tool.call.arguments") or "{}"
            try:
                args = json.loads(args)
            except ValueError:
                pass
            tool = {"id": a.get("gen_ai.tool.call.id"), "name": a.get("gen_ai.tool.name", "")}
            add(start, "tool_call", tool={**tool, "args": args})
            add(end, "tool_error" if s.get("error") else "tool_result",
                tool={**tool, "result": a.get("gen_ai.tool.call.result", "")}, err=s.get("error"))
    out.sort(key=lambda e: ts(e["time"]))
    return out
