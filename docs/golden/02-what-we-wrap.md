# 2. What we wrap

[Contents](README.md) · Before: [Why](01-why.md) · Next: [One order](03-one-order.md)

**Every feature is an existing tool plus a little glue. If a feature needs a big program of our
own, the feature is wrong or we have not looked hard enough.**

| You want | Already does it | Our glue |
|---|---|---|
| A closed place for each program | Docker | One Compose file per job. That is a text file listing what Docker should run |
| Limits on memory, processor, processes | Docker | Three lines in that file |
| A database beside the job | Docker Compose | A few lines in that file |
| Start again after a crash | Docker, `restart: on-failure:3` | One line |
| Notice a silent agent | Docker health check | One line: did anything in its folder change? |
| List, stop, pause, read output | `docker ps`, `stop`, `pause`, `logs` | Nicer names |
| Allow only some internet addresses | Squid, a proxy used since 1996 | A list of names |
| Keep keys away from the agent | NGINX, a common web server | Four lines that add the key |
| A hard money limit per job | OpenRouter: a key with a limit in dollars | Make a key, delete it afterwards |
| Same files on every machine, undo, no lost edits | git | A few commands in the right order |
| A second copy on another machine | git: one push, two addresses | Two settings |
| Nobody can erase history | git: refuse deletes and rewrites | Two settings |
| Messages between agent and house | Files in a folder | A small script |
| All sessions of all machines in one place | ClickHouse on the LAB, as today | Send the diary there. If it does not answer, keep it here and send it later |
| Memory | Text files, and `grep` to search them | A folder |
| Machines find each other, private connection | Tailscale | Its ready-made container |
| Who is calling, and a safe web address for the phone | Tailscale Serve | Read one line of each request |
| Microphone on every device | The browser | A page |
| Windows and Mac programs | SSH, part of both systems | Permission per job |

## What we do write

| Part | Size | Exists today? |
|---|---|---|
| **Daemon:** turns "start a tester on the PC" into the commands above | Goal: under 1,500 lines | Its forerunners have 8,361 |
| **Runtime and coder** | | Yes, needs sorting |
| **Wrappers** for Claude Code, Codex, Antigravity | A script each | In another form |
| **Dashboard and voice** | | Yes |

**The size of the daemon is a rule, not a hope.** A test fails when it grows past its limit.
Then something must go, or someone must explain why no existing tool can do it.

## How a tool may enter this list

1. It is widely used, free, and still maintained.
2. It is used in **one place** of our code, so it can be replaced.
3. We use it as it is. No changed copies.

## What this costs

- We live with how these tools behave. Example: Docker's disk limit does not work everywhere.
  We tell you instead of building our own.
- Starting a job starts three small containers, not one. Together that took 1.4 seconds.
