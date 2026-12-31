# 04 Nudges are written, not coded

## Why

A nudge is a small push at the right moment: "You've failed this edit twice. Stop
guessing and read the file again." They work well, and they're a big part of what
makes one agent feel different from another.

That's why they belong to the agent and not to the loop. Today their words are in
the runtime and so are the rules for when to say them, and most are about code:
failing edits, screenshots, probing commands. A voice agent carries them too.

A nudge is a configuration with two halves, *when* and *say*. The runtime's only
job is to notice moments. What to say about them is the agent's taste.

## What we turned down

- **A small programming language for "when".** It would be powerful, and nobody
  would be able to read it. The runtime offers a short list of moments with plain
  names, and a new moment is added when a real nudge needs it.
- **Making nudges tools.** The agent chooses a tool. A nudge comes to the agent
  without being asked for. That difference is its whole value.

## True when it's done

- No nudge text is left in the runtime.
- Coder's file holds the nudges it has today, and they come at the same moments
  with the same words.
- An agent without nudges gets none.
- Reading the file is enough to know everything an agent may be told, and when.

## Prove it

Replay the same failing situation for each of today's nudges, before and after:
same moment, same words. Then write a new nudge in a file, without touching Go, and
see it arrive.

## Leave alone

The words themselves, and how often each one may repeat.

## Learned

Separating solo-safe moments (e.g. `edit failed twice`, `shell probing`, `clean screenshot`) from review-context moments (e.g. `edit failed twice with brother`, `shell probing with council`, `clean screenshot with review`) keeps Coder's solo runs silent about absent reviewer tools while allowing any custom `axon.yaml` to attach nudges to those exact moments without Go changes. All moments live in one table (`runtime/moments.go`) ready for Piece 05's `when`-triggered tools to share.
