---
title: Architecture
description: Internal design reference for contributors.
---

## The parts

Every part is one folder. An arrow in this table goes one way only, and
`parts_test.go` fails when a part uses something it may not.

| Folder | What it is | It may use |
|---|---|---|
| `runtime/` | Axon Runtime, the loop | `internal` |
| `plug/` | what fills the runtime's and the daemon's sockets: OpenRouter, ClickHouse, local files, Tailscale | `runtime`, `internal` |
| `daemon/` | Axon Daemon, always on: it runs agents and lets your machines reach each other | `acp`, `plug`, `internal` |
| `acp/` | the Agent Client Protocol (messages, JSON-RPC connection, client, subprocess & socket doors) | |
| `coder/` | Axon Coder, the coding agent and its ACP server (`coder/serve`) | `acp`, `runtime`, `plug`, `daemon`, `internal` |
| `terminal/` | Axon Terminal | `acp`, `coder`, `runtime`, `daemon`, `internal` |
| `extension/` | Axon Web Embed and the VS Code extension | `coder`, `runtime`, `internal` |
| `voice/` | Axon Voice, with its own tools in `voice/tools/` | `acp`, `runtime`, `plug`, `daemon`, `internal` |
| `mobile/` | Axon Mobile, cross-platform PWA controlling window | `acp`, `daemon`, `internal` |
| `chrome-extension/` | Axon Chrome Tools | |
| `internal/` | small helpers that know no part | |
| `bench/` | Axon Bench | |
| `cmd/` | the programs: they only put the parts together | everything |

The terminal, Voice and the extension are windows: something you can close while
the agent keeps working. No window uses another one, and each builds with the
others deleted.

Two small packages sit in the daemon but belong to the agent's side, so they may
use the runtime: `daemon/tools`, the tools that reach your other devices, and
`daemon/presence`, which tells the daemon that an agent is running.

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
