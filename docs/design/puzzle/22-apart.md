# 22 Truly apart

## Why

Piece 21 gave every agent its own process. The code is still tied together: Terminal
uses Coder's packages, Voice builds an agent inside itself, and Desktop opens the
Hub's files. Change one piece and another can break, so nobody can work on one
without knowing them all.

Apart means you can change, replace, release or delete a piece while knowing only
the contract.

## The pieces

| Piece | Its one job | May use |
|---|---|---|
| `acp/` the contract | the messages, and the way to this machine's door | nothing |
| `apps/` | show and send | the contract |
| `daemon/` | start agents, keep keys and permission, reach other machines | the contract |
| `agents/` | one `axon.yaml` each, with its tools | runtime, plugs, the contract |
| `runtime/` | only the loop | nothing |
| `plugs/` | a model, a store, a sandbox | the runtime's sockets |
| `tools/` | Chrome and the PC helper, offered over MCP | the contract |
| `launcher/` | the `axon` command: start, update and open the rest | the contract |

Messages go up as ACP and tools go down as MCP. There is no third way.

## What the first drawing missed

1. **Apps speak two languages.** Beside ACP they call the daemon's own routes for
   questions, rules, agents and members. Those become part of the contract.
2. **Keys.** An app proves who it is with the daemon's key code. Knocking on the door
   belongs to the contract; deciding who may enter stays in the daemon.
3. **Files are links too.** Desktop opens the Hub's folder, and the daemon and every
   agent write into Voice's. A piece reads only files it wrote itself.
4. **So are environment variables.** A piece documents the ones it reads. No piece
   sets one for another, except the program that starts it.
5. **Desktop looks for other machines by itself.** It asks its own daemon instead.
6. **Every app updates itself and starts itself at login.** The launcher does both, once.
7. **Two parts had no home.** Chrome hangs off VS Code, and the PC helper sits beside
   everything. Both become tools.
8. **The trace's rows are shared by four pieces.** The runtime owns their shape, and
   the daemon keeps its own state in its own.
9. **Separate versions have to meet.** Both sides say what they can do in
   `initialize`. The contract only grows: a message is added, never changed or removed.

## What we turned down

- **A repo for each piece.** A change to the contract would need several pull requests
  in the right order, and the code would be no further apart.
- **Moving folders first.** It hides the real links under a large diff. Cut the links,
  then move.
- **One shared helper package.** That is how `internal/` grew. A few lines written
  twice cost less than a link between two pieces.

## The moves

One at a time. Axon works after each, and the old way goes in the same move.
`e2e/parts_test.go` tightens with every one.

- [x] **1. The contract is whole.** Keys, machines, agents, questions, rules, members
  and events have their messages and one client in `acp/`.
- [x] **2. Mobile and Desktop** use only the contract.
- [x] **3. Terminal** uses only the contract. Models, settings and sessions come from
  the agent, over ACP.
- [x] **4. Voice** is ears and a mouth. Its brain is an agent in its own process.
  Time its replies before and after: it may not get slower.
- [x] **5. Agents are loose from the daemon.** Device tools reach them over MCP, so
  Claude Code and Codex can use them too.
- [x] **6. Chrome and the PC helper** are tools of their own.
- [x] **7. Each piece is its own program,** opened and updated by the launcher.
- [x] **8. `internal/` is gone,** the folders move, and each piece is its own module.

## True when it's done

| Test | Pass |
|---|---|
| Delete | Remove any app's folder: everything else builds and runs. |
| Swap | Claude Code or Codex takes Coder's place: no app changes a line. |
| Alone | Each piece builds and passes its tests with only what its row allows. |
| Crash | Kill any app: the agent works on. Kill an agent: nobody else notices. |
| Version | Release one piece alone. An app from the last release works with today's daemon. |
| One place | A fix inside a piece touches only its folder. |

## Learned

- **1.** The daemon had no door for members or joining, which is why two apps opened
  the Hub's files. Every app call now takes a machine's name or address, and the
  app's own daemon carries it there.
- **2.** Mobile needed nothing but a page, a login and a pass-through. Its member check
  was a second copy of the daemon's, so it went.
- **3.** The agent already told VS Code everything Terminal took from Coder's packages.
  Those messages are in `acp/view` now. One prompt without a screen goes the same way,
  so Terminal has one road to an agent.
- **4.** The line to an agent adds nothing you can hear: a turn takes the same time in
  one process or two. Sharing one settings file was the real knot. Voice keeps which
  agent you picked, the agent keeps how you like to be spoken to, and it says so when
  that changes.
- **5.** The sandbox was the reason these tools lived inside the agent: its walls cut
  the road to the daemon. So they run beside the sandbox and are told its walls, and
  one check in `acp/walls` serves the sandbox and them. Any agent that speaks MCP gets
  them now: `axon tools`.
- **6.** The daemon asks before a job on your screen, so the helper has to say what a job
  is before it does it. That one question is the whole link between them.
- **7.** One program takes releases: the launcher that keeps the daemon. The rest watch
  only their own file and make way when idle. An axon from before this is the launcher
  alone, so the launcher gets each program from its own release on first use, and nobody
  has to install again.
- **8.** With a `go.mod` in each folder Go itself refuses a wrong link, so the walls are a
  short list and no longer a program. Six tests still reached across; what needs two
  pieces to run lives in `e2e/` now.
