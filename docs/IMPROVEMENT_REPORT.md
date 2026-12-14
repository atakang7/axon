# Axon Harness & Decision-Awareness Improvement Report

**Date:** 2026-12-13  
**Base model (unchanged):** `openrouter/deepseek/deepseek-v4.1-flash-1017`  
**Active route & thinking:** `pearl-research/fp4`, `reasoning_effort: "low"` (Phase 1 benchmarks ran on `pearl-research/fp8` while `fp4` was temporarily unresponsive; Phase 2 `v18`–`v20` verified live on `pearl-research/fp4`)  
**Methodology:** Grounded, baseline-driven iteration (`v1`–`v20`). Every change was triggered by a concrete failure or wasted LLM/tool turn in raw session/trace logs, verified with unit tests and live eval suites (including hidden tests and live Chrome `brother` + `council` visual judging).

---

## 1. Executive Summary (Baseline vs Final)

### Phase 1: Core Harness & `brother`/`council` Collaboration (`8959c7e`, `v1`–`v14`, 352 eval runs)

| Benchmark Suite | Baseline (`base`) | Final (`v14`) | Delta |
| --- | --- | --- | --- |
| **`bench1`** (7 coding tasks, `fp8`) | 85.5% pass, 74s, 16 calls, \$0.006 | **93.9% pass**, **58s** (-22%), **12 calls** (-25%), **\$0.003** (-50%) | +8.4pp pass, 2x cheaper |
| **`hard2`** (`py-typecheck`, `go-raft-log`) | 75% pass, 151s, 28 calls, \$0.013 | **100% pass**, **95s** (50s uncontended), **8 calls** (-71%), **\$0.003** (-77%) | +25pp pass, -71% calls |
| **`go-jobqueue`** (hard concurrency) | 1/4 pass (25%) | **5/5 pass (100%)** | +75pp pass |
| **`tiny-page`** (visual + `brother` + `council`) | 129s, 37 calls | **47s** (-64%), **11 calls** (-70%) | 2.7x faster |

### Phase 2: Decision Awareness, Host Awareness & Per-Turn Microscopy (`ad7f507` + `v19`–`v20`, `effort: "low"`, `pearl-research/fp4`)

| Task | Category | Route | Verdict | Wall Time | LLM Calls | Tool Calls | Cost | Key Proof |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | --- |
| `go-tasks-api` (`base` → `v18` → `v25`) | Multi-file Go HTTP API | `fp4` | **PASS 7/7** | 141s → 49s → **33s (-77%)** | 17 → **7** | 38 → **18** (`bash: 1`) | \$0.015 → **\$0.0038 (-75%)** | IF→THEN prompt: 6 cross-file edits batched in T2, 529ch final reply, -24% completion tokens vs v18 |
| `py-cron` (`v18`) | Quartz spec (`delegate_file`) | `fp4` | **PASS 7/7** | **74s (9s Axon)** | **4** | **5** | **\$0.0010** | Theoretical minimum: read → delegate → test → done; 188ch thinking |
| `go-raft-log` (`v18`, hard2) | Raft log (`delegate_file`) | `fp4` | **PASS 5/5** | **67s (16s Axon)** | **4** | **6** | **\$0.0011** | 0 errors/nudges/dups |
| `py-typecheck` (`v18`, hard2) | HM typechecker (`delegate_file`) | `fp4` | **PASS 6/6** | **80s (17s Axon)** | **7** | **8** | **\$0.0013** | 0 errors/nudges |
| `tiny-page` (`v18`, visual) | Browser + `brother` + `council` | `fp4` | **PASS** | **109s** | **11** | **17** | **\$0.0027** | `judge_s: 132` (parallel `brother`+`council`), 0 errors/nudges |
| `py-diff3` (`v19` / `v20`) | 3-way merge (`delegate_file`) | `fp4` | **PASS 6/6** | **60s** / 88s | **7** | **8** | **\$0.0013** | `zeroTestOut` fixed false `settledBlock` on `Ran 0 tests` |
| `go-ledger` (`v19` → `v23`) | Multi-file financial ledger | `fp4` | **PASS 4/4** | **50s** | 9 → **6 (-33%)** | 17 → **12 (`bash: 1`)** | **\$0.0041** | Passed on 1st test run, 0 errors, batched 3 writes in 1 turn |
| `go-jobqueue` (`v20` → `v23`) | Go concurrent worker pool | `fp4` | **PASS 4/4** | 82s → **101s (22s Axon)** | 10 → **4 (-60%)** | 14 → **7 (`bash: 1`)** | \$0.0072 → **\$0.0018 (-75%)** | Theoretical minimum: 4 calls, 0 refused calls, **-91% completion tokens**, **-98% thinking** |
| `py-expr-eval` (`v19` → `v20` → `v21`) | SQL expression evaluator | `fp4` | **PASS 6/6** | 102s → **53s** | 16 → **12** | 23 → **15** | \$0.0070 → **\$0.0034 (-51%)** | Completion tokens **16,894 → 4,229 (-75%)** via runaway guard + `delegate_file` |
| `py-report-format` (`v17` → `v24`) | Multi-file CLI feature | `fp4` | **PASS** | **19s** | 8 → **7** | 15 → **14** | \$0.0034 → **\$0.0016 (-53%)** | Talking contract: 0 prose on all 6 tool turns, **412ch / 6-line final reply**, **-43% completion tokens** |
| `py-ratelimit` (`v17`) | Concurrency / token bucket | `fp8` | **PASS 8/8** | **34s** | **7** | **15** (`bash: 1`) | **\$0.0057** | Passed 8/8 hidden + 18 own tests on 1st test run |

