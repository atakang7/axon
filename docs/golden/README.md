# Axon golden document

**Status: draft, waiting for the owner's approval.** This describes the ideal, not
today's code. Nothing is refactored because of it yet. The last sections say where
the code differs and what is still open.

The drawings can be edited: open `golden.excalidraw` in Excalidraw.

## The idea

**One place holds every agent in the house, and anyone may use it: you, your voice,
or another agent.** That is enough to build a single helper or a whole company of them.

Four objects, each with one job:

| Object | Its one job | It must not know |
|---|---|---|
| **Runtime** | Run one agent | What the job is |
| **Storage** | Remember | What the words mean |
| **Daemon** | Run agents on one machine | Who gave the order |
| **Fleet** | Hold every agent in the house, pass orders on | How to think |

## The laws

1. **No special agents.** There is no orchestrator type, no coder type, no role in the
   code. A name is a word you chose, and what an agent does is what it was told.
2. **Whoever starts an agent gets its report.** This one rule makes teams.
3. **The Fleet does not think.** It is plain code. Understanding a sentence is the job
   of the model that calls it.
4. **The app belongs to the house, the library belongs to nobody.** Every agent the
   `axon` app starts is in the Fleet. A project that builds on Axon as a library connects
   to nothing it did not ask for.
5. **The runtime knows no job.** If a cooking agent could not use a line unchanged, the
   line does not belong there.
6. **Nothing to remember.** No required environment variables. Settings and keys live
   once, in the house's storage.
7. **Never fail quietly.** Any refusal or problem is shown in plain words.
8. **Every agent leaves a trace.** The runtime writes the log, so it does not depend on
   who started the agent or who may use it.

## 1. The whole system

![The whole system](1-whole-system.png)

```go
type Fleet interface {
    List(ctx context.Context) ([]Agent, error)
    Start(ctx context.Context, a NewAgent) (Agent, error)
    Send(ctx context.Context, name, message string) error
    Stop(ctx context.Context, name string) error
    Move(ctx context.Context, name, machine string) error
    Share(ctx context.Context, name string, on bool) error // may other agents use it?
    Watch(ctx context.Context) (<-chan Event, error)
}

type NewAgent struct {
    Name    string // any word you like
    Job     string // what you want, in plain words
    Worker  string // axon, claude, codex, antigravity. Empty: axon
    Machine string // empty: any machine that can do it
    Project string // the folder to work in
    As      string // a saved description, such as "security". Empty: none
}
```

`Agent` also records its machine, its state and who started it. The Fleet fills in who
started it, from the caller. Nobody types it.

- **The list outlives the machines.** It is kept in storage, so agents on a machine that
  is off show as "offline" instead of vanishing.
- **You can always see and control every agent here.** Who else may is section 6.
- **Daemons do the running.** If the Fleet stops, running jobs continue.
- **Claude Code, Codex and Antigravity are workers, not models.** They are complete
  agents that get a job and give a result. An Axon agent always thinks with a plain model.

## 2. The runtime

![The runtime](2-runtime.png)

```go
agent, err := axon.New(axon.Config{
    Instructions: text,    // what it was told
    Model:        model,   // what thinks
    Tools:        tools,   // what it can do
    Checks:       checks,  // what "done" means
    Storage:      storage, // where it remembers
    Limits:       limits,  // when to stop
    OnEvent:      watch,   // who is watching
})
result, err := agent.Step(ctx, "make the login page darker")
```

```
Step(input):
    add input to history
    repeat until a limit is reached:
        answer = Model.Complete(history, fitted to the model's limit)   retry if it fails
        if answer wants tools:
            run them, add results, save, go again
        if every check says done:
            save, return answer
        otherwise add the reasons and go again
    save, return "stopped at a limit"          never pretend it is done
```

The runtime brings no tools, instructions or checks of its own. Axon ships one good
default set, the coding one, so every agent can work in a project without setup. Today's
"brother" and judges belong in that set.

## 3. No special agents

![No special agents](3-no-special-agents.png)

Every agent in the house gets the Fleet's functions as tools. So this just works:

> "You are my orchestrator. Get the shop finished, use whoever you need."

It starts the agents it needs, their reports come back to it, and it reports to you.
A team lead for a small group is the same thing one level down.

Freedom needs two limits, kept by the Fleet in code because a model can ignore instructions:

- **A budget that is shared downwards.** An agent's helpers spend from its budget, so a
  team can never cost more than you allowed.
- **A limit on levels and on agents running at once**, so nothing multiplies by accident.

`Stop` on an agent also stops everyone it started.

**Specializing is only a saved description**, for example "you only review security",
kept in storage under a name. `axon security` opens it for you, and "start security on
the shop" starts it through the Fleet. It is still the same kind of agent.

