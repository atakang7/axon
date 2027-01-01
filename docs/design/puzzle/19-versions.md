# 19 Agents have versions

## Why

Once an agent is a file you'll have many of them, and you'll keep improving them. Then
the questions start. Which Coder did this job? It was better last week, so can I have
that one back? Can I make one that is Coder with a single thing changed?

Docker answered these for programs: a name, a version, and "start from this one". We
want that logic and not Docker itself.

It fits the rest. The Hub already keeps signed manifests, and a signed one can't
change, so each change is a new version by nature. The trace says which version did
the work, so two versions can be compared on real jobs.

## What we turned down

- **A registry server.** The Hub already keeps the manifests.
- **Storing the finished agent.** Only what is special about an agent is kept, and the
  runtime is the same for all. `from` holds the difference and not a copy.

## True when it's done

- A version never changes once it is signed.
- `from: coder` with one changed line is a complete new agent, and you can see the
  full result before you say yes to it.
- Going back to an older version is one step.
- Every trace and session names the exact version that made it.
- A child never quietly gets more power because its parent changed. It stays on the
  version it was signed with until you say yes to a new one.

## Prove it

Make `coder` version 2, make a child from it, then add a tool to `coder` as version 3.
The child still has version 2's tools. Go back to version 2 of Coder and repeat a job.
The trace names version 2.

## Leave alone

Sharing agents with other people. Nobody needs it yet.

## Learned

- `daemon/hub/versions.go` pins `from: coder` to an immutable `coder@<version>` at sign time via `PinParent` (returning the full merged preview before approval), resolves children against their pinned parent version so parent upgrades never silently grant new tools, and supports one-step `Rollback`.
