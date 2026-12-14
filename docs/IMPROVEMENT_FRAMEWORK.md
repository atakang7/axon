# Axon Autonomous Improvement Framework

A permanent, model-agnostic engineering protocol for continuously improving **Axon** (`github.com/atakang7/axon`) across prompts, tools, reasoning, Brother/Council orchestration, and visual/production quality — using raw numbers, strict 2-minute checkpoints, and zero task overfitting.

---

## 1. Ground Rules (Non-Negotiable)

1. **Hold the base model constant.** Always evaluate against the same base model, provider route, and reasoning effort (`openrouter/deepseek/deepseek-v4.1-flash-1017`, `pearl-research/fp4`, `reasoning_effort: "low"`). Never mask a regression by upgrading the base model.
2. **Numbers over feelings.** Every single run — pass, fail, or regression — must be recorded in `docs/BASELINES.json` and summarized in `docs/IMPROVEMENT_REPORT.md` with raw metrics (`verdict`, `tests`, `wall_s`, `calls`, `tool_calls`, `calls_per_reply`, `prompt_tokens`, `completion_tokens`, `cache_hit`, `cost_usd`, `tool_errors`, `dup_calls`, `loop_score`).
3. **Zero task overfitting.** Never patch a prompt or runtime guard for a specific object, filename, or benchmark. Every fix must be a **general root-cause principle** (`IF -> THEN` rule or structural runtime guard) that transfers to unseen tasks.
4. **Principles over scolding.** Prompts must state executable `IF -> THEN` rules ("IF ambiguous -> batch reads first"; "IF no reference image -> delegate predicting the concrete ideal to `brother`"), never vague emotional lecturing ("be careful", "cost matters").
5. **Visual truth requires your own eyes.** A script exiting `0` or `loaded: true` is NOT proof of visual quality. Always inspect every rendered pass (`Pass 1..N`) directly with image viewing before declaring a run good.
6. **Rapid production loop.** Follow Axon's rapid-development policy: `root-cause -> generalize -> unit test -> commit -> tag v2.17.xx -> push -> build & install -> retest`. Never accumulate unverified local diffs.
7. **Protect coding performance.** Periodically run a hard non-visual coding regression check (e.g., `go-wal-sse`) to verify visual/orchestration upgrades never degrade core coding speed, token efficiency, or pass rate.

---

## 2. The 5-Layer Audit Model

At every checkpoint, inspect **all 5 layers** systematically — root-cause the exact layer where quality or efficiency drops:

| Layer | Primary Files | What to Audit |
|---|---|---|
| **1. Prompts** | `internal/config/prompt.go`, `roles.go`, `delegate.go` | Principled `IF -> THEN` clarity, Talking Contract conciseness, Open Ears to Brother, Ideal-Prediction Delegation, zero conflicting rules or bloat. |
| **2. Tools & Guards** | `delegate.go`, `team_gate.go`, `tool_write.go`, `tool_exec.go`, `shot.cjs` | Tool batching (`calls_per_reply`), zero wasted turns, `delegate_file` slot reservation & `inFlight` lock, trailing-prose stripping, zero false deadlocks. |
| **3. Reasoning** | Live trace (`<think>`, tool sequence) | Self-perception & capability awareness (knows when to delegate vs draft solo), zero repeat/crop/edit spirals, zero idle sleeps, low `dup_calls` & `loop_score`. |
| **4. Brother / Council** | `roles.go`, `brother_async.go`, `loop.go`, `agent.go` | Two-Door framing (Turn-1 Plan/Ideal Lock vs Post-Build Anti-Anchoring Review), zero-token async yield while `brother` thinks, reliable image delivery (1 hero PNG on persistent `brother`; all viewports on fresh-tab `council`). |
| **5. Quality & Discernment** | Rendered PNGs (`Pass 1..N`) + `brother`/`council` critiques | Living-object craft vs sterile CG blockout: silhouette accuracy, material response (PBR grain/patina/reflections), physical lighting (no black chrome, no blown-out whites), grounded contact shadows, clean non-overlapping HUD. |

