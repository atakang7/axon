# 09 The programs keep a small log

## Why

Sessions tell what an agent said, and traces tell what it did. Neither helps when
the program itself falls over before any agent exists.

Two programs run all the time without a window: the daemon and Voice. When the
daemon crashes after starting at login, it comes back and the reason is gone.
Voice has a log and wipes it at every start, so a crash deletes its own evidence.

The runtime needs no log. Its errors already land in the session and the trace.

## What we turned down

- **A logging system.** This is a file that says why a program was unwell.
- **Copying the agents' work into it.** Then there would be two stories about the
  same thing.

## True when it's done

- After a crash and a restart, you can read why the daemon or Voice stopped.
- The file has a size limit, so it never needs care.
- It holds program trouble only: no conversation, no model output, no secrets.
- There is one obvious way to read it.

## Prove it

Make each program crash in a real way, let it restart, and find the reason in the
log. Then make it log for a long time and see that the file stays small.

## Leave alone

How the programs start at login and restart.

## Learned

Voice's old log held what you said to it ("heard …"), so the new one is not that
file moved: only trouble is written, the rest goes to the screen when there is
one. A crash is written by Go itself, past our code that takes secrets out, so
the next start cleans what the crash left.
