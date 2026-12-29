# 13. Build your own agent

[Contents](README.md) · Before: [The coder](12-coder.md) · Next: [Faces](14-faces.md)

**There are four steps on this stair. Take the lowest one that does the job.**

| | You make | You need to know |
|---|---|---|
| 1 | One text file | Your language |
| 2 | A folder with tools and checks | Any programming language |
| 3 | A complete program of your own | Any programming language |
| 4 | A new product on the runtime | Go |

## Step 1: one text file

> "Save an agent called security. It only looks for security problems and never changes files."

This makes `agents/security/AGENT.md`:

```markdown
---
name: security
description: Finds security problems in a project. Changes nothing.
model: strong
work: read
money: 1
---
You look for security problems. For each one say where it is, how it could be
used, and how to close it. You never change files.
```

A few settings on top and plain text below is how other agent tools save theirs as well, so
there is nothing new to learn. From then on: "start security on the shop".

`strong` is a name from your settings, not a brand. When a better model appears, you change one
line for all agents. `work: read` is held by Docker, which connects the
project so that it cannot be written. The numbers are a **ceiling**: a job can get less, never more. When you
install an agent made by someone else, this is what you are shown first.

## Step 2: a folder

```
security/
  AGENT.md
  setup.sh          if it needs special programs, see chapter 6
  tools/            programs it may use
  checks/           programs that decide whether it is done
  cases/            examples to try it on
```

- **A tool is any program.** The agent runs it in the shell like any other. A short text beside it says
  what it is for. Tools that follow MCP, the common standard, work too.
- **A check is any program.** Exit code 0 means good. Otherwise its text tells the agent why not.

## Step 3: your own program

Any image you approve, with any program in it. See
[how a program talks](04-box.md#how-a-program-talks-text-in-text-out). The box, the keys, the money
limit, files and reports come for free. A price watcher and a video renderer are "agents"
to the house as well. They do not need a model.

## Step 4: on the runtime

Use [the runtime](11-runtime.md) as a library in your own product. No house needed.

## Trying it out

`axon try security` talks to it in a box. `axon test security` runs its cases. A **case** is a
small project, an order, and a check of the result:

```
cases/sql-hole/
  work/        a small shop with a hole in it
  order.txt    "Check this project"
  check        passes when the report names login.php
```

Each case is an ordinary job, so testing needs no machinery of its own. Models are never quite
the same twice, so it runs several times and you see "4 of 5", not "passed". Change one thing at
a time, or you will not know what helped.

Saved agents are in git: every change is a version, and a running job keeps the one it started
with.

## Limitations

- A good description cannot give an agent a skill its model does not have.
- Cases show what you thought of. Real use shows the rest: turn each surprise into a case.
