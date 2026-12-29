# 1. Why it is built this way

[Contents](README.md) · Next: [What we wrap](02-what-we-wrap.md)

## The goal

You say what you want, from any device. The house does it on whatever machine fits, with
whatever agent fits, and comes back with a result you can trust. You never think about
machines, files, versions, keys or installed software.

## The one problem behind all others

An agent reads text and acts on it. Some of that text was written by strangers: web pages,
packages, issues, mails. A model cannot reliably tell an order from you apart from an order
hidden in a page. It also makes mistakes, and programs crash.

So Axon does not try to build an agent that never fails. **It builds a house in which a
failing agent cannot do much harm.**

## The ten rules

| | Rule | Because |
|---|---|---|
| 1 | **Use what exists. Write only the glue.** | Docker and git are tested by millions. Our own version would be tested by you |
| 2 | **Axon remembers nothing itself.** Docker, git and plain folders do | What has no memory cannot lose it, and can restart at any time |
| 3 | **Every program runs in a box.** | A wall works even when the model is fooled. An instruction does not |
| 4 | **Whatever matters is held outside the box.** | What an agent never had, it cannot leak or destroy |
| 5 | **Everything has one owner.** | Two writers without a rule lose work |
| 6 | **Work names an exact version, never "the latest".** | "Latest" means something else on every machine |
| 7 | **Any part may die alone.** | A crash or an update must not take the others with it |
| 8 | **Rights only shrink on the way down.** | A helper can never do more than the one that started it |
| 9 | **A result is checked by someone other than its maker.** | An agent that says "tests pass" is only a claim |
| 10 | **Nothing fails quietly.** | You cannot fix what you are not told |

There are also no special agents. "Orchestrator", "coder" and "tester" are names you give.
What an agent is, is only what it was told and what it may do.
