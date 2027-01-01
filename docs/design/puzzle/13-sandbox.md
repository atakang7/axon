# 13 Tools work inside a sandbox

## Why

Today an agent works in your whole house. We could put "don't touch" stickers on
things, and we thought about that first. But you always forget one sticker.

So we turn it around. The agent gets an empty room, and only what you carry in is
there. Your keys and other projects can't be stolen, because they were never in the
room. There is nothing to forget.

**Only the tools go in the room. The loop stays outside.** The loop holds the key
to the model. If it were inside, the key would be inside too, and turning the
internet off would cut the agent from its own brain.

Every switch is yours and is in `axon.yaml`: internet, folders, secrets, screen,
time, and the rest of the PC.

**The internet starts open.** Installing packages and reading documents is daily
work, and an agent that asks each time teaches you to say yes without looking. What
starts closed is what would hurt: secrets, your other devices, your real Chrome and
the rest of your PC. That way a tricked agent has a way out but little to carry.

## What we turned down

- **Rules about commands**, such as a list of forbidden words. A shell can say the
  same thing in a thousand ways.
- **A sandbox for the whole agent.** See above: the model key would be in there.
- **Falling back to no sandbox when it can't start.** Then the wall is only there on
  good days.

## True when it's done

- Whatever the model can set in motion stays in the room: commands, background jobs,
  programs that a command starts, and tools you wrote yourself.
- The tools that read and write files see the same room as the shell. Otherwise
  `read` opens what `shell` can't.
- `internet: off` is off for every tool, and also for web tools that run outside the
  room.
- The agent works on its own copy of the project. From the shared drive it gets its
  own project's folder only, to read unless the file says otherwise.
- Two agents on one project never write in the same folder. Git brings their copies
  together.
- A secret is named in the file. The daemon adds its value on the way out, so it never
  appears in the room, the session or the trace.
- If the sandbox can't start, the command doesn't run and the reason is clear.
- The runtime knows only "run this" and not what a sandbox is.

## Prove it

Play the tricked agent. From inside, try to reach the model key, a file in the home
folder, the project next door, another device, the clipboard and the daemon on the same
machine, through every tool that could do it. Each attempt fails. Then do a normal
day's work on a real project, including installing a package and running its tests, and
notice nothing.

## Leave alone

What the tools are called and how the agent uses them. The agent shouldn't notice
the room, only its walls.

## Learned

- `runtime` stays sandbox-agnostic through `axon.CommandRunner` (`Run`, `AllowPath`, `InternetAllowed`) attached to `Config.Runner` / `Session`; `plug/sandbox` implements the Windows AppContainer room, Unix room, `PrepareCopy` isolated worktrees, and `SecretTransport` outbound secret injection.
