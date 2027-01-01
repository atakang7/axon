# Handoff: piece 11 is half built

Delete this file when piece 11 is ticked. Read `README.md` and `11-acp.md` first.

Pieces 01 to 10 are done and released (v2.17.197). Everything below is about 11.

How we work from here, as agreed: build pieces 11 to 20 straight through with
basic tests only. The big integration tests come at the end, together with the
owner. Commit and push each step with Axon working.

## Written

- `acp/`: the language itself, standard library only (`conn.go`, `messages.go`,
  `client.go`). Missing: starting another agent program as a child process.
- `coder/serve/`: the agent's side. Sessions, one turn at a time with a queue,
  several windows on one session, sessions held by another process (`far.go`),
  Axon's extras under `_meta.axon`, `_axon/event`, `_axon/state`, `_axon/<command>`.
- `coder/serve/old.go`: `axon -stdio` is now a translator onto the same server.
  `standard-ui` still starts `axon -stdio`, so keep it until that repo moves.
- VS Code: `extension/chat/runtime-process.js` and `acp-words.js` speak ACP,
  `chat.js` starts `axon -acp`. `extension/bridge/` is gone.
- `scripts/ship.sh` ships `axon.example.yaml` again. v2.17.197 lacks it, and
  `standard-ui`'s Docker image downloads it from the latest release.

## Not checked yet

Passing at the handoff commit: the extension's 85 tests, `go test ./coder/serve .`,
and in `cmd/axon` only the four window tests (`TestAJobOutlivesItsWindow`,
`TestRunACPModeExitsOnEOF`, `TestTwoWindowsShareOneLiveSession`,
`TestASessionMovesFromOneWindowToTheNext`).

- The rest of `cmd/axon`, `runtime` and the other packages since these edits.
- `-stdio` through the translator beyond its start and exit: no turn was tried.
- The extension in a real VS Code window.
- `session/new` with a path that another process holds: now joins it through
  `openFar`; no test.
- No tests for the commands (`models`, `select_model`, `undo`, saved choices).
  The old ones were `extension/bridge/*_test.go`, in git at `daa5fab`.

## Left in piece 11, in this order

1. Voice's requests: `coder/serve` does not answer them yet, the deleted bridge
   did. Use `host.WatchVoice`, `PresenceOf` and `AnswerVoice` as
   `terminal/terminal.go` `serveVoice` does. Until then Voice cannot talk to a
   VS Code chat, so do this before a release.
2. Daemon jobs: keep `control.Manager` and the `ControlPlane` interface, replace
   the routes in `daemon/control/http.go` and `http_client.go` by ACP on one
   endpoint. It must keep working to other machines.
3. Terminal: a client of the same server, in-process over a pipe, as `old.go` is.
4. Voice: job answers come as prompt results. Then remove `daemon/feedback`,
   cards, `board_cards`, `extension/feedback.js` and the inbox files. Timers in
   `voice/desk/timers.go` announce through feedback today and need another way.
5. Claude Code and Codex through their ACP adapters, in place of
   `daemon/runner/claude.go` and `codex.go`. The adapters are not installed:
   downloading them needs the owner's yes. Antigravity has no ACP, its driver stays.
6. Docs: tick `README.md`, add "Learned" to `11-acp.md` (it says `env/feedback`,
   now `daemon/feedback`), the table in `internals/architecture.md`, and the
   allowed imports in `parts_test.go` as terminal, voice and daemon start using `acp`.

## Traps

- An ACP handler must not wait on `Conn.Call` outside a `Later`: it deadlocks.
- `Hangup()` blocks until the agent's output ends, which is after its job.
- A closed window does not stop its job. VS Code sends `session/cancel` first.
- `_meta.axon.path`: a file, `""` for the folder's one session, absent for a new one.
- Reading `agent.Session()` during a turn is a data race.
- `cmd/axon`, the release asset names, `extension/media`,
  `extension/mentor-bridge.cjs` and `chrome-extension` are used by other repos.
- Tests that touch the user's folders must use a temporary home and cache.

## The owner's choices

- Piece 15: which machine is the Hub. Piece 20: which phone system comes first.
