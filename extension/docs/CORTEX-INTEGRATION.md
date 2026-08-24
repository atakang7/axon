# Cortex Integration

The complete source-verified capability and product specification is in
[CORTEX-PRODUCT-SPEC.md](./CORTEX-PRODUCT-SPEC.md).

Cortex is the runtime. Axon owns sessions, tools, pruning, undo, and model
state. The extension is a VS Code renderer and launcher.

The boundary is deterministic:

- stdin: none
- command: `cortex -prompt <prompt>`
- stdout: assistant text
- stderr: runtime text and trace path
- trace: structured JSONL events

The extension does not upload editor files or selected text. Cortex can read
the repository with its own tools. The extension sends exactly what the user
typed unless the input is a local UI command.

Current subprocess-mode UI commands:

- `/help`
- `/new`
- `/pwd`
- `/session`
- `/trace`
- `/config`
- `/tui`
- `/undo`, `/cd`, `/model`, `/pruner`, `/switch` open the real TUI

Session paths are whatever Axon emits in `session_start` / `session_end`.
Selecting a saved session loads its messages directly from the canonical Axon
session JSON and pins future turns with `AXON_SESSION_PATH`.

Subprocess mode is intentionally transitional. Full command fidelity requires
the machine-readable Cortex bridge defined in the product specification.
