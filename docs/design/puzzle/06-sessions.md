# 06 The sessions bridge

## Why

The session is the agent's state, and state is the leash. If you have the session
you can stop an agent, move it, look at it or continue it tomorrow on another
machine. If you lose it, you lose the agent.

Today a session writes its own files. The loop and the disk are glued together, so
an agent can only be continued where its files are. ClickHouse can already get a
copy of finished runs, which is good for looking back and useless for continuing.

This is the first bridge because everything leans on it, and it is the only one
that must always be there, even when it only leads to RAM.

## What we turned down

- **One storage interface for everything.** Sessions, memory and traces carry
  different things: "continue here", "find something like this" and "this just
  happened". One interface would fit none of them. They can still end in the same
  database.
- **Other databases.** ClickHouse is what we use.
- **Making the database a must.** An agent must not die because the database is
  away for a minute, and a small agent shouldn't need one.

## True when it's done

- The runtime saves and loads through a small socket, and has no file or database
  code for sessions.
- ClickHouse is where sessions live. When it can't be reached, the agent keeps
  working from the local copy and catches up later.
- A session started on one machine continues on another.
- A killed agent continues from its last finished step.
- Sessions that exist today still open.
- A session that can't be read is reported and kept, and is never quietly replaced
  by an empty one.

## Prove it

- Kill the agent in the middle of a tool call and start it again. Nothing that was
  finished is lost, and nothing is done twice.
- Turn the database off in the middle of a job. The job ends well, and the session
  is complete once the database is back.
- Open the same session on two machines at once. One of them is told, and neither
  overwrites the other without a word.

ClickHouse is made for adding and not for changing a row in place. A design that
adds what happened will feel natural, and one that rewrites the session each time
will fight it.

## Leave alone

What a session contains, and how the context is pruned.

## Learned

The local file is what the agent works from; the database gets each new version
added behind it and never holds the agent up. The local note of which version was
last seen in the database is what tells "older here" from "changed on both sides".
A run that ends while the database is behind hands the rest to a small process of
its own (`axon sessions-put`). The bug that hid all this in tests: your own
`records: clickhouse:` address was quietly replaced by the default one.
