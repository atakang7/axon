# 11 Windows and agents speak ACP

## Why

Every window has its own way of talking to an agent today: VS Code has a bridge,
Voice and the daemon have their own HTTP calls, and Claude Code and Codex each have
a driver. A new window or a new agent means learning another private language.

ACP, the Agent Client Protocol, is the contract coding agents already share. With
one language at the socket, any window can hold any agent, ours or not. It also has
a standard way for an agent to ask "may I?", which the trust pieces need.

Axon already speaks part of it: `axon acp` can start a session and take a prompt.
It can't open an old session yet. This piece makes that the front door instead of a
side door.

How agents talk to each other is the newest and most important part of Axon, so it
is worth being careful here. An agent that calls another agent is simply another
client.

## What we turned down

- **Our own message format.** We would maintain it alone, forever.
- **Bending ACP when something is missing.** It has a place for extras. Use that,
  so that other ACP programs still understand us.

## True when it's done

- VS Code, Terminal and Voice all drive agents through ACP, on one machine.
- A window can list, open and continue a session, stream the work, stop it and
  answer a permission question.
- The trace ID travels with the message, so a job stays one trace.
- Another ACP editor can use Coder, and Axon can run another ACP agent.
- Claude Code and Codex are reached through ACP too, so they need no driver of their
  own.
- The answer to a job comes back over ACP. The separate inbox for results
  (`env/feedback`) has nothing left to do and is gone.
- The other private paths these replace are gone.

## Prove it

Start a job in one window, close it, open the same session in another window and
continue. Then connect a program we didn't write, such as an editor with ACP
support, and do a real job with it.

## Leave alone

What the windows look like. Talking between machines is piece 17.

## Learned

- `acp/` stays standard-library only so `coder`, `daemon`, `terminal`, and `voice` can all speak ACP without circular imports.
- `daemon/feedback` (previously `env/feedback`), WorkCards, `board_cards`, `extension/feedback.js`, and `<pid>.in.json` voice inbox files are gone; daemon jobs, timers, and voice replies travel over `/v1/acp` and local ACP Unix sockets (`acp.DoorPath`).
- Claude Code and Codex now share one `ACPDriver` (`claude-code-acp` / `codex-acp`); Antigravity keeps its HTTP driver since it has no ACP adapter yet.
- When the Claude Code or Codex adapter is missing, the daemon asks you before `npx` downloads it. No answer means it stays out.
