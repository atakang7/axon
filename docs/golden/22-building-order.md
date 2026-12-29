# 22. The building order

[Contents](README.md) · Before: [From today](21-from-today.md) · Next: [Tests](23-tests.md)

**Each step is useful by itself, and ends with a test on a real machine, not with "the code is
written".** Today's version keeps working until step 4 replaces it.

| | Step | It is finished when |
|---|---|---|
| 0 | [Fix first](21-from-today.md#fix-first) | Each problem has a test that failed before and passes now |
| 1 | **One box.** Compose file, gate, mailbox | An Axon agent, Claude Code and a plain script each do a real job in a box. A program that attacks on purpose tries every line of the [worst case](17-security.md#the-worst-case-played-through) for one box, and fails |
| 2 | **Versions.** Home, parcel, `axon take` | Two agents and you change one project at once. Nothing is lost, and you decide the one real conflict |
| 3 | **Crashes** | Boxes, gates, daemon and Docker are ended at random 1,000 times. Every order has exactly one result |
| 4 | **Teams.** Helpers, reports, proof. The old way is removed | "Finish the shop" on one machine, with Claude Code as a helper and proof from a fresh box |
| 5 | **The house.** Tailscale, second machine, second copy | [The order from page 3](03-one-order.md) on the real LAB and PC. Then the LAB is unplugged in the middle |
| 6 | **Faces** | A whole day only with the phone |
| 7 | **A clean runtime.** The coder on top of it | A cooking agent is built with the runtime, and no line about code is in it. The coder does as well as before on the test cases |
| 8 | **Your own agents** | You build one without help, only from page 14 |
| 9 | **Memory** | What you tell your voice is known to an agent on another machine. A hidden order in a page does not get in |
| 10 | **Hands** | A Windows program is built by an order from the phone, and one key stops everything |

**Why this order?** The box comes first because everything stands on its walls, and walls added
later never fit. Versions come before the second machine, because two machines with a wrong way
of sharing files destroy work. Memory comes late, because it can carry a trick from one job to
the next.

**The riskiest step is 2.** If working with versions feels slow or gets in your way, the plan
must change there. So it comes early.
