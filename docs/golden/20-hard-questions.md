# 20. Hard questions

[Contents](README.md) · Before: [Limits](19-limits.md) · Next: [From today](21-from-today.md)

**So Axon is only some scripts around Docker?** The house is, on purpose. The value is in the
agents, in working safely by default, and in one voice for everything. Not in writing Docker
again.

**Why not Kubernetes? It exists too.** It manages hundreds of servers for a team. One person has
three machines, two of which sleep. It would need more care than the agents.

**Folders instead of a database? Really?** A database would be a second truth beside Docker, and
the two would disagree after a crash. There are tens of jobs, not millions. Folders can be read
with `ls`.

**Why not one main server? It would be simpler.** Yes. But nothing works when it is off. We take
most of that simplicity anyway: every project and every job has one owner.

**Why not let the agent work in the real folder?** Two agents, or an agent and you, would
overwrite each other. It is also the difference between "undo" and "gone".

**Why not a shared network folder?** We built one, and it works between Linux machines. See
[the comparison](07-files.md#why-not-one-shared-folder).

**Why should an agent not have the whole internet?** It has packages and search. What it lacks is
a way to send your work to an address a stranger chose.

**Money depends on OpenRouter. Is that not a tie?** Yes, for the hard limit. Others work with a
softer one. A limit counted by someone else is worth more than one we count ourselves.

**Your container could be broken out of.** Yes. Then the attacker is on that machine, with what
that machine has. That is why keys go only to machines you choose, and why the LAB can use
gVisor.

**Can an agent cheat the checks?** It can weaken tests, so changes to tests are shown first. The
check runs in a box the agent never touched.

**What would make this plan wrong?** If a big provider offered the same across your own machines,
with your keys staying at home. Then use that. The agents you built are only text and scripts and
would move along.

## Roads not taken

| Idea | Why not |
|---|---|
| **A guard program of our own for each job**, with keys, money and rules. It was in the first draft of this plan | NGINX, Squid, OpenRouter and Docker do all of it |
| **An order database.** Also in the first draft | A folder and Docker's own list are enough |
| **Tailscale built into our program** | Its ready-made container does the same |
| Agents inside the daemon, as today | One crash or update ends them all |
| Memory in a database | You could not read or fix it yourself |
| Trusting instructions such as "never delete" | Works until it does not |
| Docker's normal internal network | It reaches programs on the machine. [Tested](23-tests.md) |
| Letting boxes start boxes | That needs Docker inside, and with it the whole machine |
