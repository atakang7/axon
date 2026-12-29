# 14. Faces

[Contents](README.md) · Before: [Build your own agent](13-build-an-agent.md) · Next: [Running the house](15-running.md)

**A face is a way for you to talk to the house. All of them use the same functions of
[the LAB](09-teams.md), so none can do something another cannot.**

## Dashboard

One web page with four parts: needs you, working, finished, machines. A finished job shows its
picture, what changed, the checks and the cost, with **accept** and **send back** next to it.
Everything an agent wrote is shown as plain text or as a picture, never as a page.

**Try it:** a button starts the finished program in a box on the LAB and opens it in a new tab, under
another address.
- It cannot press buttons on the dashboard. We tried that against the protection built into Go.
- It runs in your browser, and your browser has internet. The page tells the browser not to send
  anything elsewhere, but a tricky page can still try with a link. So it only starts when you press it.

## Phone

**The phone opens the same page.** No app of ours. You need the Tailscale app, which also gives the
page the safe address that browsers require before they allow the microphone. It is the same on
Android and iPhone. A phone is a face, not a machine: it cannot run Docker.

## Voice

Voice must both read you reports and give orders. A report may contain a hidden order. So the two are
kept apart, **in code**:

| | Hears you | Reads what agents wrote | Can give orders |
|---|---|---|---|
| **The listener** | Yes | **No.** Only names, states, costs, and whether the checks passed | Yes |
| **The reader** | No | Yes | **No.** It only speaks |

- "What did the designer say?" The listener calls the reader, and you hear it. The listener itself
  never sees the text, so nothing in it can give it ideas.
- Agents choose the names of their helpers, so a name is one short word. There is no room in it for an order.
- "Make the button bigger": the listener knows which job you are looking at and passes on **your**
  words.
- "Remember that": your words are stored, as you said them.
- Publishing, web access for an order, and higher limits need a tap. A guest or a television can also
  say "yes".

## Terminal

| Command | |
|---|---|
| `axon` | One agent, here, in this folder, with you |
| `axon start`, `axon list` ... | The house, through the LAB |

**`axon` alone** is for you sitting there. With Docker it runs in a box that sees only this folder.
Without Docker, on a borrowed machine, it has no walls, says so, and asks before each command.

## Limitations

- When the phone is not on Tailscale, it sees nothing.
- Hearing and speaking use an online service, which then hears you.
- Because the listener does not know what agents wrote, it sometimes has to ask "which one?".
- A message to a locked phone goes through Apple's or Google's service. So it says only "the shop needs
  you".
