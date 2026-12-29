# Axon: the plan

**Axon is one operating system for your whole house. An agent is a program you run on it.**

![The whole house](0-whole.png)

Two ideas carry everything:

1. **An agent may be tricked or crash at any moment, so it holds nothing that matters.** Keys,
   the network and the only good copy of your files are on the other side of a wall.
2. **We wrap, we do not build.** Docker, git and Tailscale already do almost all of this. Axon
   is the thin layer that makes them feel like one thing.

**Status: plan, waiting for the owner's approval.** This is the goal, not today's code.
[From today to the plan](21-from-today.md) says what exists. Where a claim was tried out,
[Tests](23-tests.md) shows the result.

**Short on time?** Read pages 2 and 3. They are the whole plan.

## Contents

**The idea**
1. [Why it is built this way](01-why.md): the goal and the ten rules
2. [What we wrap](02-what-we-wrap.md): every feature, and the existing tool that does it
3. [One order, start to end](03-one-order.md): every part, in the order it is used

**The house**

4. [The box](04-box.md): where every program runs
5. [The mailbox](05-mailbox.md): how a program talks to the house, and what a plugin must do
6. [The gate](06-gate.md): keys, money, internet, permission
7. [Files](07-files.md): why no edit is ever lost
8. [Jobs](08-jobs.md): why no order is ever lost
9. [The Fleet](09-fleet.md): teams, limits, reports
10. [The daemon and the machines](10-daemon.md): Docker, Tailscale, and what Docker cannot do
11. [Memory](11-memory.md): what the house knows

**The agent**

12. [The runtime](12-runtime.md): the engine inside an Axon agent
13. [The coder](13-coder.md): the engine, made good at software
14. [Build your own agent](14-build-an-agent.md): from a one-line script to a new product

**Using it**

15. [Faces](15-faces.md): voice, dashboard, terminal, phone
16. [Running the house](16-running.md): install, update, backup, cost, cleaning up

**What a reviewer asks**

17. [Security](17-security.md): what is protected, from whom, and what is not
18. [When things break](18-when-things-break.md): every failure and what happens
19. [Limits](19-limits.md): what Axon cannot do
20. [Hard questions](20-hard-questions.md): and the roads not taken

**Building it**

21. [From today to the plan](21-from-today.md): what is kept, replaced and removed
22. [The building order](22-building-order.md): each step, and the test that ends it
23. [Tests](23-tests.md): what was tried, and what came out
24. [Still open](24-still-open.md): decisions only the owner can make
25. [Words](25-words.md): every term in one line

The drawings can be edited: open `axon.excalidraw` in Excalidraw.
