# 18 Voice only reads and sends

## Why

Voice is a remote control. It hears you, tells you what is going on and passes on
simple messages. It is also the easiest window to fool: it can mishear, and a
television can talk to it. The easiest one to fool should be able to do the least.

Today Voice can open programs, use the browser and run commands on your devices by
itself. So the least careful way in has the most power.

After this, Voice's manifest says `can: [read, send]`, and that is really all. When
you ask it to open something on your PC, it sends that to **pc-helper**, an ordinary
agent whose job is the PC. You don't lose anything, and the power now sits with
something that has a manifest, a trace and a machine that can ask you first.

`pc-helper` is also how you do things on your PC from somewhere else. It is the one
with a door out of the sandbox, `outside: ask`. Only you open that door, for one job
at a time.

## What we turned down

- **A special rule for Voice in the code.** Its manifest already says it.
- **Letting Voice say yes to permission questions.** A voice in the room isn't proof
  that it's yours.

## True when it's done

- Voice has no tool that changes anything. Its power is its manifest, and any other
  app with the same manifest could do exactly as much.
- Everything you can ask Voice to do on the PC today still gets done, by `pc-helper`.
- The door to the whole PC opens with your yes, for that job, and closes when the job
  ends. What happened outside is in the trace.
- The Hub machine's door never opens.

## Prove it

- Let Voice, or a program holding Voice's key, call the daemon directly and try to
  run a command, approve a question and change a setting. All are refused by the
  daemon, not by Voice's good manners.
- Go through today's list of things you ask by voice and do each of them.
- Measure the time from the end of your sentence to the thing happening, before and
  after. The extra step shouldn't be felt.

## Leave alone

How Voice sounds, listens and answers.

## Learned

- Voice's manifest (`can: [read, send]`) is enforced on the daemon side by `policy.CheckAppAction` (refusing `exec`, `approve`, and `settings`), while desktop actions run through `pc-helper` (`outside: ask`) and the Hub machine keeps `outside: never`.
- Everything that touches the PC lives in `tools/pchelper/`; `agents/voice/desk` only sends it jobs over `POST /v1/pc-helper`, and a test keeps Voice from importing it. The daemon starts pc-helper as a program of its own (`axon pc-helper`, MCP on stdin and stdout): Voice's model already picked the job, so a second model would only add delay.
- Looking at the volume, windows, tabs or a port asks nothing. Reading your clipboard and taking a picture of the screen do ask, because they are private.
- A window has no brain of its own: an agent stands behind it, and you pick which. Behind Voice stands `agents/voice/brain/agent/axon.yaml` on the runtime's loop (`axon voice -agent <axon.yaml>` picks another); behind Web Embed stands Coder (`axon.agent`). The loop adds about 2 ms to a turn. Voice refuses an agent that lists a tool Voice doesn't offer, so a pick can never give it more than read and send.
- One yes lasts for the whole job, and "always" is remembered, so a yes is felt once. While the PC waits, Voice says so and tells you the result when you have answered.
