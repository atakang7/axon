# Cortex for VS Code

Native-feeling VS Code surface for the global `cortex` CLI.

See `docs/CORTEX-PRODUCT-SPEC.md` for the source-verified Cortex/Axon
functionality inventory, target UI, integration protocol, production
priorities, and strongest use cases.

See `docs/CORTEX-RUNTIME.md` for the end-to-end runtime data flow: how this
extension spawns `cortex -stdio`, parses its newline-delimited JSON protocol
(`ready`/`event`/`response`/`turn_complete`/`notice`), reconciles state via
`applyState`, journals events through the session-keyed `EventLedger`, and
drives the webview via the bidirectional `hydrate`/`sessionHistory`/`events`
bridge.

This extension does not invent its own agent model. It launches:

```sh
cortex -stdio
```

and sends each turn's prompt over stdin as a JSON command, streaming stdout
back as Cortex's answer while tailing its trace for tool calls, pruner
activity, token usage, session path, model, cwd, and errors.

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

## Update the installed extension

Windows (Node.js 22+):

```powershell
.\install.ps1
```

Linux/macOS:

```sh
./install.sh
```

The script installs development dependencies, runs syntax and unit checks,
builds a VSIX with Microsoft's `vsce`, installs it with `--force`, then compares
all installed runtime files against the source SHA-256 hashes. On Windows it
updates local VS Code and detected WSL VS Code servers by default. Use
`-Target local` or `-Target wsl -Distro Ubuntu` only when intentionally targeting
one environment. Nonstandard VS Code installations can use `-Code path/to/Code.exe`.

The script enables the repository's pre-push hook. If you edit the extension
without reinstalling it, a normal push fails with the update command. Local
receipts are ignored by Git. `pnpm run check:installed` checks every recorded
installation again. Reload open VS Code windows with **Developer: Reload Window**
to activate the new version; the installer does not restart editors with unsaved work.

Before shipping any change run `pnpm test` and `pnpm test:ui`; install browsers
for the UI tests once with `pnpm exec playwright install chromium`. See AGENTS.md.
