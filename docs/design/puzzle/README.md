# The Axon puzzle

This is the design Axon is moving to, and the reasons that led to it. It is
written for whoever builds it, human or agent.

There are no how-to steps here on purpose. A how-to is wrong the first time the
code looks different from what its writer remembered. A reason still holds. So
each piece tells you why it exists and how to know it is right, and leaves the
way there to you.

Where an older document in this repo disagrees with this folder, this folder
wins.

## The ideal

**You write down an agent in one file, give it to the runtime, and it lives.**

That is the whole of Axon. The file is `axon.yaml`. It holds the instructions,
the model, the tools, the nudges, where things are stored and what the agent may
touch. The runtime takes the file and runs the loop: ask the model, do what it
says, remember, repeat.

A coding agent, a voice agent, a reviewer and an agent with no tools that only
answers in one sentence are the same runtime with a different file. Everything
except the loop is a puzzle piece you pick up and put on, or leave in the box.
Nothing is forced.

```yaml
kind: agent
name: coder
version: 2
instructions: coder.md

model:
  use: openrouter
  model: your-favourite
  web_search: on              # OpenRouter's own button

tools:                        # listed means allowed
  read:
  write:
  shell:
  judge: { when: about to finish, max_calls: 10 }
  brother: off                # listed, but off

nudges:
  - when: edit failed twice
    say: Stop guessing. Read the file again.

storage:                      # three bridges, one database is fine
  sessions: { use: clickhouse }
  memory:   { use: clickhouse }
  traces:   { use: clickhouse, keep: forever }

sandbox:
  internet: on
  folders: { project: write, shared: read }
  outside: off                # the rest of the PC
```

This is a picture of the idea. The piece that builds a part settles its exact
fields.

## Why it has this shape

**An agent is hard to hold on a leash. State is the leash.** A model never
answers the same way twice, so you can't control an agent by predicting it. You
control it by always knowing exactly what it is, what it said, what it did and
what it may do. That is why the agent is a file, the session is stored, every
call is traced and every permission is written down. When something here looks
like bookkeeping, it is the leash.

**The heart should almost never change.** Models, databases, networks and
windows change every month. The loop doesn't. When they are mixed, each outside
change is surgery on the heart. So the runtime has sockets and knows nothing
about who is plugged in.

**A thing should be seen for what it is.** Axon grew parts its own owner could no
longer explain, and we deleted them. A part earns its place when one short
sentence says what it is. The names below are part of the design for that reason.

**Model output is paid for and never comes back.** A normal log line is cheap,
because you can run the program again. What a model said is gone once it is lost.
So sessions and traces are treated like recordings, not like logs.

**Agents get tricked.** They read web pages and files written by strangers, and
they hold a shell. We assume a trick will work one day, and make sure little is
in reach when it does. Safety comes from what is in the room, never from what the
instructions ask the agent not to do.

**One way for everyone.** Apps, agents and machines join, prove who they are and
get permission in the same way. A special case for one of them is a patch, and
patches are where the holes are.

## Only what we use

We build for what Axon runs on today:

| For | We use |
|---|---|
| Models | OpenRouter |
| Storage | ClickHouse, as the whole database |
| The road between machines | Tailscale |

A socket exists where our own design needs one. It is public, so other people can
plug in what they like, but we build and test our own plug only. A second plug
that nobody here uses is a reason to say no.

Local files and RAM are not extra databases. A machine without the database must
still be able to run an agent, as it does now.

## The words

One word means one thing, in the code, the files and the windows.

