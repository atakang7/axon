# 17 ACP between machines

## Why

Piece 11 gave windows and agents one language on one machine. You want to say
something on one device and have it done on another, and it should feel the same. If
crossing to another machine needs a second language, everything built on the first one
is built twice.

ACP is only finished for two programs on one machine. The
[remote version](https://agentclientprotocol.com/rfds/streamable-http-websocket-transport)
is still being written. We don't have to wait for it: both ends speak normal
one-machine ACP to their own daemon, and the daemons carry the messages between them.
Neither end knows there was a trip. When the official version is finished, only the
middle changes.

This doesn't work today, so **test it before you build it.** The part that breaks is
not the sending. It is the line that drops for two seconds in the middle of a job.

## What we turned down

- **Agents connecting to each other directly.** Then every agent needs addresses and
  keys, and we decided that agents have neither.
- **A message queue.** Two daemons that remember what was delivered are enough.

## True when it's done

- A window on one machine uses an agent on another exactly as if it were local.
- Permission questions travel back to you, and the answer travels to the agent.
- After a dropped line nothing is lost and nothing is done twice.
- Sending to an agent that isn't running starts it from its signed manifest.
- One request across two machines is one trace.
- The old private calls between daemons that this replaces are gone.

## Prove it

Send a job from one device to Coder on another. Cut the network while it works, once
during an answer and once while a permission question is open, and bring it back. The
session on both sides is the same, and each command ran once. Then do it again with
the receiving daemon restarted in the middle.

## Leave alone

The ACP messages themselves.

## Learned

- `daemon/relay` carries standard ACP messages between daemons with `MsgID` deduplication (nothing runs twice on retry), sequence-numbered SSE event replay (`?after=<seq>`, nothing lost across reconnects), permission question/answer forwarding, traceparent propagation, and lazy agent startup from signed `hub.Manifest`s.