---

## 3. The Nonstop Autonomous Flow (2-Minute Checkpoint Loop)

```mermaid
flowchart TD
    A["1. Launch Unseen Hard Task (EVAL_TIMEOUT=420)"] --> B["2. Set 2-Minute Checkpoint Timer"]
    B --> C["3. Audit Trace + Repo Files across 5 Layers"]
    C --> D{"Any Red Flag?\n(spiral, hang, collision,\nprose leak, broken render)"}
    D -- "YES (Cut Early)" --> E["4a. Kill Task -> Root-Cause Exact Layer"]
    E --> F["4b. Design Generalized Fix (0 Overfitting)"]
    F --> G["4c. Add Unit Test + go test"]
    G --> H["4d. Commit + Tag v2.17.xx + Push + Build/Install"]
    H --> A
    D -- "NO (All Green)" --> I{"Task Finished?"}
    I -- "No" --> B
    I -- "Yes" --> J["5. Verify check.sh + Unit Tests + Inspect ALL Pass PNGs"]
    J --> K["6. Log Raw Metrics in BASELINES.json + IMPROVEMENT_REPORT.md"]
    K --> L{"Generalizable Flaw Found?"}
    L -- "Yes" --> E
    L -- "No (Quality Gate Met)" --> M["7. Escalate to Harder Unseen Domain / Object"]
    M --> A
```

### Exact Checkpoint Protocol
- **Minute 2:** Verify Turn-1 `brother` ideal/plan lock, zero idle time during async `brother`, solo drafting of pure math/state helpers + passing unit tests, and timely hero `delegate_file` launch (`< 2m`).
- **Minute 4:** Verify hero `delegate_file` completion (zero timeout, zero trailing-prose syntax errors), wiring of `index.html`/`style.css`/`main.js`, Pass-1 screenshot, and parallel `brother`+`council` review.
- **Minute 6 / Completion:** Verify Pass-2+ polish applied cleanly (batched edits or 2nd `delegate_file`), no visual regressions, final `check.sh` + `node --test` inside `repo/`, and inspect every pass PNG with your own eyes.
- **Always compare left-to-right:** After any fix, re-run the **exact same benchmark** (or a controlled A/B) and present a raw `Old -> New -> Delta` table before moving to a new domain.

---

## 4. Benchmark Progression Ladder

| Mode | Objective | Representative Tasks |
|---|---|---|
| **Mode 0 — Core Coding Guard** | Verify algorithmic accuracy, low calls, low cost, zero regressions. | `go-wal-sse`, `py-expr-eval`, `go-tasks-api`, `py-uriref` |
| **Mode 1 — Reference-Image Ideal** | Match a ground-truth studio photo (`reference.png`) via side-by-side `brother`+`council` discernment. | `web-3d-braun-et66`, `web-3d-op1-synth`, `web-3d-leica-m3`, `web-3d-la-pavoni` (Mode B) |
| **Mode 2 — Second Beast Mode (Zero-Reference Ideal Prediction)** | **No photo, no hexes, no dimensions.** Axon must recognize its own imagination ceiling, delegate predicting the concrete real-world ideal to `brother` on Turn 1, adopt it verbatim, and hit studio craft on Pass 1–2. | `web-3d-tube-amp` (Fender 5E3), `web-3d-valentine-typewriter` (Olivetti Valentine), `web-3d-tourbillon-clock`, `web-3d-brass-sextant`, `web-3d-antique-microscope` |

---

## 5. Major Architectural Invariants (Do Not Regress)

These invariants were discovered through live failures and verified by A/B runs:

