# 17. Tests

[Contents](README.md) · Before: [Security, failures and limits](16-security.md) · Next: [What the reviews changed](18-reviews.md)

**What was really tried, on 29 December 2026.** One Linux computer with 4 cores, Docker 29.10. No finished part
of Axon, only the existing tools, wired together by hand.

## Box

| Tried | Result |
|---|---|
| Box on Docker's normal internal network calls a program on the machine | **It got through** |
| The same with `isolated` | Nothing reachable, no name lookup, no internet |
| More memory or processes than allowed | Ended alone, or stopped at the limit |
| 300 MB with Docker's disk limit of 50 MB | **All written, no warning** |
| End time, while the program attacks the clock | Ends on time or earlier with normal `timeout`. **Never ends with the one in very small images** |
| Request as a line of text, answer as a file | Works. A false line without the secret word is ignored |
| Results taken out, with a link to a secret file among them | Link skipped |

## Gate

| Tried | Result |
|---|---|
| Normal question, own picture | Passes, real key added, answer arrives piece by piece |
| Web plugin, "online" model, web tool, picture by web address, other address | All refused |
| The same part twice, to hide one | Only the checked one reaches the model |
| A false key from the box | Replaced |

## Tools

| Tried | Result |
|---|---|
| A Dockerfile that sends a secret while it is built | **It got through** |
| The same with the build's network switched off, using `ADD` | **It got through** |
| Download without running, install without network (one npm package with an install script) | Works |
| Job 1 poisons a package, job 2 starts | Job 2 has the clean one |
| Squid: allowed, forbidden, and house address | Passed, refused, refused |
| PostgreSQL without any rights and without network | Works |

## Book, and a second machine

| Tried | Result |
|---|---|
| Folders instead of a book: 60 jobs, the clerk killed 17 times at random moments | **15 jobs ran two to four times** |
| The book: 100 jobs, 25 of them told to stop midway, 19 kills | Every job ran once or was stopped. 0 wrong |
| Start a job on a second Docker over SSH, send files, read its output | 0.7 seconds, 0.3 seconds, works |
| Cut the connection for 6 seconds during the job | It finished, all output there |

## Files

| Tried | Result |
|---|---|
| A git trap in the folder, looked at from outside | **It started its program on our side** |
| The same folder packed without using its git settings | Trap silent |
| A parcel that does not start from the right version | Refused |
| Two workers change the same line | Both kept, reported as a conflict |
| Version of a folder with unsaved work, 744 files | 0.1 seconds, folder unchanged |
| Copies on two machines, one was asleep | **It never got what it missed.** So: a backup tool |
| Save and restore a home and a book with restic | Works |

## Dashboard

| Tried | Result |
|---|---|
| A page under another address presses a button | Refused |

## Read, not tried

- [OpenRouter keys with a limit](https://openrouter.ai/docs/guides/overview/auth/management-api-keys.md) and its
  [web tools](https://openrouter.ai/docs/guides/features/server-tools/web-search)
- [Tailscale Serve and the owner's name](https://tailscale.com/docs/features/tailscale-serve), and
  [Tailscale SSH](https://tailscale.com/docs/features/tailscale-ssh). We tried ordinary SSH

## Not tried yet

- **Real Windows and Mac machines, and the real LAB and PC together**
- Power loss. We killed programs, not the computer
- Claude Code, Codex and Antigravity in such a box, and Anthropic's kind of questions at the gate
- The listener and the reader of the voice
- Python and other languages in the two-step installation
- gVisor, and Docker without administrator rights
