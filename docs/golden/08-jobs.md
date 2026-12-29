# 8. Jobs

[Contents](README.md) · Before: [Files](07-files.md) · Next: [The Fleet](09-fleet.md)

**A job is a folder. If the folder exists, the order is accepted. If it has a result, the job is
finished. If it has none, it must be running.** There is no database.

![The life of an order](3-order.png)

```
jobs/shop-boss/
  compose.yaml     what runs, and what it may do
  in/              order.txt, messages, answers
  out/             diary, requests, report.md, pictures
  result           done, failed or stopped, written by the daemon
```

Docker knows what is running. Git knows every version. The folder knows the rest. The daemon
knows nothing, it only looks.

## The one rule that repairs everything

> For every job folder without a result: `docker compose up`.

That command starts what is missing and leaves alone what is running. So the same line starts
a new job, finishes a half-started one, and brings all jobs back after a power cut. The daemon
does it when it starts.

We tried it: all containers of a job were ended, Docker was restarted, the one command brought
everything back, and the diary was as before.

## After a crash

| What died | What happens |
|---|---|
| The program in the box | Docker starts it again, up to three times, with its files as they were. Then the daemon writes "failed" |
| The gate | Docker starts it again |
| The daemon | Docker starts it again. Boxes did not notice |
| Docker or the machine | The rule above |

**The agent is told** that it was cut off, and which last step has an unknown result. It then
looks before it repeats something. Inside a box repeating is harmless, because it only touches
the box's own copy. For the outside world there is [a stricter rule](06-gate.md#what-cannot-be-undone).

## The history of everything

Every diary is also sent to **ClickHouse on the LAB**, as sessions are today. There you can search
and compare all jobs of all machines, for years.

The folder comes first, ClickHouse second:

1. The diary is always written into the job's folder.
2. A copy goes to ClickHouse.
3. If ClickHouse does not answer, nothing stops and nothing is lost. The folder has it.
4. When ClickHouse is back, what is missing there is sent.

Steps 1 to 3 work today. Step 4 is missing, see [Fix first](21-from-today.md#fix-first).

## Reports

A report stays in the job's folder until its starter has taken it. If the starter is on another
machine, that machine's daemon asks for it, again and again. So nothing has to be sent at the
right moment, and nothing gets lost on the way.

## If a machine is off

You are told at once, and can choose another. **Nothing waits in a hidden queue**, because an
order that starts by itself three days later is a surprise, not a service.

## Silence

Docker checks every minute whether anything in the job's folder has changed in the last 15.
If not, it marks the job "unhealthy", and the starter is told, unless the job is waiting for an
answer or a helper. It is not killed: someone
decides. A program that works long without a word can say so with `axon say`.

## Limitations

- A plain script without a diary starts from the beginning after a crash.
- If a machine dies in the middle of a command, nobody can know whether it finished. Axon says
  "unknown" and does not guess.
- While the LAB is off, the shared history is incomplete. It catches up afterwards.
