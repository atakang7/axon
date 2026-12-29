# 16. Running the house

[Contents](README.md) · Before: [Faces](15-faces.md) · Next: [Security](17-security.md)

**Two containers per machine: Tailscale and the daemon. That is the whole installation.**

## Install

1. Install Docker.
2. Install `axon`, one file, and run `axon up`.
3. Open the link it shows and log in to Tailscale.

On the first machine you also enter your OpenRouter key. A second machine shows up on the first
one, you tap yes, and it gets keys, settings, saved agents and memory.

`axon check` tries every part on the spot and says in plain words what is missing.

## Update

`axon update` fetches the new version and restarts the daemon. Running jobs do not notice. If it
does not work, `axon update --back` returns to the one before. Nothing updates by itself, because
a house that changes overnight is hard to trust.

## Backup

| What | Where else |
|---|---|
| Projects, memory, settings, saved agents | A second machine, with every change |
| Running jobs | Their finished versions on a second machine, their diary in ClickHouse |
| Keys | The machines you chose. Keep them in your password manager as well |

Two machines in one house can burn together. A third address for git, such as a private GitHub
repository, is one more line.

## Cleaning up

A box goes when its job is accepted. Docker's own cleaning removes unused images. Branches of
finished jobs stay 30 days, job folders a year.

## Watching

The dashboard shows for each job what it does now, its cost and when it last moved, and for each
machine its space and version. You get a message for: a question, a finished order, a silent
job, a machine that is gone, a disk that fills up, a login about to run out.

If you want to look yourself: `docker ps`, `docker logs`, `git log` and `ls jobs/` show
everything. There is nothing hidden behind them.

## What it costs

- **Time:** 1.4 seconds to start a job's containers in our test. Installing packages takes
  longer, mostly only the first time.
- **Money:** models. The rest is free for personal use. Docker Desktop needs a paid plan in
  companies with 250 or more people or $10 million in yearly sales. On Linux, Docker is free.
- **Memory:** 36 MB per job for the gate, plus what the job itself uses. Two or three heavy jobs
  fill a normal PC.