| Word | Meaning |
|---|---|
| **Runtime** | The loop and its sockets. |
| **Agent** | What an `axon.yaml` becomes when the runtime runs it. |
| **Tool** | Something the agent can do. Memory, Brother and Judge are tools. |
| **Nudge** | "When this happens, say that." Written in the manifest. |
| **Plug** | Code that fits a socket: OpenRouter, ClickHouse. |
| **Manifest** | The file that says what an agent, app or machine is and may do. |
| **Session** | What was said, and where one agent is now. |
| **Trace** | Who called whom for one request, across all agents. |
| **Span** | One call inside a trace. |
| **Log** | Whether a program itself is healthy. |
| **Sandbox** | The room the agent's tools work in. |
| **Daemon** | The always-on program on a machine. It keeps the door. |
| **Hub** | The daemon that also keeps the manifests and signatures. |
| **Pass** | A short-lived signed note saying who may do what, where. |

| Name | What it is |
|---|---|
| **Axon Runtime** | the loop |
| **Axon Coder** | the coding agent |
| **Axon Voice** | the voice window |
| **Axon Web Embed** | the web component used in VS Code and other pages |
| **Axon Terminal** | the terminal window |
| **Axon Chrome Tools** | the extension that gives agents your real Chrome |
| **Axon Daemon** | the always-on program |
| **Axon Hub** | the daemon that keeps the manifests |
| **Axon Mobile** | the controlling window, not built yet |
| **Axon Bench** | the test bench |

Where a real standard already has a word or a format, use theirs: ACP between
windows and agents, MCP for outside tools, OpenTelemetry for traces.

## Working on a piece

1. **Take one piece, finish it, stop.** The first unticked one below. The next
   piece depends on what the code looks like after this one, so starting it early
   means building on a guess.
2. **Look before you believe.** Each piece says what we saw in v2.17.192. The code
   may have moved since. Trust the code for facts and the piece for reasons.
3. **Show the reason failing first.** Write the test under *Prove it* and watch it
   fail on the code you found. A test that was never red proves nothing. Use the
   real thing, not a mock of it.
4. **Axon works after every piece.** Whatever a person can do today they can still
   do, unless the piece says that it goes. Existing settings and sessions keep
   loading.
5. **Replace, then remove.** A piece is not done while the old way is still there
   beside the new one. Two ways is how the parts nobody could explain came to be.
6. **If the reason breaks, stop and ask.** When you find that a reason here is
   wrong, or that a piece only fits by bending another one, say so. The design can
   change. It shouldn't change quietly.

This repo is public. Keep machine names, addresses and personal details out of
it.

When a piece is done, tick it here in the same commit and add one line to the
piece on anything you learned that the next one needs.

## The pieces

The order matters. First the heart gets clean, then it gets its bridges, then the
windows speak one language, then the room, then trust between machines.

**The heart**

- [x] [01 The runtime doesn't know OpenRouter](01-openrouter.md)
- [x] [02 The runtime doesn't know the network](02-network.md)
- [x] [03 One axon.yaml is the agent](03-axon-yaml.md)
- [x] [04 Nudges are written, not coded](04-nudges.md)
- [x] [05 Memory, Brother and Judge are just tools](05-just-tools.md)

**The bridges**

- [x] [06 The sessions bridge](06-sessions.md)
- [x] [07 The memory bridge](07-memory.md)
- [x] [08 The traces bridge](08-traces.md)
- [x] [09 The programs keep a small log](09-log.md)

**The windows**

- [x] [10 Every part has its own place and name](10-places.md)
- [x] [11 Windows and agents speak ACP](11-acp.md)

**The room**

- [x] [12 Test: the sandbox and the shared drive](12-sandbox-test.md)
- [x] [13 Tools work inside a sandbox](13-sandbox.md)

**Trust**

- [x] [14 Every machine has its own key](14-keys.md)
- [x] [15 The Hub, and one way to join](15-hub.md)
- [x] [16 Free, ask or never](16-permission.md)
- [x] [17 ACP between machines](17-acp-between-machines.md)
- [x] [18 Voice only reads and sends](18-voice.md)
- [x] [19 Agents have versions](19-versions.md)
- [x] [20 Axon Mobile](20-mobile.md)

**One process**

- [x] [21 One process, many windows](21-one-process.md)
- [ ] [22 Truly apart](22-apart.md)
