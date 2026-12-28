# Axon golden document: the details

The one page to understand Axon is [README.md](README.md). This is for building it.

**Status: being built.** This describes the ideal, not today's code. The last sections
say where the code differs and what is still open.

The drawings can be edited: open `details.excalidraw` in Excalidraw.

## The idea

**One place holds every agent in the house, and anyone may use it: you, your voice,
or another agent.** That is enough to build a single helper or a whole company of them.

Five concerns, each in its own folder:

| Concern | Its one job | It must never know |
|---|---|---|
| **Runtime** | Run one agent | What the job is |
| **Coding** | Make that agent good at software | Machines, the Fleet |
| **Environment** | Know the machines and run programs on them | What an agent is |
| **Storage** | Remember | What the words mean |
| **Fleet** | Hold many agents, pass orders on | How to think, how Tailscale works |

## The laws

1. **No special agents.** There is no orchestrator type, no coder type, no role in the
   code. A name is a word you chose, and what an agent does is what it was told.
2. **Whoever starts an agent gets its report.** This one rule makes teams.
3. **The Fleet does not think.** It is plain code. Understanding a sentence is the job
   of the model that calls it.
4. **Two commands, no switches.** `axon` is one agent. `fleet` is many. What you type is
   the decision, so nothing has to be marked private or shared.
5. **The runtime knows no job.** If a cooking agent could not use a line unchanged, the
   line does not belong there.
6. **Nothing to remember.** No required environment variables. Settings and keys live
   once, in the house's storage.
7. **Never fail quietly.** Any refusal or problem is shown in plain words.
8. **Every agent leaves a trace.** The runtime writes the log, so it does not depend on
   who started the agent.
9. **The daemon delivers, it never decides.** It reaches an agent or a machine, and helps
   set up the shared folder. Nothing else.
10. **Isolation is checked by a test, not by discipline.** A test reads what every folder
   imports and fails when an arrow is missing from drawing 6.
11. **Tailscale is a choice, not a plug.** Axon is built on it and says so. It is still
   used in `env/` only. ClickHouse is the default, but behind the storage interface.

## 1. The whole system

![The whole system](1-whole-system.png)

```go
type Fleet interface {
    List(ctx context.Context) ([]Agent, error)
    Start(ctx context.Context, a NewAgent) (Agent, error)
    Send(ctx context.Context, name, message string) error
    Stop(ctx context.Context, name string) error
    Move(ctx context.Context, name, machine string) error
    Add(ctx context.Context, session string) error // take in an agent you opened with axon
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
- **The Fleet starts an agent by asking a machine to run a program.** The daemon does not
  know that the program is an agent. If the Fleet stops, running jobs continue.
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

Every agent the Fleet starts gets the Fleet's functions as tools. So this just works:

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

What the Fleet asks of any worker. It is opened with a `Run` function, so it works the
same on every machine:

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

## 6. One concern, one folder

![One concern, one folder](6-one-folder-each.png)

```
/              runtime     stays on top, so projects that import Axon keep working
coding/        instructions, coding tools, checks
env/           the daemon, Tailscale, the shared folder
storage/       the interface, clickhouse/ and local/
fleet/         the list, limits, reports
workers/       axon, claude, codex, antigravity
faces/         voice, dashboard
cmd/axon       puts together: runtime, coding, env, storage
cmd/fleet      puts together: fleet, workers, faces, env, storage
```

Only the two commands put parts together. Everywhere else a part sees an interface.

### Which one do I use?

| | `axon` | `fleet` | Axon in another project's code |
|---|---|---|---|
| What you get | One agent, here | Agents you command from anywhere | The bare runtime |
| Can work on your other machines | Yes | Yes | Only if the project adds `env/` |
| On the dashboard, by voice, from the phone | No | Yes | No |
| Other agents can use it | No | Yes | No |
| Remembers in | The house's storage, or local files when it is not there | The house's storage, or it does not start | What the project picks |

Started with `axon` and now want it on your phone? `fleet add` takes in that session and
continues it. The terminal lets go of it, so there is always one conversation, never two.

## 7. The daemon

![The daemon](7-daemon.png)

```go
type Daemon interface {
    Machines(ctx context.Context) ([]Machine, error)

    // the machine
    Run(ctx context.Context, name, project string, p Program) error
    Put(ctx context.Context, path string, r io.Reader) error
    Get(ctx context.Context, path string) (io.ReadCloser, error)

    // whatever runs under a name, for example an agent
    Send(ctx context.Context, name, text string) error
    Output(ctx context.Context, name string) (io.ReadCloser, error)
    Stop(ctx context.Context, name string) error
}
```

- **It reaches an agent the way it reaches any program: by name.** It passes the text on
  without reading it, so it needs no code about agents.
- **A program outlives its caller.** The caller can disconnect, come back and read on.
- **The only thing it refuses is a stranger**: a caller that is not the owner's own device.
- **It belongs to the machine.** `axon` starts it when it is missing. After that any agent
  in the network can use the machine, with or without a Fleet.
- **What it never does:** pick a machine, restart a failed agent, keep a list of jobs to
  do, count money, show pages, or know what the text means.

### The shared folder

Sessions and memory are in storage. **Project files are in the shared folder**, so an agent
finds the same project on every machine.

```
LAB      its daemon shares one folder on the network, for the owner's devices only
others   their daemon connects to it, and connects again when it drops
both     it uses SMB, the network folder Windows, macOS and Linux already have
```

- The daemon only sets it up. After that the operating system does the work, and an agent
  sees a normal folder.
- Sharing (LAB) and connecting (Linux) can need administrator rights once. The daemon asks
  for them once, and says so when they are missing.
- Folders with thousands of throwaway files, such as `node_modules`, stay on each machine.
- **The command travels, never the files.** A caller names the project, not a path. Each
  daemon knows where the shared folder is on its own machine.
- A file changed on one machine must be seen at once by a command on another.
- When the folder is not connected, the daemon refuses and says why. It never copies
  files quietly instead.

## A new machine

```
joins Tailscale, Axon is installed
  -> its daemon starts and asks Tailscale which machines are here
  -> every daemon checks a caller: is this one of the owner's own machines?
       no   refused, and said so
       yes  it can be used, and can use the others
  -> one machine answers "I hold the storage": settings and memory come from there
  -> the shared folder is connected
