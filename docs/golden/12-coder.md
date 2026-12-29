# 12. The coder

[Contents](README.md) · Before: [The runtime](11-runtime.md) · Next: [Build your own agent](13-build-an-agent.md)

**The coder is the runtime plus what makes it good at software: instructions, tools and
checks.** It uses only what the runtime offers to everyone. If the coder needed a secret way in,
the runtime would be wrong.

## Tools

| | What it wraps |
|---|---|
| Look | Files, `ripgrep` for search, `git` for history |
| Change | Edit part of a file, write a file. Undo is `git` |
| Run | The shell |
| See | A normal browser, controlled by Playwright: open the page, click, take a picture |
| House | The [`axon` commands](04-box.md#asking-the-house-for-something) |
| Second opinion | One question to a different model. Today's "brother" becomes this |

Few and well known. Models are trained on tools of this shape and use them best.

## What it knows at the start

How the project is laid out, how it is built and tested, what its authors wrote for agents
(`AGENTS.md`, a common standard), and what the house remembers about it. Code collects this, not
the model, so it is quick, free and the same each time.

## How it works

1. **Understand.** Read what the order touches. If the order can mean two very different things,
   ask, once.
2. **Say what "done" means** in a few checkable lines. This goes in the report.
3. **Change** in small steps. After each edit it hears at once if the file no longer builds.
4. **Check** with the project's own tests, and by using the thing: open the page, call the
   program.
5. **Have it reviewed**, if it is more than a small change: a fresh agent gets the order and the
   change, nothing else. It did not write it, so it is not in love with it.
6. **Report.**

Small jobs skip steps 2 and 5. Changing a word should not need a committee.

## Proof

**The agent's word is not enough.** When it says done, the LAB starts one more box with the exact
version it handed back and runs the checks there. The report shows those results, not the agent's.

**Which checks?** Not the ones the agent may have changed:

1. **The command is yours.** It is stored on the LAB when you add a project, such as `npm test`.
2. **The old tests run too.** The test files from before the change are run against the new code. So a
   test the agent weakened or removed still counts.
3. **What could cheat is shown first:** changes to tests, build files, package lists and scripts.

| In every report | From |
|---|---|
| What changed | git |
| Your checks, with the old tests and the new ones | The fresh box |
| Pictures | The fresh box |
| What was not tested, and why | The agent |
| Cost | OpenRouter |

This also catches "works on my machine": what was only installed in the agent's own box is
missing in the fresh one.

**This is strong evidence, not proof.** The new code itself runs in that box, and code that wants to can
recognise a test and behave. For that there is only one remedy: someone reads the change.

## Limitations

- Sometimes an old test must fail, because you wanted the change. The report says which, and you decide.
- Without tests, proof is only "it builds, and here is a picture". The report says so.
- Taste cannot be checked by code. You look at the picture.
- Very large projects do not fit in any model's view. The coder searches well, but can miss
  something far away.
