# 07 The memory bridge

## Why

Memory is a tool since piece 05, but it still keeps its own file on one machine. So
what you told an agent on the PC is unknown on the laptop. The point of memory is
that you say something once.

It gets its own bridge because it asks a different question. A session asks "where
were we?". Memory asks "do I know anything like this?". That needs a search by
meaning, not a load by name.

## What we turned down

- **A separate vector database.** ClickHouse can search by similarity, and one
  database is easier to look after than two.
- **Putting memory in the session.** Sessions end. Memory is what stays.

## True when it's done

- The memory tool saves and searches through its own socket. The runtime isn't
  involved, because memory is a tool.
- What one agent learns, another agent of the same person can find, on any machine.
- Memories that exist today are still found.
- With the database away, the agent works on without memory and says so once.

## Prove it

Tell an agent something on one machine. Start a new session on another, ask about
it in different words, and it knows. Then compare the results for a set of real
questions with those from today's store. They should be as good or better.

## Leave alone

What is worth remembering, and when memory speaks up.

## Learned

One row per memory is enough: the newest row is what is known, and nothing is
ever deleted. A machine's old file is only read, so going back is possible. The
memories in use before the move answered 282 real questions with the same
results and scores from both places. A rule an agent concluded by itself is held
back until a second session agrees, so "it knows" is proven with something said
outright.
