# Mission

The working brief for making Axon a finished ecosystem. Work from this file. It
states what must be true, not a list of steps: when everything known works,
look for what does not. Add what you find to the log at the end.

## The goal

Say "I want this" by voice, from the PC or the phone, without looking at a
screen. It happens. Only the results that matter come back, and giving feedback
is as easy as asking.

Feedback happens where the user already is. Axon says the result in a sentence;
"make it darker" or "ship it" reaches the right agent, from the PC or the
phone. The board is only for looking at a screenshot or a diff when wanted. It
is never a required stop.

That goes for everything in this repo, not only the newest parts.

## The design standard

There is no app, page or agent to think about. There is the user and the thing
they asked for.

- **Say it once.** Axon picks the machine, project and agent. It asks only when
  a wrong guess would be costly.
- **Quiet while working.** It speaks when the work is done or it truly needs
  the user. Never about cards, boards, IDs or its own parts.
- **The result comes to the user.** The changed site opens on the PC they are
  at. If they are out, a picture of it lands on the phone.
- **"It" just works.** "A bit darker", "ship it" and "undo that" mean the last
  thing shown or said, and reach whoever made it.
- **Feedback is built into the paths the user already takes.** One small shared
  piece takes the words and finds who made the thing. Voice, the phone, the
  editor and the changed site are thin plugins on it. Each can be added or
  removed without touching the rest.
- **Replace what does not fit.** An existing piece is not a reason to keep a
  step the user has to think about.

## What "working" means

**Hardware layer.** Axon does not care which OS it is on. Windows, macOS and
Linux each build, pass the tests, and drive their own desktop, audio,
processes, login start and voice. What no real machine has confirmed is listed
as unproven.

**Software layer.** Every feature Axon declares does what it says: commands,
tools, API routes, the board, voice, memory, cycles, the mesh, the extensions.
A declared feature with no test is a gap.

**User layer.** Real use cases, start to finish, work as designed and without
waste. This layer runs long and repeats: a use case that passed once is not
proven. Cover the unhappy paths too: a restart in the middle, a lost machine, a
failed login, two edits at once, speech that is unclear.

## Shape

Modular, clean, loosely coupled. A part knows the interface it needs and
nothing else, and can be tested alone. Prefer what the platform already has.
Remove before adding.

## Efficiency

Measure CPU and time, then fix the largest cost first. Keep the numbers from
before and after. A use case that works but wastes time or tokens is unfinished.

## Limits

- Default models only. Never switch models.
- No paid APIs. Hard cap of 0.30 cents ($0.003) in any hour; at the cap, wait
  for the next hour. Tests use scripted models that run on this machine.
- Pace long runs so the usage limit lasts its full window.
- Do not stop to ask. Keep testing until the usage limit is reached.
- Leave the user's running daemon, data and other programs alone. Test on a
  separate port and config folder.
- Commit and push every change. Release when CI is green.
- Report what failed and what stayed unproven as plainly as what works.

## Log

Newest first: what was tried, what broke, what changed.

- Spent on paid APIs so far: $0.
- The API trusted this machine by address, so any website open in the browser
  could have run commands through it. It now refuses requests from other sites.
- Long titles could end in half a character. Fixed for cards, summaries and diffs.