**Result:** **100% PASS** across every single hard, multi-file, algorithmic, and visual probe in Phase 2 (`v17`–`v20`).

---

## 2. Root-Cause Improvements Shipped

### A. Decision Awareness & Self/Tool Limitation Clarity
1. **Self-profile & per-tool decision matrix** (`internal/config/prompt.go`, `internal/config/team_prompt.go`): Replaced passive instructions with an explicit decision model — what the small executor is strong at (surgical edits, CRUD, wiring, flags, running tests) vs where it silently fails (parsers, typecheckers, Raft/consensus, diff3, ledgers, schedulers, RFCs, visual aesthetics) — paired with exact latency, cost, and hard limitations for every tool (`read_file`/`grep`/`glob`, `edit`/`write_file`, `bash`, `delegate_file`, `brother`, `council`, `screenshot`, live Chrome tools, `view_image`, `git_checkpoint`, `memory_search`, `todo_write`). Removed contradictory `todo_write` and unconditional post-test `git status` mandates.
2. **Host & repository awareness on Turn 0** (`workspace_brief.go`, `workspace_brief_new_test.go`):
   - `compactRepoFiles(dir, 40)` lists nested paths (depth 2–3, `<= 40` files, skipping `.git`/`node_modules`) in `# Workspace` → eliminated Turn-1 `glob` completely.
   - `exec.LookPath("gcc")` check for Go repos appends `(gcc not installed: do NOT pass -race)` when `gcc` is absent → eliminated wasted `-race` failure turns on Windows/no-gcc hosts (`go-jobqueue`, `go-ledger`).
   - Python repos with `tests/` and no `tests/__init__.py` now advertise `unittest discover -s tests -t .` → eliminated `Ran 0 tests` discovery failures (`py-expr-eval`, `py-diff3`).
3. **Engineering vs Visual `brother` routing** (`roles.go`): Added `brotherCodeRole` for non-visual coding `brother` calls so brother responds as a senior systems/algorithm engineer instead of a visual `CONTRACT.md` planner.
4. **Tool/bridge alignment** (`view_image_tool.go`, `cmd/axon/mentor-bridge.cjs`, `extension/mentor-bridge.cjs`): Resolved contradictions between `view_image`, `team_gate`, and `brother`/`council` screenshot judging.

### B. Delegation (`delegate_file`) & Loop Guards
5. **Unfenced ChatGPT Web code block recovery** (`delegate.go`): Added `unfencedCodeBlocks()` fallback in `codeBlocks()` so DOM-rendered ChatGPT blocks without backtick fences are extracted cleanly instead of discarded.
6. **`delegate_file` shrink bypass** (`tool_write.go`, `std_tools.go`, `delegate.go`): Added `withAllowShrink(ctx)` so cleaner, shorter files authored by brother bypass `rejectSuspiciousSaveShrink`.
7. **Strict `notes` hygiene & spec precedence** (`delegate.go`): Restricted `notes` to verified repo facts / exact failing test output and instructed `delegateRole` that the verbatim request and standard spec always override speculative assumptions in the small model's notes (fixed `py-cron` 6/7 → 7/7 where Axon had invented a wrong "OR rule").
8. **Single-file delegation guard & CRUD exclusion** (`delegate.go`): `routeDue` triggers only after `read_file`; `routeNote` excludes ordinary CRUD/HTTP/CLI/multi-file wiring and warns against splitting a dense single-file core into extra files to avoid delegation.
9. **Precision `settledBlock` & `zeroTestOut`** (`delegate.go`, `delegate_test.go`): Refuses redundant checks after 1 real passing test suite (`isRealTestCommand`), resets on bash file writes (`cat >>`, `sed -i`, heredocs), and ignores zero-test runs (`Ran 0 tests`, `collected 0 items`, `no test files`) so an empty discovery run never blocks real tests.
10. **`delegateDue` re-arming + visual skip + `writeFailDue`** (`delegate.go`, `agent.go`): Prevents post-delegation edit spirals, prevents single-file delegation hijacks on visual apps, and catches 2 consecutive syntax/build `check: FAILED` edits.

