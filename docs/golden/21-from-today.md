# 21. From today to the plan

[Contents](README.md) · Before: [Hard questions](20-hard-questions.md) · Next: [The building order](22-building-order.md)

**The agent stays. Most of what surrounds it is replaced by Docker and git.**

## Fix first

Found while making this plan. These are in today's code and do not wait for it.

| Problem | Where |
|---|---|
| A command on another machine overwrites or deletes an edit you made meanwhile, silently | `env_mirror.go` |
| Two quick edits of the same length: the other machine runs the old file | `env_mirror.go` |
| Linked files and files over 64 MB are skipped, silently | `env_mirror.go` |
| Sessions kept here while ClickHouse was off are never sent later, so the history has holes | `sink.go` |
| A report waiting in line is lost when the daemon crashes | `internal/control/manager.go` |
| The old daemon runs commands for any device on the Tailscale network | `env.go` |

## What goes, and what does its work

| Today | Lines | Then |
|---|---|---|
| Agents inside the daemon, their queue and recovery (`internal/control`) | 2,393 | Docker and job folders |
| Old daemon, finding machines, copying files (`env*.go`) | 2,220 | Tailscale's container, git |
| New daemon, shared folder, programs by name (`env/`) | 1,546 | Docker, git |
| Fleet (`internal/fleet`) | 1,342 | The same functions, as a thin layer |
| Control of Claude Code, Codex, Antigravity (`internal/runner`) | 860 | A script in each image |
| **Together** | **8,361** | **Goal: under 1,500** |

Some of this was written only days ago. It showed what the design needs. It is still right to
let it go.

## What stays

| Today | Then |
|---|---|
| The loop, the context view, retries, reserve models | The runtime |
| Money meter | The runtime, as the brake for other providers |
| Coding tools, checks after edits, project overview | The coder |
| "Brother" and judges | "Second opinion" and the review step |
| Levels, limits, "the starter gets the report" | The daemon |
| Sessions to ClickHouse, and to a local folder if it is off | The same, for every kind of agent |
| Voice, dashboard | Faces |
| Screen control | Hands |
| Telegram | **Removed**, not used |

## The folders of the code

```
/              the runtime. Stays on top, so projects that use Axon keep working
coder/         tools, instructions, checks for software
house/         the daemon: Docker, git, Tailscale, job folders
faces/         voice, dashboard
hands/         screen control, SSH
images/        Dockerfiles, wrappers, gate settings. No Go code
cmd/axon       puts it together
```

| Folder | May use |
|---|---|
| runtime | Nothing of Axon |
| coder | runtime |
| house | Nothing of Axon. **It does not know what an agent is** |
| faces | runtime, and the web functions of the house |
| hands | Nothing of Axon |
| cmd/axon | Everything |

**One test checks this table and the size of `house/`.** Today the top folder has 23,152 lines,
with the daemon, coding instructions and storage mixed into the runtime. That is the knot to
untie.
