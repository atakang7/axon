# 18. When things break

[Contents](README.md) · Before: [Security](17-security.md) · Next: [Limits](19-limits.md)

**Three questions for every failure: what is lost, who notices, what happens by itself.**

| What breaks | Lost | Who notices | What happens |
|---|---|---|---|
| Agent program crashes | At most one step | Docker | Started again, up to three times, then failed |
| Agent hangs | Nothing | Docker, after 15 minutes | Starter is told |
| Agent runs in circles | Money up to its limit | Runtime, then the empty key | Ends as stuck |
| Box takes too much memory | At most one step | Docker | Same as a crash. The report says it was memory |
| Gate crashes | Nothing | Docker | Started again. The agent's request is repeated |
| Daemon crashes | Nothing | Docker | Started again. Jobs go on meanwhile |
| Machine or Docker restarts | At most one step per job | Daemon, when it starts | `docker compose up` for every job without a result |
| Machine goes off | Nothing written | The other machines | Its jobs show as offline and go on later, or you start them elsewhere |
| Machine is destroyed | Its running jobs | You | The second copy becomes the home |
| Disk is full | Nothing finished | Daemon, once a minute | Cleans up, starts no new jobs, tells you. A box can be faster than that |
| Tailscale is down | Nothing | Daemon | Each machine works alone |
| Internet or model provider is down | Nothing | Runtime | Waits, or takes the next model. The time limit goes on |
| Two jobs change the same lines | Nothing | git | The starter decides |
| Two homes for one project | Nothing | git, when they meet | Both have only added versions. You are asked which one stays |
| Same order sent twice | Nothing | The file system | The folder exists already |
| Crash while publishing | Unknown | Daemon | Never repeated by itself. You are asked |
| Wrong fact in memory | | You | Delete one file |
| You gave the wrong order | The money so far | You | Stop. Nothing is accepted without you |

## How this is kept true

A list like this rots unless a machine checks it. So it is a **test**: Axon runs real jobs while
a second program ends boxes, gates, daemons and Docker itself at random. At the end every order
must have exactly one result, and every version must be there. A line above without such a test
is only a promise.
