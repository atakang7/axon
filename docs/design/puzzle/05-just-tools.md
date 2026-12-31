# 05 Memory, Brother and Judge are just tools

## Why

These look special. Brother and Judge watch the work, and memory brings back
things you said last month. So they grew into the loop with their own paths, and a
new kind of part appeared that nobody had a clear name for.

But each is something an agent can call that gives an answer back. That is a tool.
The only unusual thing is that they may also call themselves at a certain moment:
Judge when the agent is about to finish, memory when something new comes up. So a
tool may have a `when`. That one small idea replaces a whole kind of part.

Sessions are different, and it's worth seeing why. An agent without memory is
still an agent. An agent that forgets the sentence before this one is not. So
sessions are always there, and memory is something you add.

Goal, which keeps an agent on its target, is one of them too.

## What we turned down

- **"Watchers" as their own kind.** We tried the word, and it was only a tool with
  a `when`.
- **Removing Brother and Judge.** They are good tools and they stay. They just stop
  being part of the heart.

## True when it's done

- Memory, Brother, Judge and Goal are listed under `tools`, and the loop has no code that
  knows any of them by name.
- `off`, or not listed, means no model call, no cost and no line in the prompt.
- Their limits, such as how many times Judge may be called, are their own settings.
- They use the same moments as nudges, so there is one list of moments and not two.

## Prove it

Run the same job with each one on and off. When it's off, the trace has no call
from it. When it's on, it does what it does today. Then give Judge a different
`when` in the file and see it move.

## Leave alone

How Brother and Judge judge, and what memory decides is worth keeping. Where memory
is stored is piece 07.

## Learned

"About to finish unchecked" and "with failing check" belong to Goal: it is the tool
that knows a file changed and nothing ran, so nudges at those two moments need
`goal:` in the list. Coder's file lists `memory: off`, because memory was already
off. Brother and Judge still arrive over MCP; the file only says whether they may.
Memory opens from its own `path` setting, which is where piece 07 plugs in.
