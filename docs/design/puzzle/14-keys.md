# 14 Every machine has its own key

## Why

When a machine knocks, the daemon has to know who it is. Today the answer is one
shared token, or being on the same Tailscale network. A shared token can't tell two
machines apart, and to remove one machine you must change all of them. Being on the
network only says where somebody stands, and not who they are.

There is a bigger hole closer by. A call from the same machine needs no token at all
today, and an agent's shell is on the same machine. So being local must not count as
proof either.

A key per machine answers it properly. It makes its own pair, keeps the private half
and gives everyone the public half. To remove a machine you cross out one line, and
nothing else changes.

This is also what frees us from Tailscale without losing it. Tailscale stays our
road, but the lock is ours. If the road changes one day, the lock doesn't.

**Machines get keys, and agents don't.** An agent has a shell and reads pages written
by strangers. A key it can use is a key it can be talked into giving away. Agents
get short passes instead, in piece 16.

## What we turned down

- **Finding machines by searching the network.** Finding is not trusting, and it
  depends on the network. A list of machines you approved works everywhere.
- **Inventing a lock.** Both sides showing a certificate is old, standard and
  already in Go.
- **A key in a normal file.** Agents run as you, so their shell could read it.

## True when it's done

- Two daemons only talk after each has checked the other's key.
- The private key is in the system's own safe, where it can be used but not copied.
- Removing one machine takes one step and touches no other machine.
- The shared token is gone. Being on Tailscale, or on the same machine, opens nothing
  by itself.
- Tailscale's name appears in one place, the plug that knows the road.

## Prove it

- A machine on the same network with no approved key is refused.
- A machine that was removed a moment ago is refused, even with a connection already
  open.
- Two approved machines work together over a plain local network without Tailscale.
- From an agent's shell, try to read the private key, and try to call the daemon on
  its own machine.

## Leave alone

What machines can do for each other once they are in.

## Learned

- `daemon/trust` gives every machine an Ed25519 identity sealed via Windows DPAPI on Windows (0600 on Unix), a one-line-per-peer `List`, and `MTLSAuth` verifying the peer's public key on every request so revocation takes effect immediately even on keep-alive TLS connections.
