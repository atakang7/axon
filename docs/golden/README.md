# Axon golden document

**Status: draft, waiting for the owner's approval.** This describes the ideal, not
today's code. Nothing is refactored because of it yet. When code and this document
disagree, the last section says where, and later changes move the code towards it.

The drawings can be edited: open `golden.excalidraw` in Excalidraw.

## The idea

**The house is one computer.** The LAB is its disk, Tailscale its wiring, every
machine a processor, every agent a program, and voice and the dashboard its screen.

## The laws

1. **An agent is a folder on the LAB disk.** Moving, resuming, commanding and
   watching an agent all mean reading or writing that folder.
2. **No LAB disk, no agent.** An agent refuses to start and says why. A person running
   `axon` by hand is not an agent: it uses whatever that machine has.
3. **The runtime knows no job.** If a cooking agent could not use a line unchanged,
   the line does not belong in the runtime.
4. **Parts meet only at contracts.** No part knows what is behind another.
5. **Everything is a message.** An order, a result and a notification to you are the
   same thing: a file in someone's inbox.
6. **One writer per file.** No two machines ever edit the same file.
7. **Nothing to remember.** No required environment variables. Settings and keys live
   once, on the LAB.
8. **Never fail quietly.** Any fallback or refusal is shown on the dashboard in plain words.

## 1. The whole system

![The whole system](1-whole-system.png)

| Part | Its one job | It must not know |
|---|---|---|
| Faces | Send your words, show your inbox | Which machine or worker does the job |
| Agent store | Keep agents, messages and results | What the messages mean |
| Daemon | Run waiting agents on its machine | What the job is |
| Worker | Do one job and answer | Who asked, or where the disk is |
| Agent kind | Say who the agent is | How the loop runs |
| Runtime | Run the loop | Everything above |
| Machines | Find machines, check callers, run commands | Agents |

**Workers and models are different things.** Claude Code, Codex and Antigravity are
complete agents, so they are *workers*: Axon gives them a job and reads the result.
They are never the mind of an Axon agent. That is always a plain *model*.

## 2. The runtime

![The runtime](2-runtime.png)

```go
agent, err := axon.New(axon.Config{
    Instructions: text,     // who it is
    Model:        model,    // what thinks
    Tools:        tools,    // what it can do
    Checks:       checks,   // what "done" means
    Sessions:     store,    // where history is kept
    Limits:       limits,   // when to stop
    OnEvent:      watch,    // who is watching
})
result, err := agent.Step(ctx, "make the login page darker")
```

What it plugs into:

```go
type Model interface {
    Complete(ctx context.Context, req Request) (*Msg, error)
}

type Tool struct {
    Name, Description string
    Schema            map[string]any
    Fn                func(ctx context.Context, args json.RawMessage) (string, error)
}

type SessionStore interface {
    Load(ctx context.Context, id string) (*Session, error)
    Save(ctx context.Context, s *Session) error
}

// Check is how a kind of agent adds its own standards without touching the loop.
type Check interface {
    BeforeTurn(ctx context.Context, t *Turn) (note string)
    AfterTool(ctx context.Context, t *Turn, call ToolCall, result string) (note string)
    BeforeDone(ctx context.Context, t *Turn) Verdict // ok, or not yet and why
}
```

How one `Step` works:

```
Step(input):
    add input to history, with every note from BeforeTurn
    repeat until a limit is reached:
        request = history, fitted to the model's limit
        answer  = Model.Complete(request)          retry when it fails
        if answer wants tools:
            run them, add results and AfterTool notes, save, go again
        if every BeforeDone says ok:
            save, return answer
        otherwise add the reasons and go again
    save, return "stopped at a limit"               never pretend it is done
```

The runtime has no built-in tools. Files, shell, search, screenshots and MCP are a
separate toolbox that any kind of agent may pick from.

## 3. Kinds of agent

![Kinds of agent](3-kinds-of-agent.png)

A kind is only four choices: instructions, tools, checks and a model.

- **Coding agent.** Its checks: the code still builds, the goal is proven, the
  screenshot looks right. "Brother" and the judges live here, as tools and checks.
- **Orchestrator.** Its tools are the agent store, seen from a model's side:

| Tool | What it calls |
|---|---|
| `list_agents` | `List()` |
| `start_agent` | `Create(agent)`, then `Send(job)` |
| `send_message` | `Send(message)` |
| `stop_agent` | `Send(stop)` |
| `tell_user` | `Send(message)` to your inbox |

