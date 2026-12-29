# 23. Tests

[Contents](README.md) · Before: [The building order](22-building-order.md) · Next: [Still open](24-still-open.md)

**What was really tried for this plan, on 29 December 2026.** One Linux test machine with 4
cores, Docker 29.10, Compose 5.8. No finished part of Axon, only the existing tools, wired
together by hand.

## Box and gate

| Tried | Result |
|---|---|
| Start a job: box, gate, database, a pretend model | 1.4 seconds |
| Box on Docker's normal internal network calls a program on the machine | **It got through** |
| The same with the `isolated` setting | Nothing reachable, no name lookup, no internet |
| Squid: allowed name, forbidden name | Passed, refused |
| Squid: a house address that is on the allowed list | Refused |
| NGINX: the agent sends a false key | The model received the real one |
| Install a Python package through a gate that allows only package sites | Works. Tried with a stand-in for Squid |
| Database on the job's `localhost` | Works |
| Box takes 400 MB with a limit of 100 MB | Ended alone |
| Box starts 500 processes with a limit of 50 | Stopped at 49 |
| Box writes 300 MB with Docker's limit of 50 MB | **All written, no warning** |
| Memory used by a gate | 36 MB |

## Mailbox and crashes

| Tried | Result |
|---|---|
| Link to a secret file, link to the whole disk, a file that blocks its reader | All three refused |
| Box writes into its `in/` folder or its system | Refused |
| A program that always fails | Three new tries, then it stays stopped |
| A silent program | Marked "unhealthy" |
| Everything stopped, Docker restarted, then `docker compose up` | All back, diary as before |
| Remove a job with everything it had | One command, 2.6 seconds, nothing left |

## Files

| Tried | Result |
|---|---|
| A git folder set as a trap, looked at from outside | **It started its program on our side** |
| The same work taken out as a parcel | Harmless |
| Two workers change the same line | Both kept, reported as a conflict |
| Version of a folder with unsaved work, 744 files | 0.1 seconds, folder unchanged |
| One push to two homes, over the web, with git's own service | Both have it |
| Second home is missing | The first still gets it, and the error is shown |
| A job deletes or rewrites the main line | Refused by git |

## Today's code

| Tried | Result |
|---|---|
| Edit a file while another machine changes it | **Edit gone, no word** |
| Two edits within a second, same length, 20 times | Old file used 19 times |
| ClickHouse is off, or does not answer | Saved in the local folder. Nothing lost |
| ClickHouse comes back | **What was saved locally is not sent** |
| Daemon crashes with a report in line | **Report gone** |

## Read, not tried

- [OpenRouter keys with a limit in dollars](https://openrouter.ai/docs/guides/overview/auth/management-api-keys.md),
  made by a program. Lowering the limit of a running key is not confirmed by its own pages yet
- [Tailscale Serve writes the owner's name on requests](https://tailscale.com/docs/features/tailscale-serve),
  and not for devices with a tag
- [Docker's `isolated` setting](https://docs.docker.com/engine/network/port-publishing/). Read and tried

## Not tried yet

- Docker on real Windows and Mac machines, and two real machines together
- Tailscale's container beside the daemon
- Claude Code, Codex and Antigravity in a box
- Very large projects
- gVisor
