# Axon Development & Fine-Tuning Framework

How Axon (`axon` / `axon`) is continuously improved, audited, benchmarked, and shipped.

---

## 1. Core Loop — 2-Minute Maze-Gate Method

Fix Axon one gate at a time on **one hard, unseen task** using the fixed default runtime config (`openrouter/deepseek/deepseek-v4.1-flash-1214` via `pearl-research/fp4Vision`, `reasoning_effort: "low"`):

1. **Run a clean baseline** on an unseen, production-hard task (no warm-up, no manual hints).
2. **Audit every 2 minutes** across all 5 layers (live trace, `<think>` reasoning, tool calls, files, and actual rendered outputs).
3. **Cut or Continue:**
   - **All 5 layers green** → let the run continue to the next 2-minute gate.
   - **Any layer red** → **stop the run immediately** and root-cause the failure:
     - **Model's own limit** → leave it; do not change the harness for it.
     - **Harness weakness** → design a **generalized fix**; never overfit the harness to the task or the model.
4. **Ship Rapidly:** run targeted `go test`, commit, tag `v2.17.xx`, push `main`, rebuild and install `axon` + `axon`.
5. **Re-run clean A/B** on the same task to verify the fix moved the numbers and quality.
6. **Record Raw Numbers** in `docs/BASELINES.json` and `docs/IMPROVEMENT_REPORT.md`.
7. **Escalate:** once a task satisfies the quality bar cleanly, move to a **harder unseen task**.

---

## 2. The 5-Layer Audit Stack

Check every layer in order at each 2-minute gate:

| Layer | What to Audit | Primary Code Locations |
|---|---|---|
| **1. Prompts** | Executable `IF -> THEN` rules (zero metaphors or vague scolding), Talking Contract, model-agnostic capability/limitation awareness | `internal/config/prompt.go`, `roles.go` |
| **2. Tools** | Batching (`calls/reply`), zero duplicates/refusals, guard accuracy (`settledBlock`, `repeatGuard`, `teamBlock`, `shot.cjs`, shrink/hang breakers) | `delegate.go`, `team_gate.go`, `repeat.go`, `shot.cjs`, `tool_write.go`, `tool_exec.go` |
| **3. Reasoning** | `<think>` discipline, zero spirals, time awareness, accurate self-perception (knowing what it can solve solo vs. where it hits a quality cliff) | `agent.go`, `loop.go` |
| **4. Brother / Council** | Fast `CONTRACT.md` lock, zero-token async yield while `brother` runs, focused single-file `delegate_file` (within web-chat timeout limits), parallel side-by-side `council + brother` reviews | `brother_async.go`, `roles.go`, `delegate.go`, `gather.go` |
| **5. Quality & Discernment** | Inspect real outputs with your own eyes against a **concrete ground-truth ideal** (`reference.png`) — refuse sterile checklist renders, demand living-object craft | `roles.go`, `internal/config/prompt.go`, benchmark fixtures |

---

## 3. Benchmark Escalation Ladder

Never test only toy tasks; escalate difficulty so each tier exposes deeper bottlenecks:

1. **Tier 1 — Dense Backend / Algorithms (Blind A/B):** hidden test suites (`py-expr-eval`, `go-wal-sse`, `py-sql-mini`). Validates delegation routing, token/cost efficiency, and zero-error execution.
2. **Tier 2 — Open-Ended Interactive 3D:** multi-file Three.js + unit tests (`web-3d-watch`, `web-3d-solar-orrery`, `web-3d-slr-cutaway`). Validates visual contract locking, module splitting, and multi-round `council + brother` polish.
3. **Tier 3 — Ground-Truth Real-World Reference Matching:** match a photorealistic studio photo (`reference.png`) plus real interactive mechanics and unit tests (`web-3d-braun-et66`, `web-3d-op1-synth`, `web-3d-leica-m3`). Validates discernment, side-by-side critique, material/lighting craft, and hardware-accurate geometry.

---

## 4. Non-Negotiable Rules

- **Numbers over feelings:** every iteration must be justified by raw metrics — requests, tool calls, `calls/reply`, prompt/completion tokens, cache hit rate, `dup_calls`, `failed_calls`, wall time, cost (`$`), test pass rate, and visual fidelity.
- **Root-cause & generalize:** never patch for a specific task or filename; fix the underlying invariant so the gain transfers to unseen tasks.
- **Guards first, principles second:** enforce mechanical invariants in Go guards (`team_gate.go`, `delegate.go`, `repeat.go`, `loop.go`) and express behavioral rules as crisp `IF -> THEN` statements in prompts.
- **Keep the base model fixed:** do not swap models or raise reasoning effort to mask harness/prompt flaws; improve the harness and `brother`/`council` coordination so a fast, cheap executor hits frontier quality.
- **Inspect outputs directly:** a script that exited `0` or a screenshot tool call is not proof of quality — verify rendered frames and hidden tests directly.
- **Rapid release:** every verified fix ships immediately (`go test` → commit → tag → push → rebuild local binaries).
