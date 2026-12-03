# Cortex for VS Code: Complete Product Specification

Status: source-verified product specification

Scope: Cortex 2.9.x, backed by Axon v2

This document defines what Cortex does, which runtime owns each behavior, and how every useful capability should appear in the VS Code extension. It is intentionally based on the installed executable and source, not on assumptions borrowed from other coding agents.

## 1. Product principle

Cortex is a coding agent, not a generic chat panel.

The extension must preserve these truths:

- Cortex owns model selection, its coding-agent prompt, MCP declarations, commands, and the user-facing product behavior.
- Axon owns the model loop, providers, credentials, retries, tools, sessions, undo data, tasks, background shells, context pruning, and structured events.
- The repository and filesystem are real. Agent writes are immediately real edits.
- The Axon session file is the canonical conversation and state record. The extension must never keep a competing transcript.
- The trace is the canonical diagnostic record of what the main model and pruner actually saw.
- Unsupported concepts must not appear in the UI. Cortex has no attachment picker, image upload, arbitrary context selector, or per-message file attachment system.

The UI should feel like Codex because the interaction is similar, but every action must execute Cortex semantics.

## 2. Required integration architecture

### 2.1 Current subprocess integration

The current extension runs:

```text
cortex -prompt <text>
```

with `AXON_SESSION_PATH` set to the selected session. This correctly supports:

- non-interactive turns
- continuation of a selected Axon session
- stdout assistant text
- stderr runtime notices
- trace discovery
- cancellation by process signal
- session history loading from Axon JSON

It does not provide a complete interactive control plane. Slash commands such as `/undo`, `/cd`, `/model`, `/pruner`, `/switch`, and `/new` are TUI-local commands and are not accepted by `-prompt` as runtime controls.

### 2.2 Production bridge requirement

Full fidelity requires a machine-readable Cortex mode, preferably one of:

1. `cortex --stdio` using newline-delimited JSON requests and events.
2. A public Cortex Go package used by a small extension companion binary.
3. A local socket protocol owned by the Cortex process.

The preferred design is `cortex --stdio`. It keeps Cortex as the product owner, uses the existing Axon event stream, and avoids parsing terminal escape sequences.

Minimum protocol commands:

```text
initialize       cwd, config path, optional session path
step             user text
cancel           active turn
reset            Cortex /new semantics
undo             Cortex /undo semantics
change_cwd       Cortex /cd semantics
get_state        session, task, edits, models, pruner, processes
list_sessions
switch_session
list_models
select_model
select_pruner
list_mcp_tools
close
```

Minimum event stream:

```text
session_start    session identity, cwd, model, provider, pruner state
session_end
turn_start
user_input
api_call
reasoning_delta
assistant_delta
assistant_end
tool_arg_delta
tool_call
tool_result
tool_error
prune_start
prune_end
usage
info
error
turn_end
state_changed    session, edits, task, cwd, process state
```

The extension should not reimplement Axon's loop or mutate session JSON directly. All state-changing operations must go through Cortex/Axon.

## 3. Complete Cortex functionality inventory

### 3.1 Execution modes

#### Interactive mode

Invocation: `cortex`

- Runs an unbounded agent loop while a human is present.
- Streams assistant text and reasoning.
- Dispatches tools until the model answers or the user interrupts.
- Keeps terminal output in normal scrollback.
- Supports slash commands and model/session pickers.
- `Ctrl+C` or `Esc` cancels an active turn.
- Idle `Ctrl+C` clears input, then exits on the next press.
- `Ctrl+D` exits when idle and input is empty.
- `Ctrl+J` or `Alt+Enter` inserts a newline.
- Typing while a turn runs is allowed; sending is blocked until the turn ends.

#### Non-interactive mode

Invocation: `cortex -prompt "..."`

- Runs one user turn and exits.
- Writes only the final assistant answer to stdout.
- Writes tools, notices, trace path, and errors to stderr.
- Stops after at most 120 model iterations.
- `Ctrl+C` terminates the run.
- Can be combined with `-config <path>`.

#### Version mode

Invocation: `cortex -version`

- Prints version, commit, and build date.

#### Explicit configuration mode

Invocation: `cortex -config <path>`

- Uses only the named Cortex config plus environment overrides.
- Disables the normal user/project Cortex config cascade.

### 3.2 Slash commands

