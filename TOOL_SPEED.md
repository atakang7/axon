# Tool speed: how we find and cut wasted time

## Principles

1. **The user's time is the metric.** Every second an agent sits blocked is a cost. Wall time decides; token counts and code elegance don't.
2. **Measure before changing.** Real traces first (`~/AppData/Local/cortex/trace/*.jsonl`), not guesses. Every change ships with a before/after number.
3. **Raw numbers, sharp tables.** Count calls and seconds, then rank by share of total time. Interpret only after that.
4. **Find the root cause, not the symptom.** Ask why a call is slow, then classify the causes by reading the actual commands and outputs (e.g. timeouts → servers that never exit, hung tests, hung scripts).
5. **Enforce in the runtime, not the prompt.** A rule the model has to remember will be broken. Make the wrong use impossible or harmless (e.g. auto-background instead of "please use run_in_background").
6. **Hard to use wrongly.** Defaults are the fast path. Extra power is an explicit flag (`wait_seconds` up to 300).
7. **Every non-result return says what to do next.** When a wait ends without the goal, the tool tells the agent its next move.
8. **Delete what isn't used.** A tool nobody calls is cost with no benefit (explore: removed).
9. **Tests are sized to the change.** A check for a 2 s → 0.2 s fix finishes in about 0.3 s. Never wait minutes on a seconds-scale question.
10. **Get an outside review on designs.** A fresh, unbiased model critiques the design before it's locked; keep what survives.

## Method

```
traces → per-tool time share → biggest tool → per-command buckets
      → read the slow ones → root causes → runtime fix → replay traces with the fix → release
```

## Proof: the numbers

### Bash profile (last 400 traces, before the changes)

| Metric | Value |
|---|---|
| Calls | 2,917 |
| p50 / p90 / p99 | 0.99 s / 7.83 s / 120.02 s |
| Total bash time | 17,126 s |
| Calls <0.5 s / <2 s / <10 s / ≥10 s | 99 / 2,018 / 561 / 239 |

| Waste | Calls | Seconds | % of bash time |
|---|---|---|---|
| Hit the timeout | 35 | 5,126 | 30 |
| Contains sleep/wait | 134 | 2,970 | 17 |
| Full `go vet/test/build ./...` | 110 | 2,031 | 12 |

| Why it timed out | Calls |
|---|---|
| Server/app that never exits | 12 |
| Agent's own script hung or long | 6 |
| Test run never exited (open handles) | 6 |
| Really long work | 5 |
| `netstat \| grep` hung | 1 |
| Miscounted | 4 |

### Fixes shipped

| Fix | Before | After | Release |
|---|---|---|---|
| Bash on Windows without a login shell | 384 ms startup per call | 56 ms | v2.17.8 |
| explore tool removed (unused) | 943 lines | 0 | v2.17.7 |
| Commands move to the background after 10 s | longest block 600 s | 10 s | v2.17.9 |
| Same, replayed over 2,916 calls | 17,126 s blocked | 6,824 s at most | v2.17.9 |
| Same, calls over 10 s | 239 calls, 12,692 s | 239 calls, 2,390 s | v2.17.9 |

## TODO: next (we are here)

- [ ] **Runtime-owned verification.** After every edit, the runtime runs the narrowest check for the changed files (package `go vet/test`, `tsc` for the touched workspace) in the background, cached by file hash, and the result arrives with the agent's next tool return. Targets the sleep (17%), `./...` (12%) and npm (13%) rows. Build it on the existing `afterWrite` hook. Prior art: Aider `--auto-test`, Cursor's language-server feedback loop.
- [ ] Measure how much of the sleep row the 10 s background move already removed.
- [ ] Re-profile the other tools (edit, write_file, read_file) with the same method.
