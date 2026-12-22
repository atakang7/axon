# axon UI

The chat window for the `axon` coding agent: HTML, CSS and JS that render a
session, packaged as an editor extension (`axon-ui.vsix`).

It spawns `axon -stdio`, reads its newline-delimited JSON
(`ready`/`event`/`response`/`turn_complete`/`notice`), journals events in the
session-keyed `EventLedger`, and drives the view through
`hydrate`/`sessionHistory`/`events`.

The UI has no agent model of its own. It launches:

```sh
axon -stdio
```

and sends each turn's prompt over stdin as a JSON command, streaming stdout
back as Axon's answer while tailing its trace for tool calls, pruner
activity, token usage, session path, model, cwd, and errors.

## Current Shape

- One prompt box.
- Axon slash-command help.
- Live tool cards from trace events.
- Model, pruner, turn, context, and token status.
- Open trace, session, config, or the real Axon TUI.
- Saved Axon sessions are visible, selectable, and hydrated from their real
  message history.
- New chat pins a new Axon session path.

## Commands

- `Axon: Focus`
- `Axon: Ask`
- `Axon: Change This` (Alt+A): say what should change on the code you are at; the agent that made it gets it
- `Axon: Stop`
- `Axon: New Chat`
- `Axon: Open Trace`
- `Axon: Open Session`
- `Axon: Open Config`
- `Axon: Open TUI`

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
