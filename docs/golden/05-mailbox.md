# 5. The mailbox

[Contents](README.md) · Before: [The box](04-box.md) · Next: [The gate](06-gate.md)

**A program talks to the house by writing text files into a folder.** That is the whole
agreement between Axon and a plugin. Every language can do it, you can watch it with `ls`, and
a file is still there after a crash.

## Two ways to be a plugin

**The simple way: be a program.** Nothing to learn.

| Axon gives | The program gives back |
|---|---|
| The order, as text on its input and in `/axon/in/order.txt` | The result, as text on its output |
| The project in `/work` | Changed files in `/work` |
| | Exit code 0 for done, anything else for failed |

A one-line script that counts words is a full member of the house.

**The talking way: use the mailbox.** For programs that ask, report progress or lead others.
A small script called `axon` writes the files for you, so anything with a shell can use it,
Claude Code too:

| Command | Meaning |
|---|---|
| `axon say "half done"` | Tell what is going on |
| `axon ask "Blue or green?"` | Ask whoever gave the order, and wait |
| `axon next` | Wait for the next message |
| `axon done "..."` | Finish, with this result |
| `axon start NAME "job"` | Start a helper. Options: worker, machine, money, time |
| `axon start NAME --on pc -- make test` | Run a plain command on another machine, on exactly this version |
| `axon send NAME "..."` · `axon stop NAME` · `axon list` | Lead one's own helpers |
| `axon remember "..."` | Suggest a fact for [memory](11-memory.md) |
| `axon act publish` | Ask for [something that cannot be undone](06-gate.md#what-cannot-be-undone) |

## How it works

`axon start tester "Test the shop"` writes `/axon/out/req/7`:

```
start
name: tester
Test the shop
```

The daemon reads it, does it, and writes the answer to `/axon/in/7`. The file is written under
another name first and then renamed, so nobody ever reads half a request.

**The same request is never done twice**, because a helper's folder can only be made once.
After a crash the daemon looks at the requests without an answer and goes on.

## How the daemon reads safely

A box could put a trap there, such as a link that points to a secret file on the machine. So
the daemon accepts only small, normal files and cannot leave the folder. Go, the language Axon
is written in, has this built in. We set three such traps, and all were refused.

## The workers we ship

Claude Code, Codex and Antigravity are complete agents. Each gets a **wrapper**: a script in
its image that starts the tool with the order and passes its answers on. That script is all the
code Axon has about them.

## Limitations

- Files are for messages, not for streams. A new message arrives after about a second.
- **Text can lie.** `axon done "all tests pass"` proves nothing. That is why
  [results are checked](13-coder.md#proof) by someone else.
- These commands never change their meaning. New ones may be added.