These are exact interactive Cortex commands:

| Command | Exact behavior | Required extension control |
| --- | --- | --- |
| `/new` | Calls `Agent.Reset()`. Kills background shells, resets the current session at the same path, rebuilds system/tool messages, and clears the transcript. | New chat action with confirmation when work is running. |
| `/undo` | Calls `Agent.Undo()`. Restores the last recorded file edit byte for byte and records the undo in model context. Repeatable. | Undo button with target path preview and remaining undo count. |
| `/cd <path>` | Changes and persists the Axon session working directory. | Clickable cwd in composer status; folder picker or path input. |
| `/pwd` | Shows the current session cwd. | Always-visible local-work context, with copy action. |
| `/session` | Shows turn count, message count, pending edit count, and session path. | Session details popover. |
| `/model` | Opens provider/model selection and persists the choice to user Cortex config. | Model picker in composer status. |
| `/pruner` | Opens pruner provider/model selection and persists it to user Cortex config. | Pruner picker in model menu or session settings. |
| `/switch` | Opens saved-session selection. | Chats view and keyboard-accessible session switcher. |
| `/help` | Lists commands. Aliases: `/h`, `/?`. | Clickable command palette shown after typing `/`. |
| `/quit` | Exits Cortex. Aliases: `/exit`, `/q`. | Close runtime action, not a normal chat command. |

The composer should autocomplete these commands, but toolbar actions should call protocol commands directly. The extension must not send `/undo` as an LLM prompt.

### 3.3 Built-in tools

Axon supplies seven built-in tools. Cortex receives them automatically.

#### `read`

- Reads a line slice from a file.
- Reads a complete file under the configured byte cap.
- Lists directory entries when the path is a directory.
- Uses one-based line offsets.
- Refuses binary files.
- Truncates exceptionally long individual lines.
- Full reads report an approximate token cost.

UI representation:

- compact activity row with path and line range
- expandable result with line numbers
- Open File action
- no manual Read button in the main UI

#### `write`

Modes:

- `replace_string`: replaces one exact unique occurrence
- `replace_lines`: replaces an inclusive line range
- `insert_at_line`: inserts before a one-based line
- `save`: writes complete contents, intended for new or mostly replaced files

Behavior:

- Writes are atomic through temporary file plus rename.
- Every write records the previous bytes for undo.
- A formatter runs after every write when one applies.
- Undo stores at most 8 MiB of prior content per edit.

UI representation:

- edited-file card grouped by assistant turn
- mode, file path, and changed-line summary
- Open Diff, Open File, Undo Last Edit, and Review Changes actions
- state must come from actual write events/session edits, not inferred only from Git

#### `search`

- Searches repository content with ripgrep.
- Supports the model's pattern/query and path scope.
- Is bounded by timeout, maximum matches, and output bytes.
- Reports truncation when limits are reached.

UI representation:

- query and scope in the collapsed row
- match count and truncation state
- expandable results with clickable file/line links

#### `exec`

- Runs deterministic foreground shell commands.
- Supports command, working directory, timeout, tail line count, and expected outcome.
- stdin is always `/dev/null`; interactive commands cannot be used.
- Uses process groups so cancellation kills descendants.
- Captures stdout and stderr together.
- Reports command, directory, expected outcome, exit code, timeout/cancel state, and clipped output.
- Long-running or uncertain commands must use background mode.

UI representation:

- terminal-style activity row
- running/succeeded/failed/cancelled status
- expected outcome and exit code
- expandable output with copy action
- Open in Terminal action for user follow-up, without pretending stdin can be attached to the agent call

#### `bash_output`

- Reads only new output since the previous poll for a background shell.
- Supports line and byte caps.
- Advances the log offset even when earlier bytes are dropped.
- Reports running or exited status.

UI representation:

- live process row keyed by `shell_id`
- incremental log viewer
- last-polled timestamp
- no duplicate output on later polls

#### `kill_shell`

- Stops a background process using SIGTERM, then SIGKILL after the configured grace period.
- Background shells are also killed when the agent resets or closes.

UI representation:

- Stop icon on each running process
- stopping, stopped, and forced-kill states
- process tray should disappear only after state is known, not immediately on click

#### `task`

Actions:

- `register`: stores a goal and ordered steps
- `advance`: marks the current step complete and selects the next
- `replan`: replaces the plan when it no longer fits