## 4. Giving a job away

![Leave it to Claude Code](4-leave-it-to-claude-code.png)

A report carries the answer and its proof: changed files, a screenshot, a preview address.
If an agent needs an answer from you, its report is a question, and it sleeps until you reply.

What a daemon asks of any worker:

```go
type Worker interface {
    Step(ctx context.Context, job string) (reply string, err error)
    Interrupt() bool
    Close() error
}
```

## 5. What is remembered

![What is remembered](5-storage.png)

```go
type Storage interface {
    SaveSession(ctx context.Context, s Session) error
    LoadSession(ctx context.Context, id string) (Session, error)

    Remember(ctx context.Context, f Fact) error
    Search(ctx context.Context, words string) ([]Fact, error)

    Settings(ctx context.Context) (Settings, error)
}
```

- **A session is the diary**: everything that happened in one agent.
- **Memory is the few lines worth keeping**, shared by every agent and by voice.
- What you said is trusted at once. What an agent concluded needs two separate cases.
- The facts that matter for a job are added before it starts. The agent does not have to
  remember to look.

## 6. Where an agent belongs

![Where an agent belongs](6-where-an-agent-belongs.png)

| | Only mine | Shared | Another project |
|---|---|---|---|
| How it starts | You open `axon` | Through the Fleet | That project's own code |
| You see and control it, from any device | Yes | Yes | No |
| Other agents can use it | No | Yes | No |
| Reads the house's memory | Yes | Yes | No |
| Its lessons reach other agents | No | Yes | No |
| Where the log goes | The LAB | The LAB | Where that project says |
| The LAB is off | Runs, log is sent later | Does not start | Not affected |

- **Nobody has to choose.** How it starts sets the default. `Share` changes it at any time.
- **Nothing can drift.** Shared is one mark on the agent. Its session, memory and code
  stay the same, so there are never two versions of it.
- **One conversation.** Your terminal is one more face on the agent. A message from the
  phone and one from the terminal join the same line, in order.
- A project that runs the `axon` command instead of the library passes `--alone`, once,
  in its own code, and gets the same as the library.
- Claude Code or Codex opened by you, outside Axon, is not in the Fleet. Its log can only
  be collected from the files it writes.

## A new machine

```
joins Tailscale, Axon is installed
  -> its daemon starts and finds the LAB by asking Tailscale
  -> the LAB checks: is this one of the owner's own machines?
       no   refused, and shown on the dashboard
       yes  gets settings, joins the Fleet, can run agents
```

## When something breaks

| What happens | What the system does |
|---|---|
| A machine goes off | Its agents show as offline and continue when it is back |
| You do not want to wait | `Move` an Axon agent: its session is in the house's storage |
| It was Claude Code, Codex or Antigravity | It waits for its machine, because the history is kept there |
| The old machine returns after a `Move` | Its daemon asks the Fleet first, and drops the agent |
| The LAB is off | The Fleet starts nothing. Running jobs finish and are saved when it is back. What you open yourself still works |
| An agent fails | That is its report. Whoever started it decides what to do |
| The one that started it is gone | The report goes one level up, in the end to you |

## Where today's code differs

| Ideal | Today |
|---|---|
| One Fleet for the house | Every daemon has its own list (`internal/control`). The dashboard collects them, and a machine that is off disappears |
| The library connects to nothing | `axon.New` reports to the machine's daemon, searches for other machines and adds the tools that run commands on them |
| Logs wait and are sent later | A log that falls back to the local folder stays there |
| Every agent can use the Fleet | Only voice has the tool (`internal/fleet`) |
| Reports go to whoever started it | Not recorded. You read results on the dashboard |
| One list per daemon | Two: agents started by hand, and agents it started |
| One Storage | Sessions go to ClickHouse or a local folder (`sink.go`). Agents started by a daemon are not sent |
| Shared memory | Built (`memory_track.go`, `memory_v2.go`), one file per machine, and switched off in `setup.go`. Voice has its own |
| The runtime knows no job | It holds the brother and judge instructions, build checks and screenshot review |
| The runtime has no machines in it | The module root also contains the whole daemon |
| Machines come from Tailscale | The finder in `plug/tailscale` is not connected. The local network is searched |
| Callers are identified | Any device on the tailnet is trusted |
| Workers | Built: all four run behind one interface |
| Models | Built: `axon.Model` |

## Still open

1. How do project files reach another machine after a `Move`? Today they are copied for
   each command.
2. Must some orders always ask you first, such as a deploy, a payment or a delete?
3. The limits: how much may one job spend, how many levels, how many agents at once?
4. Is the phone Android or iPhone? An iPhone can show and talk, but not run agents.
