# 20 Axon Mobile

## Why

By now everything asks you when it matters, and the question shows up on the machine
where it happens. But you aren't always there, and a job that waits for a yes on an
empty desk is a stuck job.

The phone is always with you and it knows it's you. That makes it the right place for
the most control: see every agent, talk to any of them, say yes or no, and change what
apps, agents and machines may do. Voice has the least power because it is easiest to
fool, and Mobile has the most because it is hardest to.

It is the last piece because it adds nothing to the design. It is one more window with
a manifest, `can: [read, send, approve, settings]`, speaking ACP like the others. If it
needs something special from the Hub or the runtime, an earlier piece is unfinished.
Fix it there.

## What we turned down

- **A control page on the PC.** We had one and removed it. It was a place you had to
  go to. The question should come to you.
- **Showing every setting.** You see everyday things. The rest is there when you look
  for it.

## True when it's done

- A permission question reaches the phone, says in plain words who wants what and
  where, and a tap answers it: once, always or no.
- Always, and any change of settings, asks the phone for your face, finger or code.
- You can see each agent, app and machine, what it may do, and take it back.
- You can start a job on the phone and continue it in VS Code.
- A lost phone is removed like any other member, in one step from another trusted
  device.

## Prove it

Leave the house. Start a real job from the phone, answer its questions there, and come
back to finished work. Then remove the phone at the Hub, and it can do nothing.

## Leave alone

The Hub, the runtime and the other windows.

## Before you start

The owner chooses which phone system comes first, and what it should feel like. Ask.

## Learned

- Built `mobile/` as a zero-framework, <6 KB embedded cross-platform PWA (Android & iOS) with manifest `can: [read, send, approve, settings]`, speaking ACP over `/v1/acp`, receiving permission questions over `/v1/relay/events`, and managing/revoking Hub members via `/v1/hub/members`.
- `daemon/runner/acp.go` also auto-falls back to `npx -y @zed-industries/claude-code-acp` / `npx -y @zed-industries/codex-acp` so ACP adapters set up automatically on demand with no manual machine install.
