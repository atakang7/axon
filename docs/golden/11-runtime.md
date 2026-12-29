# 11. The runtime

[Contents](README.md) · Before: [Memory and history](10-memory.md) · Next: [The coder](12-coder.md)

**The runtime is the engine of an Axon agent: ask the model, do what it wants, repeat, until it
is done or a limit is reached.** It knows no job, no house, no Docker and no Tailscale.

**The test for every line in it:** could a cooking agent use it unchanged? If not, it belongs in
the layer above.

It is a Go library and mostly exists. Another project can use it alone, without a house.

## What you put in

| Part | The question it answers | Example |
|---|---|---|
| Instructions | Who is it? | "You review security" |
| Models | What thinks? | One, and others as a reserve |
| Tools | What can it do? | Read a file, run a command |
| Checks | When is it really done? | "The tests pass" |
| Diary | Where does it write its steps? | A file, and lines of text |
| Limits | When must it stop? | Steps, time, money |
| Watcher | Who wants to know? | A screen |

```go
agent, err := axon.New(axon.Config{
    Instructions: text,
    Models:       []axon.Model{first, reserve},
    Tools:        tools,
    Checks:       checks,
    Diary:        "/home/axon/diary",
    Limits:       limits,
    OnEvent:      watch,
})
result, err := agent.Do(ctx, "make the login page darker")
```

Everything comes in here. The runtime reads no environment variable and no settings file by
itself, and sends nothing anywhere except to the model.

## The loop

```
write the order in the diary
repeat:
    a limit is reached?            write a handover, return "stopped at a limit"
    a new message came in?         write it in the diary
    build what the model will see  from the diary
    ask the model
    write the answer in the diary
    it wants tools?                for each: write "starting", do it, write the result
    it wants to finish?            run the checks
                                       all good   return the result
                                       not good   give it the reasons, go on
```

**Everything is written before the next thing happens.** The diary is a text file with one step
per line, only ever added to. The same lines are printed, so the house sees them. So the agent can be cut off at any line and go on from there.

## What the model sees

The diary keeps everything. What the model sees is **built from it fresh each time**, and must
fit:

1. **The fixed beginning:** instructions, tools, facts. It never changes during a job, because
   providers charge much less for a beginning they have seen before.
2. **Every order you gave**, word for word, and what is still open. Shortened last. If the orders
   alone no longer fit, it stops and says so.
3. **Notes** the agent made for itself: decisions, dead ends, what it changed.
4. **The latest steps**, complete.
5. **Older steps, shortened.** A long result becomes one line that says where to read it again.

Nothing is lost, only out of sight. The agent can `grep` its own diary.

## Tools

- Tools that only look can run at the same time. Tools that change something run one by one.
- **A tool's error is an answer**, not a crash. The model reads it and tries something else.
- Long results are cut, with a note on how to get the rest.
- **MCP**, the common standard for tools, is supported, so existing tools need no code from us.

## When the model misbehaves

| | |
|---|---|
| Too many requests, lost connection | Wait, then again, with longer pauses |
| Request too long | Shorten more, once, then again |
| The model is down | Take the next one in the list, and say so |
| It calls a tool with wrong input | It gets the error and the correct form |
| It does the same thing three times | It is told. If it goes on, the job ends as "stuck" |
| It wants to finish and the same check fails three times | It ends honestly as "not done", with the reason |

## After being cut off

| Last line in the diary | What it does |
|---|---|
| An answer without tools | Goes on to the checks |
| "Starting" a tool that only looks | Does it again |
| "Starting" a tool that changes something | Tells the model: "result unknown, look first" |

## How it ends

Exactly one of: **done**, **not done** (with the reason), **stopped at a limit** (with a
handover), **asking**, **stopped by you**. It never says done when a check failed.

## Limitations

- The runtime makes a weak model more reliable, not clever.
- Shortening can hide something that mattered. The agent can look it up, but must think of it.
- Checks are only as good as whoever wrote them, and they run inside the box. The one that counts
  runs [outside](12-coder.md#proof).