The task is persisted in the Axon session as goal, steps, completion flags, and current step.

UI representation:

- one quiet progress block above the active assistant work
- current step emphasized, completed steps checked
- collapsed after completion
- no user-editable fake checklist unless the bridge exposes a real task mutation command

### 3.4 Model loop and turn lifecycle

A normal turn is:

```text
user input
turn start
model request
streamed reasoning and/or answer text
zero or more tool calls
tool results returned to the model
additional model requests as needed
final assistant answer
usage
turn end
session save
```

Multiple tool calls may occur in one model response and are executed in order. A tool failure is fed back to the model as a result so the model can recover. Unknown tools also become model-visible results rather than crashing the process.

The extension must show one coherent assistant turn, not one chat bubble per internal model call.

### 3.5 Cancellation and queuing

- Cancellation must target the active turn context.
- An interrupted turn returns control without destroying the session.
- Remaining tools in an interrupted batch must not execute.
- User input can be composed while Cortex is busy.
- Enter must not submit a second concurrent turn.
- The draft must survive view hide/show and session list navigation.

### 3.6 Sessions

Axon session files contain:

- session ID
- start time
- working directory
- generated title
- all system, user, assistant, and tool messages
- undo edit records
- current task and step state
- next message/block ID
- turn count

Default behavior:

- A stable session filename is derived from the absolute cwd basename plus a hash.
- `AXON_SESSION_PATH` pins an explicit session file.
- `AXON_DATA_DIR` redirects all session and background-log state.
- Session files are saved with mode `0600`.
- A corrupt session is moved to a timestamped `.corrupt` backup rather than deleted.
- A first-turn title is generated by the main model, with deterministic truncation as fallback.

Required Chats view:

- list all sessions, newest first
- show title, project/cwd, last activity, turn count, and running state
- search titles and paths
- group by Today, Previous 7 Days, and Older
- select a session and load its canonical messages
- preserve parked-message indicators without hiding content from history
- provide Copy Session Path and Open Session JSON in an overflow menu
- clearly distinguish a reset session from a separate historical session file

### 3.7 Byte-for-byte undo

Undo is not an LLM instruction and not equivalent to Git revert.

- Each managed write records the path and exact pre-edit bytes.
- `/undo` pops the newest recorded edit and restores those bytes atomically.
- Repeated undo steps backward through managed writes.
- Undo state belongs to the selected Axon session.
- Undo must be disabled while a turn is running because Axon does not permit concurrent mutation.
- The UI should name the exact file that will be restored before confirmation.

### 3.8 Background processes

- Background commands return `shell_id` immediately.
- Logs are stored under the Axon data directory in a per-process directory.
- Shell IDs restart for each process registry.
- A new Cortex process does not adopt shells from an old process.
- Reset and close kill all shells.
- Polling is delta-based and should stay cheap.

Required process tray:

- shell ID
- command
- cwd
- running/exited status
- recent output
- Poll Output action
- Stop action
- Open Log action when a log path is available

### 3.9 Context: checkpoints and the explorer

Cheap models read; the deciding model decides. See axon's WORKING_CONTEXT.md.

- A checkpoint is the deciding model choosing what stays: keep a result whole, keep line ranges, or drop it with a one-line note. Dropped results stay in the session log and return with `recall`.
- The deciding model is the main model unless `pruner.model` names another one.
- A checkpoint is forced when the context reaches the trigger (`pruner.mode`: low 48K, moderate 32K, extreme 20K tokens); a kept working set raises the next trigger by `growth_tokens` until the next user message.
- If a checkpoint fails, rules fold finished work so no request exceeds the hard limit.
- With `explorer.model` set, the agent can call `explore`: a cheaper read-only model answers a question, and only facts whose quotes are found in the files reach the agent.
- Main, checkpoint and explorer calls are all written to the same trace.

Required UI:

- checkpoint size, checkpoint model (default: main model) and explorer (default: off)
- context meter against the checkpoint size
- one quiet `Checkpoint` activity with before/after tokens and ignored entries
- explore and checkpoint calls as tool rows with their question and selection

### 3.10 Providers and models

Axon speaks OpenAI-style streaming chat completions. Each configured provider has:

- name
- base URL
- API key reference
- explicit model list
- optional per-model route hint

Model request controls include:

