# 11. Memory

[Contents](README.md) · Before: [The daemon](10-daemon.md) · Next: [The runtime](12-runtime.md)

**Memory is a git folder of small text files, one fact per file.** You can read it, correct it
and delete from it with any editor. An agent searches it with `grep`.

Three things are easy to mix up:

| | What | Lives | Seen by |
|---|---|---|---|
| **Attention** | What the agent has in mind right now | In the model request | That agent |
| **Diary** | Everything it did in this job | The job's folder | That agent, and you |
| **Memory** | The few lines worth keeping | The house | Every agent and your voice |

It is like a computer: attention is working memory, small and gone at the end. The others are
the disk.

## A fact

```
shop-payment.md

The shop uses Stripe, in test mode until the owner says otherwise.

about: shop
from: you, 3 March, by voice
```

- **One fact, one file.** Two agents can add facts at the same moment without a conflict.
- **It says where it came from.** So a wrong one can be traced.
- Being a git folder, it has a second copy and undo, like every project.

## Who may write

**You, at once. Agents only suggest.** What you say to your voice goes in directly. What an
agent wants to remember waits on the dashboard for your yes.

**Why so careful?** A hidden order in a web page is gone when the job ends. In memory it would
come back every day. Facts are also given to agents as notes, never as orders.

## Who reads

Every box has the folder, read only. Before a job starts, at most 20 facts about you, the
project and the words of the order are put in its first message. It can search for more.

## Settings and saved agents

They live in the same git folder and follow the same rule: agents suggest, you accept.
Otherwise an agent could give itself more rights. **Keys are never in it.**

## Limitations

- Search by words misses other words for the same thing.
- If you never look at the suggestions, the house learns only what you say.
- Nobody can guarantee that an agent uses a fact it was given.
