# 9. Teams

[Contents](README.md) · Before: [The LAB](08-lab.md) · Next: [Memory and history](10-memory.md)

**Whoever starts an agent gets its report.** Nothing else is needed to build a team:

```
you ── "finish the shop" ──▶ boss
                              ├─ starts designer ──▶ report to boss
                              └─ starts tester   ──▶ report to boss
you ◀──────── one report ──── boss
```

There is no orchestrator in the code. Say "you lead this", and that agent leads. You, your voice and
every agent use the same few functions:

| Function | |
|---|---|
| `start` | A new job. Options: name, worker, project, machine, money, time |
| `list` · `show` | Who is there, what each is doing, its last lines, its cost |
| `send` · `answer` | A message to one |
| `accept` · `back` | Take a result, or send it back with a remark |
| `stop` | Stops it and everyone below it |

An agent sees and controls only the helpers it started. While it waits for them it costs nothing. If
the starter is gone, the report goes one level up, in the end to you.

## The permit

What a job may do is written in the book when it starts:

| Permit | If nobody says otherwise | Held by |
|---|---|---|
| Money for the whole order | $5 | OpenRouter |
| End time | 2 hours after the start, waiting included | The box itself, and the LAB |
| Memory, processor, processes | 4 GB, 2 cores, 500 | Docker |
| Project | This one, or none | The LAB |
| Web | No | [The gate](05-gate.md#reading-the-web) |
| Machines | The LAB | The LAB |
| Helpers | 8 at once, 3 levels deep, per order | The LAB |

**A helper's permit is never larger than its starter's.** This is code, not an instruction, and there
is one book, so there is no way around it by asking twice at the same moment.

When a job waits for you and its time runs out, it ends with a handover. You answer later, and it goes
on in a new box from there. So nothing waits for ever, and no answer comes too late.

## Reports are text, not orders

A report comes from an agent that may have been tricked. So:

- it is given to the starter marked as a helper's report
- on the dashboard it is shown as plain text
- it changes no permit, no memory and no version by itself

A tricked helper can still talk its boss into bad work. The boss has no more rights than you gave the
order, and [the check at the end](12-coder.md#proof) and your accept come after it.

## Active is not the same as useful

The list shows when a job last printed a line. After 15 silent minutes you are told. **But a line
proves only activity, not progress.** An agent that prints nonsense looks busy. What really stops it is
the end time and the empty key.

## Limitations

- Helpers make big jobs faster, not smarter. Two agents on one problem often cost double.
- The house cannot tell whether a team makes sense.