- maximum output tokens
- whole-request timeout
- idle-between-chunks timeout
- reasoning effort
- exclude reasoning flag

Required model picker:

- provider groups from Axon settings
- only models actually declared for that provider
- current selection
- persistent selection through Cortex's existing save behavior
- pruner selection as a separate control
- no hard-coded provider or model list

### 3.11 Retry policy

Axon controls retries:

- maximum attempts includes the first request
- exponential backoff is capped
- configured HTTP statuses are retryable
- network errors and truncated streams are always retryable
- defaults: 10 attempts, 60-second cap, statuses 429/500/502/503/504

Required UI:

- `Retrying` inline runtime event
- attempt number and reason when available
- countdown only if emitted by the bridge
- no duplicate assistant turn

### 3.12 Configuration cascade

Cortex configuration resolves in this order:

1. user config: `~/.config/cortex/config.yaml`
2. project config: `<cwd>/cortex.yaml`
3. environment: `LLM_PROVIDER`, `LLM_MODEL`, `LLM_BASE_URL`, `LLM_API_KEY`

The cascade is field by field. Explicit `-config` disables the two-file cascade.

Cortex config fields:

- `name`
- `provider`
- `model`
- `system_prompt` as literal prose or a file path
- `pruner.provider`
- `pruner.model`
- `mcp_servers.<name>.command`
- `mcp_servers.<name>.args`
- `mcp_servers.<name>.env`

Axon configuration locations:

- settings: `AXON_CONFIG`, otherwise `~/.config/axon/axon.yaml`
- credentials: `AXON_ENV`, otherwise `~/.config/axon/.env`
- state: `AXON_DATA_DIR` or `session.data_dir`
- pinned session: `AXON_SESSION_PATH` or `session.path`

Axon settings sections:

- `providers`
- `session`
- `model`
- `retry`
- `tools.read`
- `tools.exec`
- `tools.bash_output`
- `tools.search`
- `pruner`

The extension settings screen should show resolved values and their source. Editing should open the owning YAML file, validate it, and require a new runtime for values loaded at startup.

### 3.13 Default Axon runtime limits

| Setting | Default |
| --- | --- |
| Model max tokens | 20,000 |
| Model request timeout | 30 minutes |
| Model idle timeout | 20 seconds |
| Retry attempts | 10 |
| Retry backoff cap | 60 seconds |
| Read slice lines | 200 |
| Full-read cap | 2 MiB |
| Foreground exec timeout | 30 seconds |
| Maximum exec timeout | 10 minutes |
| Exec captured output | 12,000 bytes |
| Exec default tail | 50 lines |
| Exec maximum tail | 500 lines |
| Process kill grace | 2 seconds |
| Background output poll | 32 KiB |
| Search timeout | 30 seconds |
| Search matches | 100 |
| Search output | 12,000 bytes |
| Checkpoint trigger | moderate: 32,000 tokens |
| Checkpoint growth allowance | 12,000 tokens |
| Checkpoint max tokens | 16,000 |
| Checkpoint timeout | 5 minutes |
| Explorer rounds | 16 |
| Explorer timeout | 10 minutes |

These are advanced operational controls. They belong in settings, not in the composer.

### 3.14 MCP servers

- Cortex starts configured MCP subprocesses at runtime startup.
- Axon discovers tools and merges them with built-ins.
- Multiple servers are supported.
- Name collisions are resolved with server prefixes.
- MCP environment values are literal strings; Cortex does not expand `$VAR` there.
- MCP servers run with the Cortex process's filesystem and network access.

Required UI:

- server name and command
- starting/ready/failed state
- discovered tool count and names
- restart-runtime requirement after configuration changes
- explicit security warning before adding a server
- no marketplace-like permissions fiction; show the real command and environment keys

### 3.15 Trace logging

Each run creates a private JSONL trace under the user cache directory. Trace failure never fails Cortex.

Trace records:

- run metadata
- session start/end
- turn start/end
- user input
- API calls
- streamed tool argument deltas
- tool calls, results, and errors
- prune start/end
- usage
- assistant completion
- runtime errors and notices
- exact main-model wire requests/replies
- exact pruner wire requests/replies

Required Trace inspector tabs:

- Timeline: concise event sequence
- Prompt: exact messages for a selected main/pruner call
- System: composed system prompt plus Axon tool catalog
- Tools: ordered calls with arguments and clipped results
- Usage: per-call and total provider-reported tokens
- Errors: runtime, tool, and wire failures

