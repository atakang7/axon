# 15. Running the house

[Contents](README.md) · Before: [Faces](14-faces.md) · Next: [Security, failures and limits](16-security.md)

## Install

**The LAB:** install Docker, run `axon up`, open the link it shows and log in to Tailscale. Enter your
OpenRouter key once. **Any other machine:** install Docker, run the one line the dashboard shows, tap
yes.

`axon check` tries every part on the spot and says in plain words what is missing.

**Two settings in Tailscale**, which `axon check` looks at: the LAB's login must not run out (normally
after 180 days, and then it would vanish one night), and SSH from the LAB to your machines must be
allowed without asking each time.

## Publish

Publishing, sending and paying cannot be undone. **No agent does them, and no code from the project is
present when it happens.**

1. **Build:** a normal box without keys turns the accepted version into finished files.
2. **You see** where it goes, which version, and what differs from the last one. You tap.
3. **The book notes** "publishing shop, version 41".
4. **Send:** a new box gets the finished files as plain data, one key, and **your own script** from the LAB,
   such as "copy these files to this server". Squid lets it reach only that one address. It runs nothing
   from the project.
5. The book notes "done".

If it is cut off between 3 and 5, it says **unknown** and asks you. It never tries again by itself. The
same version is not published twice unless you say so.

You write that script once per project, or let an agent write it and read it before you save it.

## Backup

Everything that matters is in one folder on the LAB: homes, book, memory, settings. After each accepted
change and each night, restic, a common backup tool, saves it, encrypted, to a place you choose outside
the LAB. In our test it saved and brought back a home and a book.

- **The dashboard always shows the time of the last good backup.** Not backed up is shown, not hidden.
- Once a month it brings one back for practice and checks it.
- Keys are not in it. Keep them in your password manager.

If the LAB is destroyed: install a new one, bring back the folder. There is no second LAB that takes over.

## Update

`axon update`, and `axon update --back` if you do not like it. Running jobs do not notice. Nothing updates
by itself.

## Cleaning up

Boxes and keys go when a job ends. Side lines of finished jobs go after 30 days, unused images when
space is needed. The main line and the history stay.

## What it costs

- **Time:** 0.7 to 1.4 seconds to start a job in our tests. A new package list costs a minute or more,
  once.
- **Money:** models. The rest is free for personal use. Docker Desktop needs a paid plan in companies with
  250 or more people or $10 million in yearly sales.
- **Memory:** 6 MB per job for the gate, measured while idle, plus what the job itself uses.
