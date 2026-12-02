# Cortex Runtime Data Flow

This document describes how the VS Code extension drives the `cortex` agent subprocess
and renders its output in the chat view. Read it alongside `extension-v2.js` and
`product.js`.

## 1. Extension entry

- `package.json` activates on `onView:cortex.chatView` / `onView:cortex.secondaryChatView`.
- `activate(context)` constructs a `CortexController`, a `CortexViewProvider`, and registers commands.
- The controller is the single owner of the child process and the event ledger.

## 2. Spawning the runtime

`controller.startRuntime(sessionPath)`:

1. Resolves the `cortex` executable via `resolveExecutable` (config `cortex.executablePath`,
   defaults to `cortex` on PATH).
2. Builds args from config + `["-stdio"]` — the CLI runs in stdio mode emitting a
   newline-delimited JSON protocol.
3. Spawns the child with `effectiveEnv(sessionPath)`, which sets:
   - `HOME` (or `SNAP_REAL_HOME` when running under Snap),
   - `AXON_DATA_DIR` (default `~/.local/share/agent`),
   - `AXON_SESSION_PATH` only when a session is explicitly configured.
4. Starts a 30s readiness timer; the child's `stdout`/`stderr` streams are wired to
   `consumeStdout` / `consumeStderr`.

## 3. The stdio protocol

The `cortex` process writes one JSON object per line. `consumeStdout` accumulates a
`stdoutCarry` buffer, splits on `\r?\n`, and dispatches each complete line via
`handleProtocol`. Recognized `message.type` values:

- `ready` — runtime is up. The payload includes `state` (session, provider, model,
  pruners, `busy`, `session_items`). The controller clears the readiness timer,
  marks itself ready, calls `ensureLedger()`, records a `runtime_ready` event, and
  calls `loadCanonicalHistory()` to seed the chat from the session file on disk.
- `event` — runtime emits an event object (tool use, agent turns, etc.). Forwarded
  to `handleRuntimeEvent`, which appends it to the `EventLedger` under the current
  session key (see §5).
- `response` — reply to a command the extension sent. Matches `message.id` to a pending
  entry, resolves/rejects it, and merges any returned `state` via `applyState`.
- `turn_complete` — the agent finished a turn (or was interrupted). Clears the turn
  timer, finalizes the active assistant message, records `turn_complete` /
  `turn_cancelled` / `turn_failed` in the ledger, reloads history, and calls
  `hydrate()` to push a fresh snapshot to the webview.
- `notice` — transient status text shown in the header.

`stderr` is tailed for `cortex: trace: <path>` lines; on match the controller stores the
trace path in `workspaceState` ("cortex.lastTracePath") and triggers a hydrate so the
UI can offer "Open trace".

## 4. State reconciliation

`applyState(state)` is the single funnel for runtime-sourced state:

- Updates `bridgeState`, derives `sessionPath`, and replaces `meta` fields
  (provider, model, pruners, `pruneMode`, `providers`, `sessionId`, `busy`).
- Sets `busy` from `state.busy` so UI guards (undo/cancel/new chat) take effect.
- Any of `ready`, `response`, `turn_complete` that carry `state` call this, so the
  extension and the runtime converge on the same session even across external
  `cortex` invocations.

## 5. Event log

`EventLedger` (`./event-ledger.js`) is an append-only, session-keyed journal:

- `ensureLedger()` opens/creates the ledger file under
  `${AXON_DATA_DIR}/events` (path may be overridable via config).
- `recordEvent({ kind, ... })` appends a row tagged with the current session path
  and a monotonic sequence.
- On `ready`, `loadCanonicalHistory` reads the on-disk session file via
  `readSessionHistory` and posts a `sessionHistory` message to the webview so the
  thread view can render prior turns without re-querying the runtime.
- Rows are periodically flushed (batched on `event` / `turn_complete`) and pushed
  to the webview as `events` batches for the event-list panel.

## 6. Webview bridge

`CortexViewProvider.resolveWebviewView` injects `webview.html` (built in
`extension-v2.js` via the `webviewHtml` template, which inlines `product.css`)
and installs a message dispatcher. The protocol is bidirectional:

- Extension → webview: `hydrate` (full snapshot: messages, busy, meta, ledger rows),
  `sessionHistory`, and `events` batches.
- Webview → extension: `ask`, `cancel`, `newChat`, `resetSession`, `undo`,
  `changeCwd`, `selectSession`, `selectModel`, `selectPruner`, `setPruneMode`,
  `command`, `openTrace`, `openEventLog`, `openSession`, `openConfig`,
  `openTerminal`, `stopRuntime`, `openToolPath`, `openDiff`, `restart`, `ready`.

`hydrate()` is the central re-render trigger: the controller calls it whenever
runtime state changes, and it posts `{ type: "hydrate", state: serialize() }`,
where `serialize()` packages `{ messages, busy, meta, events: ledger.rows }`.
`product.js` consumes these messages to reconcile its in-page model (nav, tabs,
thread, composer) — there is no separate diffing layer; each hydrate is a full
state push.

## 7. User-initiated turns

1. User submits a prompt → webview posts `{ type: "ask", prompt }`.
2. `controller.run(prompt)` writes a command JSON to the runtime's `stdin`,
   starts a turn timer, and sets `busy = true` (so concurrent UI actions are guarded).
3. Runtime streams `event`s (tool uses, partial output) which are appended to the
   ledger and forwarded to the webview incrementally.
4. Runtime emits `turn_complete` → ledger records the result, history reloads,
   and `hydrate()` refreshes the view.

This stdio-then-JSON-over-stdin/stdout contract means the extension never pokes at
runtime internals directly: it is purely a state reconciler between `cortex` on the
one side and VS Code + the webview on the other.