Trace UI must warn that prompts and tool results may contain source code or secrets.

### 3.16 Usage and status

Provider usage events report prompt and completion tokens per API call. The UI should show:

- current model
- current pruner
- cwd
- turn number
- last prompt tokens
- cumulative prompt and completion tokens
- active state: ready, calling model, using tool, pruning, retrying, cancelling, failed

Token counts are not cost estimates unless provider pricing data is independently available. Do not label them as money.

### 3.17 Errors and recovery

The UI must distinguish:

- missing Cortex executable
- missing Cortex model selection
- missing Axon config
- missing Axon credential file
- unknown provider or model
- malformed YAML with unknown field
- unresolved credential variable
- provider HTTP/network failure
- idle timeout and request timeout
- tool validation error
- tool execution failure
- session corruption with backup path
- trace disabled
- MCP startup/discovery failure
- interrupted turn
- extension bridge crash

Recovery actions should be contextual: Open Config, Open Credentials Location, Retry Turn, Switch Model, Open Trace, Open Output, or Restart Runtime.

## 4. Target VS Code information architecture

### 4.1 Chats view

The top-level view is a Codex-like chat list:

- New Chat icon
- search input
- session groups by recency
- title, project, last activity, turn count
- current/running indicator
- clickable Cortex commands in a compact command menu
- overflow menu for session path, JSON, trace, and deletion policy

Deleting sessions is intentionally out of scope until Cortex/Axon exposes a safe API. The extension must not directly delete canonical state.

### 4.2 Thread view

- back arrow to Chats
- session title
- overflow menu
- user prompts aligned as restrained input blocks
- assistant output as unframed readable text
- reasoning collapsed by default
- tool activity grouped inside the assistant turn
- diffs rendered as reviewable file changes
- task progress shown only while relevant
- anchored composer

### 4.3 Composer

Primary row:

- multiline text input
- send while idle
- stop while busy

Status row:

- `Work locally` and cwd control
- selected model control
- pruner/context indicator
- no file picker
- no image button
- no access-mode control unless Cortex adds one

Typing `/` opens command completion. Enter sends; Shift+Enter and Alt+Enter insert a newline. Drafts are scoped per session.

### 4.4 Tool activity

Tool rows use familiar VS Code semantics:

- file icon for read/write/search
- terminal icon for exec/background shells
- check/error/spinner status
- one-line summary while collapsed
- full arguments and output on expansion
- file and line references open in the editor
- output preserves monospace formatting

### 4.5 Review surface

The extension should aggregate write events for each turn:

- changed files
- additions/deletions when a diff can be computed
- Open Diff
- Review All
- Undo Last Managed Edit

Git state is useful context but is not the source of Cortex undo truth.

### 4.6 Session details popover

- session title and ID
- path
- cwd
- started time
- turn count
- message count
- pending undo count
- current task
- provider/model
- pruner/model and mode
- current trace path

## 5. Ten strongest use cases

### 1. Implement a repository feature end to end

The user asks Cortex to add a feature. Cortex searches and reads the codebase, registers a short task, edits several files atomically, runs focused tests, repairs failures, and reports the result.

Critical UI support:

- coherent streamed turn
- live task progress
- grouped tool calls
- changed-file review card
- test output and exit status
- stop control
- exact undo after the turn

### 2. Diagnose and repair a failing test or production bug

The user pastes symptoms, not files. Cortex searches the repository, reproduces the failure, reads the exact implementation, edits the root cause, and reruns the proof.

Critical UI support:

- search results linked to editor lines
- terminal output with expected outcome
- tool errors visible but not treated as fatal chat errors
- final proof clearly separated from intermediate attempts
- trace link when behavior is surprising

### 3. Resume deep work days later

The user opens Chats, finds the project session by title or path, and continues with every prior message, tool result, task state, cwd, and undo record intact.

Critical UI support:

- canonical Axon history loading
- fast session search
- recency grouping
- selected session pinning
- parked history displayed correctly
- draft isolation per session

### 4. Perform a large refactor with a real escape hatch

Cortex updates shared code across files and runs broad validation. If one managed edit is wrong, the user invokes byte-for-byte undo repeatedly without asking the model to reconstruct the old version.

Critical UI support:

