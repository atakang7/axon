# 02 The runtime doesn't know the network

## Why

An agent says "run the tests on the laptop". It should never need to know where
the laptop is, how to reach it, or that there is a network at all. If the agent
doesn't need to know, the loop that runs it certainly doesn't.

Today the runtime imports the client that talks to other machines, and the tools
that use it live inside the runtime. So an agent on one computer with no network
still carries all of it, and any change to how machines talk is a change to the
heart.

Reaching another device is a tool like any other. You hand it to an agent, or you
don't.

## What we turned down

- **A network socket in the runtime.** The runtime has no reason to talk to a
  network, so there is nothing to make a socket for. A tool is enough.
- **Teaching the tools about Tailscale.** Tailscale is only the road. The daemon
  knows the road, and the tool asks the daemon.

## True when it's done

- The runtime imports nothing about machines, daemons or networks, and the
  boundary test keeps it that way.
- The device tools are handed to an agent from outside, like any custom tool.
- An agent that isn't given them has no trace of them, in its tools or its prompt.
- An agent that is given them can do everything it can today.

## Prove it

Build a tiny program that uses only the runtime package. It runs an agent, and
nothing about machines is compiled into it. Then run Coder and do a real command,
a file copy and a background job on a second device.

## Leave alone

What the daemon does, and how machines find each other. Those are later pieces.

## Learned

`runtime/mcp.go` was also quietly importing `env/node` just for `BoundedBuffer`, so moving device tools out to `env/tools` (`package envtools`) and replacing that helper locally cut the last `env/*` dependency out of `runtime`. Keeping the `env_*` consecutive-failure breaker inside `env/tools` instead of the runtime loop also keeps `env/client` free of any `runtime` import (satisfying `env/boundaries_test.go`).
