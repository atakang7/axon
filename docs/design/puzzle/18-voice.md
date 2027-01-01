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
