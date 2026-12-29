# 4. The box

[Contents](README.md) · Before: [One order](03-one-order.md) · Next: [The mailbox](05-mailbox.md)

**A box is a small closed computer, made for one job and thrown away after it.** It is a normal
Docker container with almost everything taken out.

![Inside one job](1-box.png)

## The whole box is one text file

```yaml
name: shop-boss
services:
  box:
    image: axon-coder
    user: "1000"                              # not an administrator
    read_only: true                           # the system cannot be changed
    cap_drop: [ALL]
    security_opt: ["no-new-privileges"]
    mem_limit: 4g
    cpus: 2
    pids_limit: 500
    restart: on-failure:3
    networks: [inside]                        # only the gate is there
    volumes: [work:/work, cache:/cache, ./in:/axon/in:ro, ./out:/axon/out, memory:/axon/memory:ro]
networks:
  inside:                                     # no internet, no way to the machine
    internal: true
    driver_opts: {com.docker.network.bridge.gateway_mode_ipv4: isolated}
```

Anyone who knows Docker can read it, change it and run it without Axon.
**This file is also the permit:** what the job may do is written here, and the box cannot
reach it.

## What is inside

| Folder | What it is | Can the box write? | After the job |
|---|---|---|---|
| `/work` | Its own copy of the project | Yes | Handed back as a version, then deleted |
| `/axon/in` | The order, messages, answers | No | Kept with the job |
| `/axon/out` | Its diary, requests, report, pictures | Yes | Kept with the job |
| `/axon/memory` | What the house knows | No | |
| `/cache` | Downloaded packages of **this project only** | Yes | Kept for the next job |

**Not inside:** keys, Docker, your home folder, other projects, other boxes, administrator
rights.

## Why the last line matters

Docker's normal "internal" network has no internet, but a box on it **could still reach
programs on the machine itself**. We tried it. With `isolated` the machine has no address there
at all, and the box found nothing but its gate.

## Which tools are inside

1. If the project says how its box looks (a `.devcontainer` file, a common standard, or a
   Dockerfile), that is used.
2. Otherwise the Axon image: git, shell, search, a browser for pictures, common languages.

A project's recipe is a stranger's program, so it is built without keys and without access to
your network. Images are used by their exact fingerprint, so tomorrow's box has today's tools.

## A database beside it

It is one more entry in the file, sharing the box's `localhost`. The tests find it where they
expect it. Axon accepts only name, image and settings for it, because other Compose options
could open the wall.

## Limitations

- **Disk space.** Docker has a limit for it, but where we tried it, it was silently ignored: a
  box limited to 50 MB wrote 300 MB. So the daemon looks at the sizes once a minute, stops a box
  that is far over, and starts nothing when less than 10% is free. In between, a box can fill
  gigabytes. On the LAB, give Docker its own partition.
- **A container is a strong wall, not a perfect one.** On Linux all boxes share the machine's
  core, and a flaw there could be used to break out. Windows and Mac have an extra wall, because
  Docker runs in a virtual machine there. For code you really distrust, a Linux machine can use
  gVisor, a stronger and slower wall that Docker supports.
- **It is always Linux inside.** See [what Docker cannot do](10-daemon.md#what-docker-cannot-do).
- **Two networks per job.** Docker has room for about 30 by default, so for about 15 jobs at
  once on one machine. One Docker setting raises it.
