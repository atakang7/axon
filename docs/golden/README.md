# Axon: the plan

**Axon is one operating system for your whole house. An agent is a program you run on it.**

![The whole house](0-whole.png)

Three ideas carry everything:

1. **An agent may be tricked or crash at any moment, so it holds nothing that matters.** Keys,
   the internet and the only good copy of your files are on the other side of a wall.
2. **We wrap, we do not build.** Docker, git, SQLite and Tailscale do the work. Axon is the thin
   layer that makes them feel like one thing.
3. **One place decides: the LAB.** Every other machine only needs Docker.

**Status: second version, after two outside reviews.** They found real holes in the first.
[What the reviews changed](18-reviews.md) lists every one. This is the goal, not today's code.
Where a claim was tried out, [Tests](17-tests.md) shows the result.

**Short on time?** Read chapters 2 and 3. They are the whole plan.

## Contents

**The idea**
1. [Why it is built this way](01-why.md)
2. [What we wrap](02-what-we-wrap.md): every feature, and the existing tool that does it
3. [One order, start to end](03-one-order.md): every part, in the order it is used

**The house**

4. [The box](04-box.md): where every program runs, and how it talks
5. [The gate](05-gate.md): keys, money, and reading the web
6. [Tools and packages](06-tools.md): how a box gets what it needs without the internet
7. [Files](07-files.md): why no edit is ever lost
8. [The LAB](08-lab.md): the book, crashes, and other machines
9. [Teams](09-teams.md): agents that start agents
10. [Memory and history](10-memory.md): what the house knows

**The agent**

11. [The runtime](11-runtime.md): the engine inside an Axon agent
12. [The coder](12-coder.md): the engine, made good at software
13. [Build your own agent](13-build-an-agent.md)

**Using it**

14. [Faces](14-faces.md): voice, dashboard, terminal, phone
15. [Running the house](15-running.md): install, publish, backup, cost

**What a reviewer asks**

16. [Security, failures and limits](16-security.md): the worst case, and what is not protected
17. [Tests](17-tests.md): what was tried, and what came out
18. [What the reviews changed](18-reviews.md): every finding, and the answer

**Building it**

19. [The way there](19-the-way-there.md): what is kept, what goes, and in which order
20. [Still open, and words](20-open.md)

The drawings can be edited: open `axon.excalidraw` in Excalidraw.
