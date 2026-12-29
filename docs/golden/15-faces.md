# 15. Faces

[Contents](README.md) · Before: [Build your own agent](14-build-an-agent.md) · Next: [Running the house](16-running.md)

**A face is a way for you to talk to the house. All of them use the same functions of
[the Fleet](09-fleet.md), so none can do something another cannot.** A new one, such as a watch
or a chat app, needs no change anywhere else.

A face can open any machine's daemon and see the whole house from there.

## What every face must do

- **Say what it understood** before a big job: project, worker, limits.
- **Show what needs you first:** questions, then finished work, then everything else.
- **Always be able to stop** an agent, or all of them.

## Dashboard

One web page with four parts: needs you, working, finished, machines. A finished job shows its
picture, its link to try, what changed, the checks and the cost, with **accept** and **send
back** next to it. It exists today and gets the new functions behind it.

Pages made by agents open under a separate address, so they cannot press buttons on the
dashboard.

## Phone

**The phone opens the same page.** No app of ours. You need the Tailscale app, and Tailscale
gives the page a safe address, which browsers require before they allow the microphone. It is
the same on Android and iPhone.

The phone is a face, not a machine: it cannot run Docker, and it ends programs in the
background to save its battery.

## Voice

Voice is a small agent on the runtime with a fast model. Its only tools are the functions of the
Fleet and memory. It does not do the work, so it is always free to talk. The browser provides
microphone and speaker.

- It tells you about results when you are not in the middle of something.
- "Make it bigger" means the result you are looking at.
- **A voice cannot approve what cannot be undone.** A guest or a television can also say "yes".
  That needs a tap.

## Terminal

| Command | |
|---|---|
| `axon` | One agent, here, in this folder, with you |
| `axon fleet ...` | All agents. The same functions |

**Without Docker** `axon` still works as a plain agent, for a borrowed machine. It then has no
walls, says so at the start, and asks before each command. It cannot join the Fleet that way.

## Limitations

- When the phone is not on Tailscale, it sees nothing.
- Hearing and speaking use an online service, which then hears you.
- A message to a locked phone goes through Apple's or Google's service. So it says only "the
  shop needs you", not the content. On an iPhone the page must be added to the home screen for
  this.
