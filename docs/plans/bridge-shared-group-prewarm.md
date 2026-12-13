# Bridge: one tab group, labelled tabs, prewarm, fast prompts

Request (2026-12-09): make brother and council faster and keep Chrome tidy.

Live code: `cmd/axon/mentor-bridge.cjs` (embedded in the binary; `extension/mentor-bridge.cjs` is a copy kept in sync)
and `chrome-extension/service-worker.js` (installed copy: `~/.config/cortex/chrome-extension`, reload with `reload_self`).

Baseline (toolbench, 2026-12-08): brother avg 4.79 s / max 47.84 s, council avg 23.82 s / max 128.70 s.

## Shared: a per-agent id

Today the session tag is `sha1(CORTEX_SESSION_KEY)`, and the key is the cwd, so two axon agents in one folder share
a tag. `newAgent` (cmd/axon/main.go) makes a random id per agent and passes it as `CORTEX_AGENT_ID` to both bridge
processes (browser and mentor). The bridge uses `SESSION_TAG = CORTEX_AGENT_ID || sha1(key)`. Brother's saved thread
stays keyed on the cwd, so a workspace keeps its brother chat across runs.

## 1. One tab group for every axon session

Now: each session makes 2–3 groups (`Cortex · Council <tag>`, `Cortex · Brother <tag>`, `Cortex · <folder>`).

Plan:
- Extension: `putTabInGroup` always puts the tab in one Chrome group, key `cortex-axon`, title `Cortex · Axon`.
  The `groupKey` callers pass stays the tab's *owner* key (`mem.ownedTabs[id].groupKey`), so `trimTabs`,
  `listGroupTabs`, `resolveTargetTab`, `release_tabs` and the cross-session access check keep working per session.
- `mentor_ensure_tab` reuses only tabs of its own owner key. Today it also grabs (and closes duplicates of) any
  owned tab on the same host, which in one shared group means stealing another session's ChatGPT tab.
- Group title still starts with `Cortex`, so `safeRemove`, `syncCortexGroupMembership` and focus guards need no change.
- Risk: old per-session groups linger. They still start with `Cortex` and keep working; new tabs go to the shared group.

## 2. Each tab labelled with its session id

Chrome has no per-tab name, only the page title. Plan:
- The bridge sends `tabLabel` (`<tag>·brother`, `<tag>·council`, `<tag>·surf`) with `mentor_ensure_tab` and
  every browser command; the extension stores it on `ownedTabs[id].label`. Tabs opened by an owned tab inherit it.
- After a tab loads (`tabs.onUpdated` complete) and when it is grouped, the extension injects a small script that
  prefixes `document.title` with `[label] ` and keeps it there with a MutationObserver (SPAs rewrite the title).
- Pages that refuse scripts (chrome://) are skipped silently.

## 3. Each agent prewarms its brother and council

Now: brother's first call opens/navigates the tab, waits for the composer and locks the model tier; council opens
three tabs per ask and closes them after, so every ask pays the full cold start.

Plan:
- When the mentor bridge starts (stdio mode, `CORTEX_PREWARM` not `0`), it warms in the background:
  brother's ChatGPT tab (its saved thread, or a new chat) and council's ChatGPT, Claude and Gemini tabs at their
  new-chat page. Warm = tab open, composer mounted, tier locked. The promise is kept per site.
- `prepareAndInjectJudge` first awaits that site's warm promise, so a call made during warm-up reuses it.
- Extension: `mentor_ensure_tab` with `newThread` skips the reload when the tab already sits on the new-chat page
  (the unused `isAlreadyFreshHome` helper), and returns `navigated`. The bridge skips the tier check when the tab
  was locked before and did not navigate.
- Council after an answer: instead of closing its tabs, send them back to the new-chat page (CDP `Page.navigate`,
  no wait), so the next ask finds them warm. On bridge exit, close all of this agent's tabs (brother included:
  its thread is saved, and per-agent owners would otherwise leak tabs).

## 4. Prompting for speed

Plan:
- Brother: replace the long "know me" preamble's open-ended parts with a speed contract: answer right away without
  long deliberation, strongest take first, then only what backs it, prose under ~250 words
  (`CORTEX_BROTHER_MAX_WORDS`); when code is asked, only the code that matters, complete.
- Council: the default suffix becomes "answer right away, lead with your single strongest take, under ~150 words"
  (`CORTEX_COUNCIL_MAX_WORDS`) unless the prompt sets its own length.

## Bench and done-check

- Same harness before and after: `scripts/eval/toolbench/run.sh BIN brother council` (now pointed at
  `cmd/axon/mentor-bridge.cjs`), `avg.py` over the run traces.
- Done when: brother and council avg drop, one `Cortex · Axon` group in Chrome, tab titles carry `[tag·role]`,
  `go test ./...` and `node --check` pass. Results go in the section below.

## Results

Bench (toolbench, 10 rounds, deepseek-v4.1-flash), whole-call time:

| tool | before avg s | before max s | after avg s | after max s |
|---|---|---|---|---|
| brother | 19.60 | 195.87 | 37.20 | 207.30 |
| council | 26.76 | 178.42 | 30.56 | 211.05 |

No gain shown. Most calls return in 0.0 s (async/status); the 1-3 real
waits per run are 90-210 s of LLM thinking, which hides the seconds prewarm
saves. Next bench must time call start -> prompt injected, not -> answer.

Guardrails added after review:
- Brother's chat is keyed by the axon session (CORTEX_AGENT_ID), not the
  workspace; cwd is only the fallback when no agent id is set.
- A warm tab the user closes is detected within 1.5 s (`tabs_alive`) and
  reopened at once: brother at its own chat URL, council at a new chat. Asks
  in between wait on the reopen, never open a second tab. Measured: closed ->
  warm again in 5.7 s.
- A failed prewarm retries every 5 s.
- Not done: skipping the tier check when no navigation happened (it is cheap
  once the tier is already frontier).

## One shared brother tab (extension 1.23)

Replaces the one-brother-tab-per-axon design above for ChatGPT.

```
axon A ─┐                      ┌─ tab "[brother · unlocked]"
axon B ─┼─ hub ─ extension ────┤    lock, sidebar switch, send
axon C ─┘        (the lock)    └─ chat A | chat B | chat C
```

1. `brother_lock`: taken by someone else → retry every 2 s. A silent holder expires after 15 s.
2. `brother_step open`: click the axon's own chat in the sidebar, matched by chat id. Address load only if the sidebar fails.
3. `brother_step send`: refused unless the visible chat is the axon's. Returns the question's own id.
4. `brother_unlock`, then read the answer under that question id: every 2 s while the tab is still on the chat, else go back every 10 s.

- The lock lives in the extension, the one place every axon reaches. The tab title shows it.
- One chat per axon, saved in `brother-threads/<hash>.json` before the tab is let go.
- A question is resent only when it certainly did not go out.
- Code: `chrome-extension/brother-tab.js`, `askBrother` in `mentor-bridge.cjs`.
