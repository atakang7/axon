# 2. What we wrap

[Contents](README.md) · Before: [Why](01-why.md) · Next: [One order](03-one-order.md)

**Every feature is an existing tool plus a little glue.** If a feature needs a big program of our
own, we drop the feature.

| You want | Already does it | Our glue |
|---|---|---|
| A closed place for each program, with limits | Docker | One fixed text file (Compose) with a few blanks to fill |
| Agents on other machines | Docker, controlled over SSH | The name of the machine |
| A private way to those machines, from anywhere | Tailscale | Its ready-made container |
| Never lose or double an order | SQLite, a database in one file | One table, one row per job |
| Hide the key, allow only model questions | NGINX, a common web server | 20 lines of settings |
| A hard money limit per job | OpenRouter: a key with a limit in dollars | Make a key, delete it afterwards |
| Package downloads from allowed sites only | Squid, a common proxy | A list of names |
| Ready tools in every box, the same each time | Docker images | One command: `docker commit` |
| No lost edits, undo, exact versions | git | A few commands in the right order |
| Agents talking to the house | Text output and text files | A script of 5 lines |
| Memory and settings | Text files in git, searched with `grep` | A folder |
| History of everything | ClickHouse, as today | Send the lines there |
| Backup | restic, a common backup tool | One command after each change |
| Who is calling, and a safe address for the phone | Tailscale Serve | Read one line of each request |
| Microphone and speaker on every device | The browser | A page |

## What we do write

| Part | Exists today? |
|---|---|
| **`axon` on the LAB:** the small program that decides and gives commands | Must be written, about 2,000 lines |
| **Runtime and coder** | Yes, needs sorting |
| **Wrappers** for Claude Code, Codex, Antigravity: a script each | In another form |
| **Dashboard and voice** | Yes |

2,000 lines is an estimate, not a promise. For comparison: what it replaces has 8,361. What
keeps it small is not a line limit but this list of its duties. **A new duty needs an old one to
go, or your yes:**

> keep the book · make and remove boxes · bring versions in and out · make and delete keys ·
> answer requests from boxes · answer the faces · send history and backup

## What we decided not to have

A plan is also what it leaves out. Each of these was in an earlier version:

| Left out | What you lose |
|---|---|
| A brain on every machine | When the LAB is off, no new orders. Running jobs finish |
| Moving a running job | You start it again elsewhere from its last version |
| Project files that describe their own box | You approve each project's tools once |
| Open web for agents that see your project | A separate web agent reads for them |
| Screen and mouse control, building Windows and Mac programs | Not in this plan. Can come later as its own project |
