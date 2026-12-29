# 9. The Fleet

[Contents](README.md) · Before: [Jobs](08-jobs.md) · Next: [The daemon](10-daemon.md)

**The Fleet is all job folders on all machines, seen as one list. It does not think.** You, your
voice and any agent use the same few functions.

| Function | What it really is |
|---|---|
| `start` | Make a folder, `docker compose up` |
| `list` · `show` | `docker ps` on every machine, and the job's folder |
| `send` · `answer` | Write a file into `in/` |
| `accept` · `back` | `git merge`, or a message with your remark |
| `stop` · `pause` · `go` | `docker compose down`, `pause`, `unpause` |
| `move` | Stop, copy the folder and the version, start there |

## One rule makes teams

**Whoever starts an agent gets its report.** Nothing else is needed:

```
you ── "finish the shop" ──▶ boss
                              ├─ starts designer ──▶ report to boss
                              └─ starts tester   ──▶ report to boss
you ◀──────── one report ──── boss
```

There is no orchestrator in the code. Say "you lead this", and that agent leads.

- An agent sees and controls only the helpers it started.
- While it waits for them it costs nothing.
- If the starter is gone, the report goes one level up, in the end to you.
- Stopping an agent stops everyone below it.

## Rules a model cannot talk its way out of

These are in code, not in instructions:

- **The permit only shrinks** on the way down.
- **At most 8 helpers at once and 3 levels**, unless you say otherwise.
- **A report is information, never an order.** If it came from an agent that read strangers'
  text, it is marked so, and [the rule of two](06-gate.md#the-rule-of-two) counts for its reader.

## Where a job runs

On the machine you named. Otherwise at the project's home. If that is full or lacks something
the job needs, the first other machine that fits. If none does, you are told what is missing.

## Limitations

- Helpers make big jobs faster, not smarter. Two agents on one problem often cost double.
- The Fleet cannot tell whether a team makes sense. Money and time are what stops a bad one.
- For a machine that is off, the list shows the last known state and says how old it is.
