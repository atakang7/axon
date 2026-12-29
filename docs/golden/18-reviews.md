# 18. What the reviews changed

[Contents](README.md) · Before: [Tests](17-tests.md) · Next: [The way there](19-the-way-there.md)

Two reviewers read the first version. Both said: **build it after changes.** We did not simply believe them.
Where possible we tried it.

## They were right

| What they found | Tried? | Now |
|---|---|---|
| Folders as job records lose, repeat and revive jobs | Yes, 15 of 60 repeated | [A book](08-lab.md#the-book) |
| The publish script comes from the project and gets the key | Follows from the text | [Nothing from the project runs there](15-running.md#publish) |
| A project's Dockerfile walks around the wall | Yes | [Ignored](06-tools.md#which-base) |
| The provider's web tools walk around the wall | Refusing them, yes | [The gate reads the question](05-gate.md) |
| A shared package folder infects later jobs | Yes, the new way | [Images](06-tools.md) |
| Package sites are also a way out | Follows from the text | Boxes have no internet at all |
| Voice reads strangers' text and can give orders | Follows from the text | [Listener and reader](14-faces.md#voice) |
| Every job sees facts about all projects | Follows from the text | [Only its own](10-memory.md#memory) |
| Moving money between running keys goes wrong | Not tried | [Fixed pieces](05-gate.md#money) |
| A second copy that sleeps misses versions | Yes | [Backup with a visible date](15-running.md#backup) |
| A brain on every machine costs more than it gives | Follows | [Only the LAB decides](08-lab.md) |
| Folders of the machine do not connect well on Windows | Not tried | None are connected any more |
| A reused box name does not prevent publishing twice | Yes | The book notes it |
| "It printed something" is not progress | Follows | [Said openly](09-teams.md#active-is-not-the-same-as-useful) |
| The agent can change the test command | Follows | [Your command, and the old tests](12-coder.md#proof) |
| A stopped helper on a sleeping PC comes back | Follows | [End time, deleted key, attempt number](08-lab.md#other-machines) |
| Two pages contradicted each other about working without Tailscale | Follows | [Settled](08-lab.md#who-may-talk-to-it) |
| 1,500 lines was not honest. One said about 1,700, the other 4,000 to 7,000 | Cannot be, before it is written | We expect 2,000, because much was dropped. And [a list of duties](02-what-we-wrap.md#what-we-do-write) |

## We found while checking

- **A picture given as a web address** is also a way out: the provider opens it. Now refused.
- **The clock in very small images** can be blocked by the program it should stop.
- **Other machines need no Axon program at all.** Docker over SSH is enough to run boxes. One reviewer
  suggested the way. The first plan's shared mailbox folders would have stood in it, so text output and
  Docker's own volumes replace them.
- **Installing packages can be made safe** by separating it: download without running, then run without internet.

## We do not agree

| They said | Why not |
|---|---|
| Delete the voice, use a text field to confirm | Talking to the house is the point of it. Separating listener and reader solves the problem they found |
| A test page can approve things on the dashboard | They assumed one shared address. With its own address the browser marks it and it is refused. Tried |
| Keep only two of the four ways to build an agent | The other reviewer liked them, and they add almost no code. The test runner is only ordinary jobs |
| Replace memory by one text file | One fact per file is just as simple, and says where each came from |
| A database that is attacked runs as administrator | It runs as its own user, also in the original image. We also removed all rights |

## Still their best point

**Nothing of this has run on the real LAB and PC.** One would test exactly that first. The other wants it
checked before any machine but the LAB is allowed. No text can answer it, so it is
[step 1](19-the-way-there.md#the-order).
