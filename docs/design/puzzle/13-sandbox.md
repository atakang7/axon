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

- Older Windows does not let Git run inside an AppContainer. `copy` then says so when the agent starts, before any work is done.
- The runtime's seam is `Config.Runner` (`runtime/runner.go`): wrap this program, give
  me a shell, may I touch this path. Every road a program starts on goes through it:
  commands, background jobs, MCP servers, syntax checks, screenshots. `plug/sandbox` is
  the room behind it: AppContainer on Windows, bubblewrap on Linux, `sandbox-exec` on
  macOS.
- The project is always in the room, to write in. `folders:` adds more, and
  `project: read` or `project: off` is how you say otherwise.
- One `sandbox:` block in `axon.yaml` turns the room on. Coder has none yet, so it still
  works in the open.
- `copy: on` gives the agent its own Git copy of the project. Changes you haven't
  committed stay behind in your folder.
- On Windows the shell in the room is PowerShell, because Git Bash can't start in an
  AppContainer. PowerShell wants to look at every folder up to `C:\`, which the room
  hides, so `plug/sandbox/windows.go` gives it the project as a drive and its own `cd`,
  `mv` and `rm`.
- Windows writes a permission on every file, a minute for a very big folder. So each
  folder gets one lasting lock, and a room only carries its key: slow the first time,
  instant after. The lock lets nobody else in.
- Programs installed in your user folder (Python, often) need a `folders:` line with
  `read`. Node in `C:\Program Files\nodejs` is invisible until an administrator lets app
  packages read that folder.
- `screenshot` needs `screen: on`, and the agent refuses to start without it.
- `internet: off` also turns off OpenRouter's web search, which runs outside the room.
- The internet is a door, not the machine's network. On Linux and macOS a proxy outside the
  room (`plug/sandbox/proxy.go`) is the only way out, and it goes nowhere near home: not to
  localhost, the local network, a VPN or a cloud's metadata address. On Linux the room has its
  own empty network, as in Codex and Anthropic's sandbox-runtime; on macOS only the proxy's
  port is open. A program that ignores `https_proxy`, such as ssh, has no internet there.

Still open:

- **Secrets by name.** `sandbox.secrets` is refused with a clear error for now. The room
  never sees your keys, so nothing leaks; it just can't use one either.
- **Git hooks.** An agent in your real folder can leave a hook in `.git/hooks` that runs
  when *you* commit. `copy: on` avoids it.
- An agent with a sandbox cannot change its own `axon.yaml`, its instructions, or the
  project's git hooks and git config. Otherwise it could open its own room for the next start.
- Windows ignores "deny" lines for an AppContainer. So the write right is taken off those
  files instead, and put back in place at every command (`plug/sandbox/locked_windows.go`).
- Copying to and from another machine obeys the same folders as the agent's file tools,
  and a command run there cannot bring back a changed `axon.yaml`.
- The agent is told all this in its instructions, so it asks you instead of trying.
- Left open: `outside: on` opens everything, `axon.yaml` too. Where a project has no
  `axon.yaml` or no `.git` yet, a shell can still create one. On Windows, a file you replace
  while the agent works is locked again at its next command.