- edit stack and next undo target
- per-turn changed-file aggregation
- exact Undo action disabled during active turns
- diff review before and after undo
- distinction between Axon undo and Git operations

### 5. Run and debug a development server

Cortex launches a server in the background, polls only new logs, uses separate foreground checks, fixes issues, verifies again, and stops the server.

Critical UI support:

- persistent process tray
- shell ID, command, cwd, and state
- delta log viewer
- Poll and Stop actions
- clear cleanup state on reset/close
- no fake interactive stdin terminal

### 6. Review a change set rigorously

The user asks for review of a branch or commit. Cortex inspects Git state through exec, searches call sites, reads tests, and reports findings ordered by severity without making changes unless asked.

Critical UI support:

- long-form assistant output with code links
- collapsible read/search/exec activity
- copyable findings
- session profile using a reviewer system prompt/config
- visible active config source

### 7. Onboard into an unfamiliar repository

Cortex maps architecture, entry points, tests, configuration, and common commands, using search before focused reads. The session becomes durable project memory.

Critical UI support:

- project-scoped default session
- readable tool history
- task plan for multi-step exploration
- title generation
- session continuation
- no irrelevant attachment workflow

### 8. Optimize model cost and long-session quality

The user switches the main model for capability, chooses a cheaper pruner, tunes prune mode, and audits whether useful context was parked.

Critical UI support:

- model and pruner pickers sourced from Axon
- persistent selection confirmation
- token meter
- prune before/after events
- Trace inspector Prompt/System tabs for main and pruner
- settings link for operational thresholds

### 9. Use external systems through MCP safely

The user configures a trusted GitHub, database, or internal MCP server. Cortex discovers its tools and uses them alongside built-ins.

Critical UI support:

- MCP server status and discovered tools
- actual command/args/environment-key display
- startup errors
- restart-runtime action
- tool cards namespaced by server
- explicit same-process filesystem/network warning

### 10. Audit and improve agent behavior from evidence

When Cortex takes a poor path, the user opens the trace, reviews Tools first, then the exact Prompt and System payload, compares token usage, and changes the system prompt or tool/runtime settings based on what the model truly received.

Critical UI support:

- six-view trace inspector
- main/pruner call selector
- exact wire messages
- tool timeline
- usage totals
- source-aware configuration editor
- redaction/privacy warning

## 6. Production priority

### P0: correct runtime foundation

- machine-readable Cortex bridge
- one persistent runtime per active session
- complete Axon event streaming
- canonical session hydration
- real reset, undo, cwd, model, pruner, and switch operations
- cancellation
- crash recovery

### P1: complete daily workflow

- Codex-like Chats and Thread views
- tool cards
- changed-file review
- process tray
- task progress
- slash-command completion
- session details
- model/pruner controls

### P2: observability and configuration

- Trace inspector
- usage view
- resolved configuration sources
- Axon runtime settings editor
- MCP status
- structured retry/prune events

### P3: polish

- session search and grouping
- per-session drafts
- keyboard navigation
- accessibility labels and focus order
- virtualized long transcripts
- restoration after extension-host restart

## 7. Non-goals

- image upload
- arbitrary file attachment to a prompt
- copied editor selection as hidden context
- access-level selectors not implemented by Cortex
- direct session JSON mutation
- direct session deletion
- invented approval modes
- hard-coded provider/model catalogs
- invoking interactive commands as LLM prompts
- parsing the TUI screen as the long-term integration protocol

## 8. Source-of-truth notes

The installed Cortex 2.9.0 executable and Cortex 2.9.3 source expose only:

```text
-config
-prompt
-version
```

Some local website documentation mentions `--verify` and `--repair-attempts`, but those flags are not present in the installed/tagged implementation. They must not be exposed by the extension until the executable reports them or a version-gated capability handshake confirms support.

Primary sources inspected:

- `/home/you/cortex/cmd/cortex/main.go`
- `/home/you/cortex/internal/config/config.go`
- `/home/you/cortex/internal/ui/command.go`
- `/home/you/cortex/internal/ui/event.go`
- `/home/you/cortex/internal/ui/model.go`
- `/home/you/cortex/internal/ui/tracelog.go`
- Axon v2 settings, session, setup, and built-in tool source in the Go module cache
- live session JSON under `~/.local/share/agent/sessions`
- live trace JSONL under the Cortex cache directory

