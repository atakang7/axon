# 10. The daemon and the machines

[Contents](README.md) · Before: [The Fleet](09-fleet.md) · Next: [Memory](11-memory.md)

**The daemon is a translator: a request comes in, Docker and git commands go out.** One small
container per machine. It keeps nothing, so you can stop, update or delete it at any time, and
running jobs do not notice.

## What it does

- answers the functions of [the Fleet](09-fleet.md), over the web and from mailboxes
- once a minute: jobs without a result, silent jobs, time used up, disk space
- passes project versions to your other machines, with git's own web service
- sends diaries to [ClickHouse](08-jobs.md#the-history-of-everything)

## What it never does

- think, or talk to a model
- open anything an agent wrote, except mailbox files, diaries and parcels, as plain text and data
- keep a list in its head

**Why so strict?** Whoever controls Docker controls the whole machine. This is the most
powerful program in the house, so it must be the smallest and most boring one.

## How machines find each other

Tailscale offers a ready-made container. It runs beside the daemon and does three things for us:

| | |
|---|---|
| Finding | It knows your other machines. All Axon ones are named `axon-...` |
| Connecting | Private and encrypted, from anywhere |
| Knowing who | Tailscale Serve writes the owner's name on every request and removes false ones |

The daemon itself listens only inside its machine. Everyone else must come through Tailscale,
and it accepts only your name.

**Two traps:**
- **Logins run out**, normally after 180 days. A LAB would disappear one night. Switch this off
  for the LAB in Tailscale. The daemon warns two weeks before if you did not.
- **A device with a tag has no owner name** and is refused. Log in as yourself, without a tag.

## Different versions

Machines update at different times. Every answer contains the version of the daemon. It
understands its own and the one before. Beyond that it refuses and says which machine needs an
update.

## What Docker cannot do

| Needed | What is used instead |
|---|---|
| Microphone and speaker | The browser, on every device |
| Windows and Mac programs, such as an iPhone app or an `.exe` | SSH to that machine. Both systems have it, you switch it on once |
| Your screen, mouse and real browser | The screen control Axon has today, started by you on that PC |
| Graphics card | NVIDIA on Linux and Windows: Docker can. Mac: it cannot |

We call the middle two **hands**. They are outside the walls, so they are the riskiest part:

- off for every job unless you allow it for that one
- work happens in a separate folder, on an exact version, never in yours
- you see when they are in use, and one key stops them

## Limitations

- On Windows and Mac, Docker runs only while you are logged in, and stops when it updates.
  Jobs go on from their last step afterwards. **Long work belongs on the LAB.**
- A laptop that sleeps pauses its jobs.
- Without Tailscale each machine still works alone.
