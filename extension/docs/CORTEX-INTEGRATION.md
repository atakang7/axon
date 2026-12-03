# Cortex Integration

The complete source-verified capability and product specification is in
[CORTEX-PRODUCT-SPEC.md](./CORTEX-PRODUCT-SPEC.md).

Cortex is the runtime. Axon owns sessions, tools, checkpoints, undo and model
state. The extension is a VS Code renderer and launcher.

## Boundary

The extension starts `cortex --stdio` and speaks NDJSON over its stdin and
stdout (`cmd/cortex/editor_bridge.go`):

- requests: `step`, `cancel`, `get_state`, `reset`, `switch_session`,
  `change_cwd`, `undo`, `select_model`, `select_route`, `select_pruner`,
  `select_explorer`, `set_prune_mode`, `models`, `favorite`, `endpoints`
- replies: `ready`, `response` (with the bridge state), `event` (every axon
  event), `turn_complete`, `notice`
- stderr: runtime text and the trace path

The extension does not upload editor files or selected text. Cortex reads the
repository with its own tools. The extension sends exactly what the user typed
unless the input is a slash command.

## Controls

Every runtime control is in the view (media/webview.js):

- top bar: past conversations, Activity (the event ledger), new chat, controls
- composer: slash commands, working directory, model, context meter, dictation
- controls panel: Model (search, favourites, free filter, OpenRouter provider
  route), Context (checkpoint size, checkpoint model, explorer, live numbers),
  Session (details, undo, reset, session JSON, trace, event log), Workspace
  (working directory, configuration, TUI, restart and stop), Help

Selecting a saved session switches the runtime to it and renders its messages
from the canonical axon session JSON.
