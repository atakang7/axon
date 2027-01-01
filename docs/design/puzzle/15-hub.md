# 15 The Hub, and one way to join

## Why

After keys, somebody has to keep the list: which machines are ours, which apps, which
agents, and what each may do. Without one home for it, each machine has its own idea
of the truth, and every new kind of member gets its own special door.

So there is one procedure for everyone:

1. It brings its manifest: "I'm Axon Voice, I'd like to read and send."
2. You say yes, on a device that is already trusted.
3. The Hub signs it and writes it down.
4. It comes in, with exactly what is on the manifest.

Agents, apps and machines have the same kind of file, and only `kind` differs. This
is why Voice's limits don't need a rule in the code. They are what its manifest says.

```yaml
kind: app
name: voice
can: [read, send]
---
kind: machine
name: my-pc
rules: { internet: free, devices: ask, secrets: ask, outside: ask }
```

The Hub is not a new program. It is the same daemon, with one more job, on a machine
that never sleeps.

**An agent never writes its own manifest.** If it could, every other wall would be
paper: it would write itself a door. It can ask for a change, you see what changes,
and the Hub signs the new version.

## What we turned down

- **A cloud service.** It would hold the keys to your house in somebody else's.
- **The Hub in the middle of every request.** Then everything stops when it does.
- **Settings by hand for each new machine or app.** They come with sensible defaults,
  and you change only what you care about.

## True when it's done

- Apps, agents and machines join by the same code path.
- Nothing starts from a manifest whose signature is missing or wrong.
- Each machine keeps a signed copy of what it needs. With the Hub off, agents keep
  working, and only joining and changing wait.
- The very first device is approved while sitting at the Hub machine, and that way in
  closes once it has been used.
- The Hub backs itself up, and a new machine can become the Hub from that backup.
- There is one place to see every member and what it may do.

## Prove it

- Change one letter in a signed manifest. It is refused, and you are told.
- Turn the Hub off in the middle of a job on another machine. The job finishes.
- Ask an agent to give itself a new tool, by any way it can find. The only thing that
  can happen is that you get asked.
- Put an older signed manifest back in place of a newer one, with more rights. It is
  refused.

## Before you start

The owner chooses which machine is the Hub. Ask.

## Learned

- Hub choice stays configurable by flag/manifest (no machine name hardcoded in the repo).
- `daemon/hub` unifies machines, apps, and agents under one Ed25519-signed `Manifest` with monotonic versions, one-shot `BootstrapFirst`, an offline-capable `Cache` that refuses signature tampering and version rollbacks, and `ExportBackup`/`RestoreFromBackup`.
