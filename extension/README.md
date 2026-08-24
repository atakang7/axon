# Cortex for VS Code

Native-feeling VS Code surface for the global `cortex` CLI.

See `docs/CORTEX-PRODUCT-SPEC.md` for the source-verified Cortex/Axon
functionality inventory, target UI, integration protocol, production
priorities, and strongest use cases.

This extension does not invent its own agent model. It runs:

```sh
cortex -prompt "<what you typed>"
```

Then it streams stdout as Cortex's answer and tails Cortex's JSONL trace for
tool calls, pruner activity, token usage, session path, model, cwd, and errors.

## Current Shape

- One prompt box.
- Cortex slash-command help.
- Live tool cards from trace events.
- Model, pruner, turn, context, and token status.
- Open trace, session, config, or the real Cortex TUI.
- Saved Axon sessions are visible, selectable, and hydrated from their real
  message history.
- New chat pins a new Axon session path.

## Commands

- `Cortex: Focus`
- `Cortex: Ask`
- `Cortex: Stop`
- `Cortex: New Chat`
- `Cortex: Open Trace`
- `Cortex: Open Session`
- `Cortex: Open Config`
- `Cortex: Open TUI`
