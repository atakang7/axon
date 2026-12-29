# 3. One order, start to end

[Contents](README.md) · Before: [What we wrap](02-what-we-wrap.md) · Next: [The box](04-box.md)

You are on the sofa and say to your phone:

> "Finish the shop. Let Claude Code do the design. Test it on the PC."

| | What happens | What does it | If it dies right here |
|---|---|---|---|
| 1 | Your words become an order: project `shop`, the text, your limits | Voice | You hear nothing back, so you say it again |
| 2 | The daemon on the LAB makes the folder `jobs/shop-boss`. Now the order is accepted | A folder | It exists, so it is started after the restart |
| 3 | An exact version of the shop is copied into the job | git | Copied again |
| 4 | A key worth $5 is made | OpenRouter | Made again, the old one is deleted |
| 5 | Box and gate are started | Docker Compose | The same command completes what is missing |
| 6 | An Axon agent, which you call "boss", reads the order and plans | Runtime, in the box | Docker starts it again, it reads its diary |
| 7 | It writes a request: "start a designer, Claude Code, $2" | A file in the mailbox | The file is still there |
| 8 | Claude Code works in its own box on its own copy, and hands back a version | Docker, git | Boss gets "failed" and decides |
| 9 | Boss joins that version into its own | git | Both versions are still there |
| 10 | Boss asks for the tests on the PC, for exactly this version | Tailscale, then the same as 2 to 5 | If the PC is off, boss is told at once |
| 11 | Boss says done. A fresh box runs the checks again | Docker | Runs again |
| 12 | You get the report: what changed, a picture, a link to try, the cost | Dashboard | It stays in the job's folder until you have seen it |
| 13 | You say "publish it". You see exactly what will happen, and tap | Dashboard | Nothing happens without the tap |

## The parts and what connects them

| Part | How many | Its one job | Talks only to |
|---|---|---|---|
| Face | Any | Understand you, show you things | Daemon |
| Daemon | One per machine | Turn requests into Docker and git commands | Docker, git, other daemons |
| Gate | One per job | Add keys, allow addresses | Its box, the internet |
| Box | One per job | Run one program | Its gate and its mailbox |
| Home | One per project | Keep every version | Daemon |

**Why this is loosely coupled:** every row knows only its neighbour, and they talk through
files, web requests and git. You can replace the voice, the agent or the model without
touching another row.
