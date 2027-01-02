---
title: Architecture
description: Internal design reference for contributors.
---

## The parts

Every piece is a Go module of its own, with its own programs in `cmd/`. It can use
only what its `go.mod` names, and `e2e/parts_test.go` says what that may be.

| Folder | What it is | It may use |
|---|---|---|
| `acp/` | the contract: the messages, and the way to this machine's door | nothing |
| `runtime/` | only the loop | nothing |
| `plugs/` | what fills the runtime's sockets: OpenRouter, ClickHouse, local files, the sandbox | `acp`, `runtime` |
| `agents/coder`, `agents/voice` | one `axon.yaml` each, with its tools | `acp`, `runtime`, `plugs` |
| `daemon/` | starts agents, keeps keys and permission, reaches other machines | `acp` |
| `apps/terminal`, `voice`, `mobile`, `desktop` | show and send | `acp` |
| `apps/vscode`, `apps/chrome` | the same for VS Code and web pages, in JavaScript | |
| `tools/chrome`, `tools/pchelper` | Chrome and your PC, offered over MCP | `acp` |
| `launcher/` | the `axon` command: gets, updates and opens the rest | `acp` |
| `e2e/` | tests that run the real programs together | everything |
| `bench/` | Axon Bench | |

Messages go up as ACP and tools go down as MCP. Close an app and its agent works on.

`go.work` joins the modules for your editor. `scripts/each.sh test ./...` runs every
piece by itself, and `scripts/here.sh DIR` builds all the programs into a folder.

## Inside the runtime

Embedders import one package, `runtime/` (`package axon`). Its files are grouped by concern:

```
runtime/
├── axon.go api.go exports.go         public types and surface
├── setup.go loop.go agent.go         New/Close/Reset, the turn loop
├── model_plug.go session_store.go trace.go moments.go   the sockets plugs go into
├── manifest.go settings.go load.go config.go            an agent's axon.yaml, the user's settings
├── model_call.go client*.go hedge.go reasoning_guard.go asking the model, over HTTP
├── tool_call.go tool_guards.go tool_nudges.go judge_budget.go   running a tool, and when not to
├── handler.go activity.go            events, and what the agent is doing
├── policy.go meter.go budget.go      what a run may use and spend
│
├── session.go                        the saved session, the edit log
├── assemble.go context_*.go checkpoint*.go working_context.go stale_results.go   what the model sees
├── memory_*.go transcript.go consolidate*.go   what is remembered
├── world*.go workspace_brief.go      what exists on this machine
├── goals.go verify.go review_*.go expect.go roles.go   when a run is done
├── crew.go brother.go delegate.go code_blocks.go   the reviewers
├── playbook/                         their prompts, budgets and notes
│
├── tools.go std_tools.go tool_*.go output_tail.go   built-in tools
├── bg.go shell_state.go process_*.go shells and process groups
├── screenshot_tool.go view_image_tool.go images.go   pictures
├── redact.go                         keeps secrets out of what is written
└── mcp.go                            MCP subprocess client
```

## Type relationships

```
axon.Config ──────────┐
  .Model ─────────────┼──► Model interface { Complete(ctx, Request) (*Msg, error) }
  .Pruner ────────────┤                         │
  .SystemPrompt       │                         ▼
  .Tools []Tool ──────┤               ┌──────────────────┐
  .OnEvent ───────────┤               │    Client         │
  .Session ───────────┤               │  (SSE streaming)  │
  .MCPServers ────────┤               └──────────────────┘
  .Settings ──────────┤
  .ExcludeBuiltins    │
  .Cwd                │
                      ▼
               ┌─────────────┐
               │    Agent     │
               ├─────────────┤
               │ model        │──► Model
               │ tools []Tool │──► read, write, exec, search, task, + custom
               │ session      │──► Session (persistence + edit log + task)
               │ pruner       │──► Pruner (nil if no pruner model)
               │ shells       │──► BackgroundShells (per-agent registry)
               │ mcpClients   │──► []mcpClient (subprocess lifecycle)
               │ onEvent      │──► func(ctx, Event)
               │ limits       │──► Limits (flat caps from Settings.Tools)
               │ settings     │──► Settings (frozen at construction)
               └─────────────┘
```

## Settings lifecycle

```
axon.yaml ──► Load() ──► resolveSecrets(.env) ──► WithDefaults() ──► validate()
                                                       │
                                                       ▼
                                                  frozen in Agent
```

Settings are frozen at agent construction. Nothing re-reads config after `New()`. Two agents in one process can differ.

## SSE stream processing

```
Client.Complete()
│
├─ POST {baseURL}/v1/chat/completions (stream: true)
├─ Set idle timer (IdleTimeout)
│
└─ for each SSE line:
     ├─ Reset idle timer
     ├─ Parse: data: {"choices":[{"delta":{...}}]}
     │
     ├─ delta.content → accumulate + Stream.Token()
     ├─ delta.reasoning_content → accumulate + Stream.Reasoning()
     ├─ delta.tool_calls[i] → accumulate by index + Stream.ToolArgs()
     ├─ usage → store for final report
     │
     ├─ data: [DONE] → stop
     └─ idle timer fires → cancel → "stream stalled" error
```

Tool calls arrive as fragments keyed by index. Reassembled in stable order after the stream ends.

## Background shells

```
exec(command, run_in_background=true)
│
├─ sh -lc "command" (Setpgid for process group)
├─ stdout/stderr → logfile (per-shell)
├─ stdin → /dev/null
└─ return shell_id

bash_output(shell_id) → readNew(maxBytes)
  ├─ Delta only (offset tracked per-shell)
  ├─ File identity tracked (dev+inode) for replacement detection
  └─ Caps output, advances offset past dropped bytes

kill_shell(shell_id) → SIGTERM to process group → wait → SIGKILL

agent.Close() / Reset() → KillAll()
```
