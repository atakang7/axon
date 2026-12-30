# Axon Development & Fine-Tuning Framework

How Axon is continuously improved, audited, benchmarked, and shipped.

---

## 0. Main Lever

Axon runs an average coding model. The biggest gain comes from tuning the **guiding prompt** so it knows how to get the most out of its tools (batching, search, delegation, brother/council, screenshots, tests) to reach the highest-quality result. Most harness fixes should land there.

---

## 1. Core Loop â€” 2-Minute Maze-Gate Method

Fix Axon one gate at a time on **one hard, unseen task** using the fixed default runtime config (`openrouter/deepseek/deepseek-v4.1-flash-1214` via `pearl-research/fp4` (vision on), `reasoning_effort: "low"`):

1. **Run a clean baseline** on an unseen, production-hard task (no warm-up, no manual hints).
2. **Audit every 2 minutes** across all 5 layers (live trace, `<think>` reasoning, tool calls, files, and actual rendered outputs).
3. **Cut or Continue:**
   - **All 5 layers green** â†’ let the run continue to the next 2-minute gate.
   - **Any layer red** â†’ **stop the run immediately** and root-cause the failure:
     - **Model's own limit** â†’ leave it; do not change the harness for it.
     - **Harness weakness** â†’ design a **generalized fix**; never overfit the harness to the task or the model.
4. **Ship Rapidly:** run targeted `go test`, commit, tag `v2.17.xx`, push `main`. Axon installs new releases itself.
5. **Re-run clean A/B** on the same task to verify the fix moved the numbers and quality.
6. **Record Raw Numbers** in `docs/BASELINES.json` and `docs/IMPROVEMENT_REPORT.md`, and append one entry per measured run to `docs/progress.json` (schema `axon-progress/1`). atakangul.com/everyone-needs-their-own-harness renders it live, one row per release per task. Every entry carries:
   - `date` (YYYY-MM-DD), `version` (the exact released `axon --version` that ran), `model`, `task`;
   - `result` (PASS|FAIL|BUILT|PARTIAL|TIMEOUT), `score`, `wall_s`, `steps`, `tool_calls`, `prompt_tokens`, `cost_usd`, copied from the run's eval JSON;
   - `change`: the one thing this release changed, in a few words.
   A run stopped by hand is not a measurement: it is not logged. An unknown optional number is null, never a guess. Eval runners append it themselves through `scripts/progress_add.py` (version read from the binary, change from its commit), which commits and pushes. `scripts/progress_check.py` enforces this, and `ship.sh` refuses to ship when it fails.
7. **Log Every Major Decision** in `docs/progress.json` `decisions`: `date`, `version` (first release that carries it), `decision`, and a one-sentence public `reason`. The page lists them next to the runs.
7. **Escalate:** once a task satisfies the quality bar cleanly, move to a **harder unseen task**.

---

## 2. The 5-Layer Audit Stack

Check every layer in order at each 2-minute gate:

| Layer | What to Audit | Primary Code Locations |
|---|---|---|
| **1. Prompts** | Executable `IF -> THEN` rules (zero metaphors or vague scolding), Talking Contract, model-agnostic capability/limitation awareness | `internal/config/prompt.go`, `roles.go` |
| **2. Tools** | Batching (`calls/reply`), zero duplicates, zero refusals, zero failed calls | `delegate.go`, `tool_write.go`, `tool_exec.go` |
| **3. Reasoning** | `<think>` discipline, zero spirals, time awareness, accurate self-perception (knowing what it can solve solo vs. where it hits a quality cliff) | `agent.go`, `loop.go` |
| **4. Brother / Council** | **Brother is handed the task's ideal** (the concrete target the user set, e.g. `reference.png` and what "great" means) up front, so it knows what we are after. With that, brother does not micromanage steps; it stays out of the way while Axon is on track and comes down hard the moment Axon does something stupid or drifts from the ideal. Fast `CONTRACT.md` lock, zero-token async yield while `brother` runs, focused single-file `delegate_file` (within web-chat timeout limits), parallel side-by-side `council + brother` reviews | `brother_async.go`, `roles.go`, `delegate.go`, `gather.go` |
| **5. Quality & Discernment** | Inspect real outputs with your own eyes against a **concrete ground-truth ideal** (`reference.png`) â€” refuse sterile checklist renders, demand living-object craft | `roles.go`, `internal/config/prompt.go`, benchmark fixtures |

---

## 3. Benchmark Escalation Ladder

Never test only toy tasks; escalate difficulty so each tier exposes deeper bottlenecks:

1. **Tier 1 â€” Dense Backend / Algorithms (Blind A/B):** hidden test suites (`py-expr-eval`, `go-wal-sse`, `py-sql-mini`). Validates delegation routing, token/cost efficiency, and zero-error execution.
2. **Tier 2 â€” Open-Ended Interactive 3D:** multi-file Three.js + unit tests (`web-3d-watch`, `web-3d-solar-orrery`, `web-3d-slr-cutaway`). Validates visual contract locking, module splitting, and multi-round `council + brother` polish.
3. **Tier 3 â€” Ground-Truth Real-World Reference Matching:** match a photorealistic studio photo (`reference.png`) plus real interactive mechanics and unit tests (`web-3d-braun-et66`, `web-3d-op1-synth`, `web-3d-leica-m3`). Validates discernment, side-by-side critique, material/lighting craft, and hardware-accurate geometry.

---

## 4. Non-Negotiable Rules

- **Numbers over feelings:** every iteration must be justified by raw metrics â€” requests, tool calls, `calls/reply`, prompt/completion tokens, cache hit rate, `dup_calls`, `failed_calls`, wall time, cost (`$`), test pass rate, and visual fidelity.
- **Root-cause & generalize:** never patch for a specific task, filename, or model; fix the underlying harness weakness so the gain transfers to unseen tasks.
- **No new guards:** do not add blocking guards; they have caused more problems than they solved. Fix the harness design and the prompts (crisp `IF -> THEN` rules) instead.
- **Brother knows the ideal:** the task's ideal is handed to `brother` and `council` up front; they don't micromanage, they hit hard only when Axon does something stupid or drifts from it. A review without the ideal is invalid.
- **Keep the base model fixed:** do not swap models or raise reasoning effort to mask harness/prompt flaws; improve the harness and `brother`/`council` coordination so a fast, cheap executor hits frontier quality.
- **Inspect outputs directly:** a script that exited `0` or a screenshot tool call is not proof of quality â€” verify rendered frames and hidden tests directly.
- **Rapid release:** every verified fix ships immediately (`go test` â†’ commit â†’ tag â†’ push); Axon auto-installs it.
