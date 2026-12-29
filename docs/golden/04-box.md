# 4. The box

[Contents](README.md) · Before: [One order](03-one-order.md) · Next: [The gate](05-gate.md)

**A box is a small closed computer, made for one job and thrown away after it.** It is a normal
Docker container with almost everything taken out.

![Text in, text out](1-box.png)

## The whole box is one text file

It is always the same file. Only the blanks in `< >` are filled in, and only by `axon`:

```yaml
name: job-<number>
services:
  box:
    image: <tool image, by its exact fingerprint>
    command: ["timeout", "-s", "KILL", "<seconds left>", "<program>"]
    user: "1000"                              # not an administrator
    read_only: true                           # the system cannot be changed
    cap_drop: [ALL]
    security_opt: ["no-new-privileges"]
    mem_limit: 4g
    cpus: 2
    pids_limit: 500
    networks: [inside]                        # only the gate is there
    tmpfs: [/tmp]
    volumes: [work:/work, home:/home/axon, mail:/axon]
  gate:
    image: nginx
    networks: [inside, outside]
    configs: [gate]                           # see chapter 5
networks:
  inside:                                     # no internet, no way to the machine
    internal: true
    driver_opts: {com.docker.network.bridge.gateway_mode_ipv4: isolated}
  outside: {}
```

**Neither a project nor an agent can add a line to it.** Anyone who knows Docker can read it.

- No folder of the machine is connected, only Docker's own volumes. That is why the same file
  works on Linux, Windows and Mac, and on a machine in another room.
- `isolated` matters. On Docker's normal internal network a box could still reach programs on the
  machine. We tried it.
- Docker does not restart anything by itself. [Only the LAB decides that.](08-lab.md)

## How a program talks: text in, text out

**This is the whole agreement with a plugin, and it is how Unix programs have always worked.**

| | |
|---|---|
| **In** | The order, in `/axon/in/order.txt` and as text input. The project in `/work` |
| **Out** | Lines of text. Docker keeps them, in order, even when nobody listens |
| **Result** | The changed files in `/work`, anything for you in `/axon/out`. Exit code 0 means done |

A one-line script is a full member. Agents also need nothing new: Claude Code, Codex and Axon's
runtime can all print each step as a line of text. **So the output is also the diary.**

## Asking the house for something

Every box contains a tiny command, `axon`. It prints one line and waits for the answer file:

| Command | Meaning |
|---|---|
| `axon ask "Blue or green?"` | Ask whoever gave the order |
| `axon next` | Wait for the next message |
| `axon start NAME "job"` | Start a helper. Options: worker, machine, money |
| `axon start NAME --on pc -- make test` | Run a plain command elsewhere, on exactly this version |
| `axon send NAME "..."` · `axon stop NAME` · `axon list` | Lead one's own helpers |
| `axon get NAME` | Bring a helper's version into `/work` |
| `axon tools` | Ask for [packages](06-tools.md) after changing the list |
| `axon remember "..."` | Suggest a [fact](10-memory.md) |

Because it is a command, Claude Code can use it as well as our own agent.

**Can a web page fake such a line?** The line must contain a secret word that this box got at its
start. Text that is only passed on does not know it. And even a tricked agent that does know it
gets no more than [its permit](09-teams.md#the-permit) allows.

`axon` reads these lines only as text: a known word, simple names, short values. It never uses
them as a file path, a Docker option or a command on the LAB. Files from `/axon/out` come as a
packed stream. Only normal files are taken from it. Links are skipped.

## The workers we ship

Claude Code, Codex and Antigravity each get an image with a small script that starts them with
the order and has them print steps as lines. That script is all the code Axon has about them.

## Limitations

- **A container is a strong wall, not a perfect one.** On Linux all boxes share the machine's
  core. Windows and Mac have an extra wall, because Docker runs in a virtual machine there. For
  more, the LAB can use gVisor, or Docker without administrator rights. Both are part of Docker's
  world, neither is tried yet.
- **Disk space.** Docker's own limit was silently ignored where we tried it. So sizes are checked
  once a minute, and nothing starts when less than 10% is free. A box can fill a lot within a minute. Give Docker its own partition.
- **Output fills the disk too.** A box that prints more than 100 MB is stopped.
- **It is always Linux inside.**
- **The time limit needs the usual Linux `timeout`.** The one in very small images can be blocked
  by the program. We found that by trying. Such images are stopped only by the LAB.
- Docker has room for about 30 networks, so about 15 jobs per machine. One setting raises it.
