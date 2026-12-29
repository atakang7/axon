# 8. The LAB

[Contents](README.md) · Before: [Files](07-files.md) · Next: [Teams](09-teams.md)

**The LAB is the one place that decides. Its program `axon` is a small clerk: it writes down what
is wanted, looks at what is there, and gives Docker and git the missing commands.** It never talks
to a model and never runs anything an agent wrote.

## The book

One database file (SQLite) with one row per job:

| Column | Example |
|---|---|
| Number, who gave the order, which attempt | 8, boss, 1 |
| **Wanted** | run, or stop |
| **State** | accepted, created, running, waiting, checking, done, failed, stopped, unknown |
| Version, tool image, permit, end time | |
| Result | |

![The life of a job](3-order.png)

**Why a database?** The version before this one used folders and Docker's own list instead, because
that sounded simpler. We tried both, and killed the clerk without warning at random moments:

| | Jobs | Kills | Wrong |
|---|---|---|---|
| Folders | 60 | 17 | **15 jobs ran two to four times** |
| Book | 100, of them 25 told to stop midway | 19 | 0 |

A folder can say that a job exists. It cannot say what was meant to happen to it.

## After a crash

There is one procedure, used at every start, once a minute, and after every connection problem. For
each job that has not ended, compare:

| The book says | Docker says | Then |
|---|---|---|
| Stop | Anything | Remove the box |
| Accepted | No box | Make it |
| Created | Box never started | Start it |
| Running | Running | Read on from the last line |
| Running | Ended with code 0 | Take the result |
| Running | Ended with an error or cut off | An agent with a diary: again, up to 3 times. Then failed |
| Running | No box at all | Unknown. You are asked |

The restarted agent is told: "You were cut off. The last thing you started was X, and its result is
unknown." Repeating is harmless in a box, because it only touches its own copy.
[Publishing](15-running.md#publish) is different and never repeats.

Keys follow the same idea: each has the job's number in its name. Keys at OpenRouter that no running
job owns are deleted.

## Other machines

**To run boxes, a PC needs only Docker and one ready-made container** with Tailscale, SSH and the
`docker` command. No Axon program. The LAB uses that machine's Docker as if it were its own.

(Do you also want to give orders from a folder on that PC? Then put the `axon` command there. It is one
file and only [a face](14-faces.md#terminal): it decides nothing.)

1. You run one line on the new machine and log in to Tailscale.
2. It appears on your dashboard. You tap yes.

We tried this with two separate Dockers on one computer: starting a job over SSH took 0.7 seconds,
the connection was cut in the middle, the job went on, and its whole output was there afterwards.

**When a machine does not answer:** its jobs show "does not answer since 14:05". They may still be
working. Every box ends itself at its fixed end time, and [deleting its key](05-gate.md#money) ends
its thinking at once. If you start the job again elsewhere, it is attempt 2, and anything that
attempt 1 still delivers is refused.

## When the LAB is off

New orders wait until it is back. Running boxes on other machines go on and keep their results.
`axon` in a terminal still works alone on any machine.

**This is a choice.** The version before had a brain on every machine, so that nothing depends on
the LAB. Both reviewers said the same: for one person with one machine that is always on, this costs
more failures than it prevents. They are right.

## Who may talk to it

- It listens only to Tailscale Serve, which writes the owner's name on every request and removes
  false ones. No other name is accepted.
- Requests from other web pages in your browser are refused.
- If Tailscale is down, you can use `axon` directly on the LAB.

## Limitations

- **Whoever controls `axon` controls Docker, and with it the LAB and every machine in the list.** On a
  PC that includes your files. This is the most dangerous spot in the house. That is why it does not
  think, has [a fixed list of duties](02-what-we-wrap.md#what-we-do-write), and only fills blanks in a
  fixed text.
- On Windows and Mac, Docker runs only while you are logged in. **Long work belongs on the LAB.**
- "Is the PC off or just unreachable?" cannot be known from outside. Axon says "does not answer".