```

## When something breaks

| What happens | What the system does |
|---|---|
| A machine goes off | Its agents show as offline and continue when it is back |
| You do not want to wait | `Move` an Axon agent: its session is in the house's storage |
| It was Claude Code, Codex or Antigravity | It waits for its machine, because the history is kept there |
| The old machine returns after a `Move` | The Fleet stops the old copy there before anything else |
| The LAB is off | The Fleet starts nothing. Running jobs finish and are saved when it is back. `axon` still works |
| An agent fails | That is its report. Whoever started it decides what to do |
| The one that started it is gone | The report goes one level up, in the end to you |

## Where today's code differs

| Ideal | Today |
|---|---|
| One Fleet for the house | Every daemon has its own list (`internal/control`), and each can show and command all. Agents of a machine that is off show as offline, until the daemon you ask restarts |
| The runtime connects to nothing | `axon.New` reports to the machine's daemon, searches for other machines and adds the tools that run commands on them |
| Logs wait and are sent later | A log that falls back to the local folder stays there |
| Every agent can use the Fleet | Built for Axon agents that a daemon holds. Claude Code, Codex and Antigravity can be started, but cannot start others |
| Reports go to whoever started it | Built (`internal/control/team.go`) |
| Limits | Built: 3 levels, 8 helpers of one job at once. No budget yet, it needs a number from the owner |
| `Move`, `Add`, saved descriptions | Not built. They need sessions in one storage |
| One Storage | Sessions go to ClickHouse or a local folder (`sink.go`). Agents started by a daemon are not sent |
| Shared memory | Built (`memory_track.go`, `memory_v2.go`), one file per machine, and switched off in `setup.go`. Voice has its own |
| The runtime knows no job | It holds the brother and judge instructions, build checks and screenshot review |
| The runtime has no machines in it | The top folder also contains the whole daemon |
| A program outlives its caller | Built in `env/`: `env_exec` with a name. It ends with the daemon. A command without a name still ends with its caller |
| The shared folder is set up for you | Built in `env/`: `axon env share`. Commands run in it without copying. A project outside it is still copied |
| The daemon does not know agents | It contains the agent manager, feedback, previews and work cycles |
| Two commands | `cmd/fleet` exists, also as `axon fleet`. `axon` still contains everything |
| Storage is found on the network | The LAB's public address is written in the code |
| Machines come from Tailscale | Built in `env/`. The old daemon searches the local network |
| Callers are identified | Built in `env/`. The old daemon, which still runs commands, trusts any device on the tailnet |
| Workers | Built: all four run behind one interface |
| Models | Built: `axon.Model` |

## Still open

1. Must some orders always ask you first, such as a deploy, a payment or a delete?
2. The limits: how much may one job spend, how many levels, how many agents at once?
3. Is the phone Android or iPhone? An iPhone can show and talk, but not run agents.
