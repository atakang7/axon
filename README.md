<p align="center">
  <img src="docs/public/axon-hero.svg" alt="Axon" width="880">
</p>

<h3 align="center">A Go runtime for tool-using LLM agents</h3>

<p align="center">
  Axon owns turns, tools, sessions, context pressure, retries, streaming, background processes, MCP, and events. Your application owns the product.
</p>

<p align="center">
  <a href="https://atakang7.github.io/axon/">Docs</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#example">Example</a> ·
  <a href="LICENSE">MIT License</a>
</p>

---

## Three parts

```
 ┌───────────────────────────────────────────────────────────┐
 │ axon, the coding agent          cmd/axon/  extension/     │
 │ CLI · TUI · ACP · axon UI · Chrome bridge · brother       │
 └──────────────────────────┬────────────────────────────────┘
                            │ built on
 ┌──────────────────────────▼────────────────────────────────┐
 │ axon runtime                    *.go (module root)        │
 │ turns · built-in tools · sessions · context · MCP · events│
 └──────────────────────────┬────────────────────────────────┘
                            │ runs tools on other machines, when they have one
 ┌──────────────────────────▼────────────────────────────────┐
 │ axon env, the environment daemon   env.go  cmd/axon env   │
 │ one per machine · owned by the machine · exec · fetch     │
 │ agents · checked work · voice · phone · feedback          │
 └───────────────────────────────────────────────────────────┘
```

- **Runtime** (`github.com/atakang7/axon/v2`): a Go library with built-in
  tools (shell, files, search, web, background processes, MCP). Any agent can
  be written on it: give it a model, a prompt and tools.
- **Coding agent** (`cmd/axon`): the agent axon is mainly made for, built on
  the runtime. `extension/` is axon UI, its chat window; `chrome-extension/` lets it drive Chrome.
- **Environment daemon** (`axon env`): one per machine, started by the machine
  (login item, pod container), shared by every axon there. Axon never starts
  one: it uses the daemons it finds and runs its tools locally when there are
  none. See [Environments](https://atakang7.github.io/axon/concepts/environments/).

```
axon/
├── *.go               runtime (env.go: environment daemon + client)
├── cmd/axon/          coding agent
├── internal/          coding agent config + terminal UI
├── extension/         axon UI
├── chrome-extension/  browser bridge
├── scripts/           install, ship, eval
└── docs/              docs site
```

Install Axon on Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.ps1 | iex
```

It then opens your browser (`axon setup` does this again whenever you like). Press Authorize, and Axon is ready: the key
comes back by itself, and Axon starts with your computer.

Say "connect my phone" or "connect my other computer", and Axon walks you
through it one step at a time.

Any program can be a place where Axon reaches you. It needs three requests to
the daemon on your computer:

```bash
curl -N localhost:19336/v1/feedback/news                                    # hear what is new
curl localhost:19336/v1/feedback/claim -d '{"id": 1}'                       # "I'm telling it": 204, or 409 if told already
curl localhost:19336/v1/feedback/ask -d '{"text": "how is the login going?"}' # say anything
```

## Quickstart

```bash
go get github.com/atakang7/axon/v2
```

Axon uses `gopkg.in/yaml.v3` for configuration and `golang.org/x/sys/windows`
for native Windows process jobs.

On Windows, shell tools use Git for Windows Bash when installed, with a
PowerShell fallback. Background commands and foreground cancellation use
Windows Job Objects to terminate the whole process tree. Windows does not
provide POSIX SIGTERM, so job termination is immediate. Linux and macOS
continue to use POSIX process groups.

Point it at any OpenAI-compatible endpoint and drive a turn:

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/atakang7/axon/v2"
)

func main() {
    model, err := axon.OpenAI(axon.ClientConfig{
        Provider: axon.Provider{
            BaseURL: "https://openrouter.ai/api",
            Model:   "deepseek/deepseek-v3.2",
            APIKey:  os.Getenv("OPENROUTER_API_KEY"),
        },
    })
    if err != nil {
        log.Fatal(err)
    }

    agent, err := axon.New(axon.Config{
        Model:        model,
        SystemPrompt: "You are a careful coding agent.",
    })
    if err != nil {
        log.Fatal(err)
    }
    defer agent.Close() // kills background shells, closes MCP

    result, err := agent.Step(context.Background(), "List the files in this directory.")
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(result.Assistant)
}
```

Set an API key and run:

```bash
export OPENROUTER_API_KEY=sk-...
go run .
```

## Example

The snippet above is the full agent loop — one client, one agent, one `Step`. Axon layers the rest on top when you need it:

- **Tools** — file I/O, search, shell exec, background processes, all built in
- **Sessions** — persistent, resumable; the deciding model checkpoints what stays in context, and an optional read-only explorer answers broad questions with verified quotes (see WORKING_CONTEXT.md)
- **MCP** — connect external tool servers over stdio or HTTP
- **Events** — a structured stream you can render into any UI

---

## Documentation

Full documentation lives at **[atakang7.github.io/axon](https://atakang7.github.io/axon/)**:

**Getting Started**
- [What is Axon?](https://atakang7.github.io/axon/start/overview/) — What Axon is and why it exists.
- [Quickstart](https://atakang7.github.io/axon/start/quickstart/) — Get an agent running in under a minute.

**Core Concepts**
- [The Turn Loop](https://atakang7.github.io/axon/concepts/turn-loop/) — How `Step()` drives the agent through model calls and tool execution.
- [Context Management](https://atakang7.github.io/axon/concepts/context/) — How Axon keeps the model's context window bounded.
- [Sessions & Memory](https://atakang7.github.io/axon/concepts/sessions/) — Persistence, listing, switching, and undo.
- [Events & UI](https://atakang7.github.io/axon/concepts/events/) — The structured event stream for building UIs.
- [Environments](https://atakang7.github.io/axon/concepts/environments/) — Run commands on other machines through their daemons.

**Tools**
- [Built-in Tools](https://atakang7.github.io/axon/tools/builtins/) — The seven tools that ship with every agent.
- [Custom Tools](https://atakang7.github.io/axon/tools/custom/) — How to add your own tools to an agent.
- [MCP Servers](https://atakang7.github.io/axon/tools/mcp/) — Integrate Model Context Protocol tool servers.

**Configuration**
- [Agent Setup](https://atakang7.github.io/axon/configuration/setup/) — The two configuration surfaces and why they are separate.
- [Runtime Policies](https://atakang7.github.io/axon/configuration/yaml/) — Every field in the configuration file.
- [File Locations](https://atakang7.github.io/axon/configuration/locations/) — Where Axon reads and writes files.

**Under the Hood**
- [Architecture](https://atakang7.github.io/axon/internals/architecture/) — Internal design reference for contributors.
- [Security Boundaries](https://atakang7.github.io/axon/internals/security/) — How Axon protects credentials and configuration from tools.
- [Retry Logic](https://atakang7.github.io/axon/internals/retries/) — How Axon handles transient failures.


---

## License

[MIT](LICENSE)