The orchestrator has no hidden power. Take its folder away and you can still command
every agent from the dashboard.

## 4. Giving a job away

![Leave it to Claude Code](4-leave-it-to-claude-code.png)

```go
type Message struct {
    ID, From, To string
    ReplyTo      string    // the message this answers
    Kind         string    // order, result, question, stop
    Text         string
    Proof        []string  // files: changes, screenshots, a preview address
    At           time.Time
}

// Worker is anything that can do a job.
type Worker interface {
    Step(ctx context.Context, prompt string) (reply string, err error)
    Interrupt() bool
    Close() error
}
```

- The result goes to whoever sent the order (`From`), so nobody has to wait or poll.
- The orchestrator decides what reaches you. Your inbox is shown by every face, and
  the first one to tell you marks the message as told, so you hear it once.
- If a worker needs an answer, it sends a `question` and sleeps. It does not block a machine.

## 5. The agent folder and its life

![The life of an agent](5-life-of-an-agent.png)

```go
type AgentStore interface {
    Create(ctx context.Context, a Agent) error
    List(ctx context.Context) ([]Agent, error)
    Get(ctx context.Context, name string) (Agent, error)

    Send(ctx context.Context, m Message) error
    Watch(ctx context.Context, name string) (<-chan Message, error)

    Claim(ctx context.Context, name, machine string) (Claim, error)
}

// Claim is the permission to run one agent. Only its holder may save.
type Claim interface {
    Renew(ctx context.Context) error // fails when the claim was lost: stop working
    Save(ctx context.Context, s State) error
    Release(ctx context.Context) error
}
```

What every daemon does, all day:

```
for each agent with a message waiting:
    can this machine run it?                 kind of worker, tools it needs
    claim = Claim(agent, this machine)       someone else has it? skip
    worker = open the worker named in agent.yaml
    reply  = worker.Step(message)            renewing the claim meanwhile
    claim.Save(history, results)
    Send(result) to whoever asked
    claim.Release()
```

- **The LAB's daemon alone decides who gets a claim**, using its own clock, so two
  machines can never both win.
- **Agents that work on other machines** use `Machines.Run(machine, command)`.
  The agent itself does not move for that.
- **Throwaway build files** such as `node_modules` stay on the machine that builds.

```go
type Machines interface {
    List(ctx context.Context) ([]Machine, error)
    Who(ctx context.Context, caller string) (Identity, error)
    Run(ctx context.Context, machine, command string) (Output, error)
}
```

### A new machine

```
joins Tailscale, Axon is installed
  -> its daemon starts and asks Machines.List() for the LAB
  -> the LAB asks Machines.Who(): is this one of the owner's own machines?
       no   refused, shown on the dashboard
       yes  the shared disk is connected
  -> it can claim agents
```

### When something breaks

| What happens | What the system does |
|---|---|
| A machine dies while working | Its claim runs out. Another machine continues from the last save |
| It comes back and tries to save | Refused: it no longer holds the claim |
| It was running Claude Code, Codex or Antigravity | The job waits for that machine, because the history is theirs. You are told |
| The LAB is off | No agent runs. Running by hand still works |
| The model fails | The runtime retries, then the agent reports it as its result |
| The orchestrator fails | Agents continue. You command them from the dashboard |

A machine can die after acting but before saving, so the last step may run twice.
Steps that cannot be undone, such as a deploy or a payment, must check first whether
they already happened.

## Where today's code differs

| Ideal | Today |
|---|---|
| The runtime knows no job | It holds the brother and judge instructions, build checks and screenshot review |
| The runtime has no machines in it | The module root also contains the whole daemon |
| Checks are plugged in | They are wired into the loop |
| One agent store | Spread over `internal/roster`, `internal/state` and `session.go`, private to each machine |
| One list of agents | Two in every daemon: agents started by hand, and agents it started itself |
| Shared LAB disk | Daemons can connect to a share. Nothing creates one |
| Machines come from Tailscale | The finder in `plug/tailscale` is not connected. The local network is searched |
| Callers are identified | Any device on the tailnet is trusted |
| Orchestrator | Not built. Voice has the tool for controlling agents |
| Workers | Built: Axon, Claude Code, Codex and Antigravity already run behind one interface |
| Models | Built: `axon.Model` |

## Still open

1. Is the phone Android or iPhone? An iPhone can show and talk, but not run agents.
2. Is the LAB always on, and where is its disk backed up?
3. How long may a silent machine keep its claim? Proposed: one minute.
4. Must some orders always ask you first, such as a deploy, a payment or a delete?