1. **Unified Visual-Pipeline Ownership (`delegate.go`, `prompt.go`):** The delegated hero 3D module must own geometry + PBR materials + studio lighting/PMREM + camera presets together. Solo `main.js` owns only DOM/HUD/input/state wiring.
2. **Metre-Scale World Units + r155+ Physical Lighting (`delegate.go`):** Author 3D scenes at `~0.1–2.0 m` (so Three.js `PMREMGenerator.fromScene` default `far=100` never clips studio light panels into black chrome) with physically calibrated light intensities (`DirectionalLight` `1.5–4`, `SpotLight`/`PointLight` `2–25`, preventing blown-out white floors/plinths).
3. **Visual `delegate_file` Slot Preservation (`delegate.go`):** On visual/contract runs, refuse `delegate_file` when `test_path` is passed (pure unit-testable math/state helpers are written solo in ~15–30s), keeping both `delegate_file` slots open for the hero 3D module (Pass 1 build + Pass 2 polish).
4. **Single-Flight `delegate_file` Lock (`delegate.go`):** Enforce `atomic.Bool` `inFlight` guard so parallel `delegate_file` calls in one reply never collide on `brother`'s single ChatGPT Web tab.
5. **Zero Trailing-Prose Leakage (`delegate.go`):** Instruct `brother` to put brief traps notes *before* the code block (nothing after), and strip trailing English prose sentences (including semicolons and inline identifiers) in `isTrailingProse`.
6. **Persistent-Thread Single-PNG Upload Cap (`roles.go`):** Once `brother` has seen an image in its persistent ChatGPT Web thread (`brotherSawImage()`), send **at most 1 fresh desktop hero PNG** on Round 2+ so ChatGPT Web's multi-file uploader never drops new renders; `council` (fresh tabs) still receives all viewports.
7. **Two-Door Brother Routing (`roles.go`):** Pre-write images (e.g., Turn-1 `reference.png`) route to `brotherPlanRole`; post-build screenshots route to `brotherReviewRole`. Reference images never trigger `team_gate.go` self-review deadlocks.
8. **Zero-Token Async Brother Yield (`loop.go`, `brother_async.go`):** Visual/contract runs always wait cleanly for in-flight `brother` without burning LLM turns or bash sleeps.
9. **Runtime `shot.cjs` Eval Wrapper (`shot.cjs`):** Wrap `eval` expressions with `typeof __v === "function" ? await __v() : await __v` so arrow functions, async functions, IIFEs, and plain expressions all return values cleanly.
10. **Clean Test Output (`prompt.go`):** Never pipe test commands through `| grep` / `| head` / `| tail` or create throwaway probe test files.

---

## 6. Quick-Start Handoff Commands

```powershell
# 1. Run Go unit tests
cd C:\Users\atakan\projects\axon
go test ./...

# 2. Build & install local production binaries (replace v2.17.XX)
go build -ldflags "-X github.com/atakang7/axon/v2.Version=v2.17.XX" -o C:\Users\atakan\.local\bin\axon.exe ./cmd/axon
Copy-Item C:\Users\atakan\.local\bin\axon.exe C:\Users\atakan\.local\bin\cortex.exe -Force
C:\Users\atakan\.local\bin\axon.exe --version

# 3. Launch a blind visual benchmark (420s timeout)
& "C:\Program Files\Git\bin\bash.exe" -lc "EVAL_TIMEOUT=420 /c/Users/atakan/AppData/Local/Temp/axev/bench_blind_vis.sh /c/Users/atakan/.local/bin/axon.exe <label> /c/Users/atakan/AppData/Local/Temp/axev/<out-dir> <task-name>"

# 4. Verify build & unit tests inside the generated repo
cd <run-dir>\repo
& "C:\Program Files\Git\bin\bash.exe" -lc "/c/Users/atakan/AppData/Local/Temp/axev/blind-tasks/<task-name>/check.sh"
node --test

# 5. Live trace inspection (reads newest trace in C:\Users\atakan\AppData\Local\cortex\trace\*.jsonl)
python <scratch-dir>\live_trace.py
```

**History & Reports:**
- Raw benchmark history: `docs/BASELINES.json`
- Narrative & change log: `docs/IMPROVEMENT_REPORT.md`
- This framework: `docs/IMPROVEMENT_FRAMEWORK.md`
