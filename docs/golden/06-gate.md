# 6. The gate

[Contents](README.md) · Before: [The mailbox](05-mailbox.md) · Next: [Files](07-files.md)

**The gate is the only way out of a box. It is two ready-made programs in the job's Compose
file: Squid decides which addresses are allowed, NGINX adds the keys.** We write no code for it,
only their settings.

```
box ──▶ NGINX  adds the key ─────────▶ the model
   └──▶ Squid  is the name allowed? ─▶ the internet
```

**Why one gate per job, not one per machine?** Each knows only what its job needs, and if one
fails, only one job waits. Two of them together used 36 MB of memory.

## The permit

What a job may do, and who enforces it:

| Permit | If nobody says otherwise | Enforced by |
|---|---|---|
| Money | $5, a proposal, see [Still open](24-still-open.md) | OpenRouter |
| Time | 2 hours, waiting for you or for helpers not counted | Daemon, by stopping it |
| Memory, processor, processes | 4 GB, 2 cores, 500 | Docker |
| Internet | Package sites of the project's languages | Squid |
| Machines, projects | This one | Daemon |
| Helpers | 8 at once, 3 levels deep | Daemon |
| Outside actions | Always ask you | Daemon |

**A helper's permit is cut out of its starter's.** It can be smaller, never larger. A report, a
web page or a memory can never widen it. Only you can.

## Keys

The agent calls the model at the address of its gate, without a key. NGINX adds it on the way
out. In our test the agent even sent a false key of its own, and it was replaced.

**Two honest exceptions:**
- **Claude Code with a subscription** needs its login inside the box. Use a separate login that
  you can cancel, and treat it as leakable. With an API key this is not needed.
- **Test keys a program must read itself**, such as a test database password. You mark each one
  as "may enter the box".

## Money

OpenRouter can make a key with a limit in dollars. Every job gets its own key, and
**OpenRouter refuses when it is used up.** When a job gives $2 to a helper, the helper gets a
new key with $2 and its own limit is lowered by $2. What is left goes back. All keys are deleted
at the end.

So the limit holds even if everything in Axon is wrong, because someone else counts.

- Requests already under way may go a little over the limit.
- **With other providers** the runtime counts by itself. That is a brake, not a wall. Set a
  monthly limit at the provider too.
- **Subscriptions have no price per request.** Those jobs are limited by time.

## The internet

- Squid sees the **name** of the address and compares it with the list. It does not open the
  encrypted content.
- Addresses inside your house are refused, even if someone puts one on the list by mistake.
- Its log is a complete list of where a job has been.
- **Reading web pages:** the agent uses the search of the model provider, so strange pages are
  opened there and not here. Opening the whole web for a job is possible, but see the next rule.

## The rule of two

A job may have any two of these three:

1. it reads text from strangers
2. it sees something private
3. it can send something out

**With all three, a hidden order in a web page can steal.** So the daemon refuses to start a job
that has both your private project and the open web, until you agree for that job.

## What cannot be undone

Publishing, paying, sending a message, pushing to GitHub. The agent never does this itself.

1. The project has a small script for it, such as `actions/publish`.
2. The agent asks: `axon act publish`.
3. You see the script, the exact version and where it goes, and tap yes.
4. Only then a **new box** is made that runs this script, with the one key it needs. The agent
   is not in it.

Each action and version has its own box name, and Docker refuses the same name twice. So it
cannot run twice by accident. If it was cut off in the middle, nobody knows whether it
happened. **It is never simply tried again**, you are asked.

## Limitations

- **An allowed address is allowed completely.** If a job may upload to a site, the gate cannot
  see what it uploads.
- **Only web traffic passes.** A database on another server needs its own line.
- A program that ignores the standard proxy setting has no internet.
- **The model provider sees what the agent sends it.**