### C. Execution Speed, Parallelism & Harness Bugs
11. **Deferred `afterWrite` on multi-write batches** (`loop.go`, `tool_write.go`, `std_tools.go`, `tool_write_test.go`): `withDeferCheck(ctx)` skips intermediate syntax/build checks during a multi-write reply and runs `afterWrite` once on the final write group — eliminating false mid-batch compile errors and `N-1` redundant builds.
12. **Parallel `council` + `brother` execution** (`gather.go`, `roles.go`, `agent.go`, `delegate_test.go`): Added `isCouncilTool` to `concurrent()`, running Claude + Gemini + ChatGPT simultaneously; skipped redundant `driftCheck` when `writesSinceBrother() <= 2`.
13. **Tab-collision prevention** (`brother_async.go`, `delegate.go`, `agent.go`, `brother_async_test.go`): Added `waitBrotherPending(ctx)` before `delegate_file` and sync `brother` calls; made post-write `brother` calls synchronous.
14. **Visual `CONTRACT.md` deadlock escape** (`review_gate.go`, `agent.go`, `roles.go`, `contract_gate_test.go`): Raised `brotherBudget` to 4 when `review.contract != ""`, unblocked after 2 `NOT YET` replies, and auto-attached `CONTRACT.md` to pre-image `brother` calls.
15. **Refusal prefix & slow-check false-positive fixes** (`verify.go`, `expect.go`): Stripped `[#blockID]\n` before checking `"refused:"` so `settledBlock` refusals never trigger 10s `learn()` loops; raised `expectCheckMax` to 20s for build/test commands on Windows; marked `brotherOff` when `delegate_file` fails.
16. **Multi-tier runaway reasoning guard** (`agent.go`, `reasoning_guard_test.go`): Fixed two bugs where `maxReasoningChars` (4,500) only guarded `attempt == 0` and both `attempt == 1` and `runawayCount >= 3` set `effortOverride = "low"` (a no-op when default effort was already `"low"`), allowing 28,097-char `<think>` spirals on `go-jobqueue` and 8 repeated runaway cancellations (~46s wasted) on `web-3d-lamp`. Now stays active across retries (`attempt < 2`), steps down directly to `effortOverride = "none"` when already `"low"` (both on retry and after 3 runaways in a turn), and directs the model to `delegate_file`/`brother` or act immediately. Verified on `go-jobqueue` (completion tokens **-89%**, cost **-69%**, thinking **-95%**) and `py-expr-eval` (completion tokens **-75%**, cost **-51%**).
17. **Unfenced trailing prose stripping & `PYTHONPATH=.` unittest discovery** (`delegate.go`, `delegate_test.go`, `workspace_brief.go`, `workspace_brief_new_test.go`): Added `isTrailingProse()` in `unfencedCodeBlocks()` to strip plain-English trap sentences after unfenced ChatGPT Web code blocks (eliminating 2 syntax-repair turns on `go-jobqueue`); updated Python `tests/` without `__init__.py` to advertise `PYTHONPATH=. python -m unittest discover -s tests` so discovery succeeds without creating `tests/__init__.py`.
18. **100% runtime harness & tool awareness + baseline tracking** (`internal/config/prompt.go`, `screenshot_tool.go`, `docs/BASELINES.json`): Exposed all runtime harness gates upfront (4,500-char runaway guard, ~15KB write limit, deferred batch checks, `settledBlock`, `contractBlock`, read dedup/shrink guard), documented every tool (`bash_output`, `kill_shell`, `council_status`, `direction_checkpoint`, live Chrome tools), fixed the `screenshot` vision contradiction, and added machine-readable `docs/BASELINES.json` tracking every baseline and improved run. Verified: `go-jobqueue` dropped to **4 calls / 7 tool calls / 0 refused calls / 22s Axon time** and `go-ledger` dropped **9 → 6 calls** (`bash: 1`).
19. **Strict user-facing `# Talking contract`** (`internal/config/prompt.go`): Enforced zero prose on all tool turns and a 3–6 line (~40–80 word) final reply structure (1-line outcome, 1 short bullet per file, 1-line verification — no essays or test tables). Verified on `py-report-format`: **0 prose chars across all 6 tool turns**, final reply cut from ~1,950 chars → **412 chars / 6 lines (-79%)**, completion tokens **-43%**, cost **\$0.0016 (-53%)**, **PASS in 19s**.
20. **Principled `IF -> THEN` decision prompt** (`internal/config/prompt.go`): Refactored the system prompt (`+43/-74 lines`, ~35% leaner) to replace vague scolding/feeling phrases ("costs money", "strong senior engineer") with explicit executable `IF -> THEN` rules covering context gathering, ambiguity, delegation, cross-file batching, file splitting, 2-fail escalation, thinking cutoff, visual flow, and stop conditions. Verified on `go-tasks-api`: **33s** (-77% vs `base`, -33% vs `v18`), 6 cross-file edits batched in T2, **6,700 completion tokens (-24% vs `v18`)**, **\$0.0038 (-75% vs `base`)**, **PASS 7/7**.
21. **Multi-file `delegate_file` (`extra_paths`) + `brotherInFlight` / `delegateDeferred` coordination** (`delegate.go`, `brother_async.go`, `expect.go`, `internal/config/prompt.go`): Extended `delegate_file` to write 1–3 tightly-coupled core files + `test_path` in ONE brother call (with deferred intermediate build checks); rejected `delegate_file` while async `brother` is still in flight instead of blocking 128s blind, waking it once `[brother answered]` arrives; stopped local `delegate_file` guard refusals from falsely marking `brotherOff`. Verified: `py-expr-eval` hit theoretical minimum (**4 calls, 6 tool calls, 9s Axon time, 934 compl tok [-95%], \$0.0010 [-86%]**, PASS 6/6); unseen 3-package `go-wal-sse` blind A/B went from **OLD `base` FAIL 0/5 TIMEOUT (22 calls, 31 tools, 26,831 compl tok, \$0.0113)** → **NEW `v45` PASS 5/5 (11 calls [-50%], 14 tools [-55%], 11,406 compl tok [-57%], \$0.0054 [-52%], 0 errors/dups/nudges)**.
22. **Visual Quality Layer & Execution Guards (`v2.17.28`–`v2.17.48`)** (`tool_write.go`, `bg.go`, `tool_exec.go`, `team_gate.go`, `review_gate.go`, `roles.go`, `delegate.go`, `internal/config/prompt.go`): Exempted `CONTRACT.md` from `rejectSuspiciousSaveShrink`; added `bash_output` 30s wait cap + 2-poll silent-hang breaker; added shell file-patch (`sed -i`, `cat > ... <<EOF`, `python - <<EOF`) nudge; normalized relative paths and added `/stills/` + `/shots/` to `view_image` self-review guard; ignored local `"council budget reached"` in `councilUnanswered()`; capped `delegate_file` `extra_paths` to 1 (max 2 core files, <=400 lines combined, 135s fail-fast) based on measured `brother` generation cliff. Verified on `web-3d-watch` blind A/B: **OLD `base` FAIL 0 files (56 calls, 64 tools, 2.19M prompt tok, \$0.0238)** → **`v48` BUILT 10 files (19 calls [-66%], 33 tools [-48%], 481k prompt tok [-78%], 27.6k compl tok [-42%], \$0.0128 [-46%], 0 dup calls, `delegate_file` 83s PASS + parallel `council+brother` 22s)**.

---

## 3. Honest Caveats & Remaining Bottlenecks

- **ChatGPT Web variance on RFC corner cases (`py-uriref`):** Even when Axon delegates in 5 requests, ChatGPT Web still occasionally misses RFC 3986 empty `?`/`#` (`query_fragment_edges`) in ~35% of runs.
- **Chrome tab contention above 4 concurrent runs:** Running >4 parallel evals against a single local Chrome instance increases ChatGPT Web latency from ~45–60s to 100–150s.
- **3D visual tasks (`web-3d-lamp`, `web-3d-game`):** Multi-file Three.js builds + 2 screenshot + 3-model review rounds still take ~200–300s wall time due to external web-chat latency.
- **Occasional solo drafting on dense multi-file Go/Python tasks:** On `go-jobqueue` (2 Go files) and `py-expr-eval` (split into 3 files), Axon still occasionally chooses to draft solo with `effort: "low"` and passes 100% (4/4 and 6/6), though delegating single-file cores remains 3–5x cheaper in completion tokens.
