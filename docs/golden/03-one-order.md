# 3. One order, start to end

[Contents](README.md) · Before: [What we wrap](02-what-we-wrap.md) · Next: [The box](04-box.md)

You are on the sofa and say to your phone:

> "Finish the shop. Let Claude Code do the design. Test it on the PC."

| | What happens | With |
|---|---|---|
| 1 | Your words become an order: project `shop`, the text, at most $5 | Voice |
| 2 | The LAB writes the order in the book. **Now it is accepted** | SQLite |
| 3 | It takes the exact version of the shop, and a tool image that fits | git, Docker |
| 4 | It makes a key worth $2 of the $5, a box and a gate, and starts them | OpenRouter, Docker |
| 5 | An Axon agent, which you call "boss", reads the order and plans | Runtime |
| 6 | It writes a line: "start designer, with Claude Code, $1" | Text |
| 7 | The LAB checks boss's rights and starts a second box. Claude Code works on its own copy | Same as 2 to 4 |
| 8 | The designer's version comes home. Boss gets it and joins it with its own | git |
| 9 | Boss writes: "start check on the PC: `make test`". The version is sent there and tested | Docker over SSH |
| 10 | Boss says done. The LAB runs the project's checks once more, in a fresh box | Docker |
| 11 | You get the report: what changed, a picture, the checks, the cost | Dashboard |
| 12 | You press accept. The main line of the shop moves, the backup runs | git, restic |
| 13 | You say "publish it", see exactly what goes where, and tap | [Publishing](15-running.md#publish) |

If anything dies between two rows, the LAB reads the book, looks at what Docker has, and does
only what is missing. See [the LAB](08-lab.md#after-a-crash).

## The parts

| Part | Where | Its one job | Must never |
|---|---|---|---|
| Face | Your devices | Understand you, show you things | Touch Docker or files |
| `axon` | LAB | Decide, write down, give commands | Think, or run anything an agent wrote |
| Box | LAB or any machine | Run one program | Have keys or internet |
| Gate | Beside each box | Add the key, refuse the rest | Know what the job is about |
| Home | LAB | Keep every version of a project | Be reachable by a box |

**Why this is loosely coupled:** between the parts there is only text, git versions and Docker
commands. You can replace the voice, the agent, the model or a machine without touching the rest.
