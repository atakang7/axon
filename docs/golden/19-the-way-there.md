# 19. The way there

[Contents](README.md) · Before: [What the reviews changed](18-reviews.md) · Next: [Still open, and words](20-open.md)

## What goes, and what does its work

| Today | Lines | Then |
|---|---|---|
| Agents inside the daemon, their queue and recovery (`internal/control`) | 2,393 | Docker and the book |
| Old daemon, finding machines, copying files (`env*.go`) | 2,220 | Docker over SSH, git |
| New daemon, shared folder, programs by name (`env/`) | 1,546 | Docker, git |
| Fleet (`internal/fleet`) | 1,342 | The same functions, on the book |
| Control of Claude Code, Codex, Antigravity (`internal/runner`) | 860 | A script in each image |
| **Together** | **8,361** | **About 2,000** |

**What stays:** the loop, the context view, retries, the money meter, coding tools, checks after edits,
"brother" as second opinion, voice, dashboard, sessions in ClickHouse. **Removed:** Telegram.

## The folders of the code

| Folder | What | May use |
|---|---|---|
| `/` | The runtime. Stays on top, so projects that use Axon keep working | Nothing of Axon |
| `coder/` | Tools, instructions, checks for software | runtime |
| `lab/` | The clerk: book, Docker, git, keys. **Does not know what an agent is** | Nothing of Axon |
| `faces/` | Voice, dashboard | runtime, and the web functions of the LAB |
| `images/` | Box file, gate and Squid settings, wrappers. No Go code | |
| `cmd/axon` | Puts it together | Everything |

One test checks this table. Today the top folder has 23,152 lines, with the daemon, coding instructions and
storage mixed into the runtime. That is the knot to untie.

## Fix first, in today's code

| Problem | Where |
|---|---|
| A command on another machine overwrites or deletes an edit you made meanwhile, silently | `env_mirror.go` |
| Sessions kept locally while ClickHouse was off are never sent later | `sink.go` |
| A report waiting in line is lost when the daemon crashes | `internal/control/manager.go` |

## The order

**Each step ends with a test on a real machine, not with "the code is written".** Today's version keeps working
until step 4 replaces it.

| | Step | It is finished when |
|---|---|---|
| 1 | **One day on the real machines, before any code.** The box file, the gate, Claude Code and Docker over SSH, by hand | It works from the LAB to the Windows PC, or we know why not and change the plan |
| 2 | **One box**, with gate, tools and text | An Axon agent, Claude Code and a script each do a real job. An attack program tries [every way out](16-security.md#every-way-out-of-a-box) and fails |
| 3 | **The book and the files** | 1,000 random kills and 10 real power cuts, 0 wrong. Two agents and you change one project at once, and nothing is lost |
| 4 | **Teams and proof.** The old way is removed | [The order from chapter 3](03-one-order.md) on the LAB and the PC, and the LAB is unplugged in the middle |
| 5 | **Faces** | A whole day only with the phone |
| 6 | **Publish and backup** | One project goes out. The LAB is rebuilt on another computer from the backup |
| 7 | **A clean runtime**, the coder on top | A cooking agent is built with it, and no line about code is in it. The coder does as well as before |
| 8 | **Memory, and your own agents** | You build one without help, only from chapter 13 |

**Why step 1 first?** It is where the plan is most likely wrong, and the cheapest to find out.
