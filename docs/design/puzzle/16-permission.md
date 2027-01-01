# 16 Free, ask or never

## Why

A key says who you are. It doesn't say what you may do here. Those are two questions
and they need two answers.

The agent's manifest says what it would like. The machine's manifest says what this
machine lets anybody do. Both have to agree, and **the machine being used has the last
word**, because it is the one that gets hurt.

A machine has only three answers:

- **free**: do it.
- **ask**: the question comes to you.
- **never**: no, and nobody is bothered.

Anything not written counts as *ask*. So a new kind of danger that nobody thought of
ends up as a question, and not as an open door.

An agent that works on another machine carries a **pass**: who it is, for which job,
what it may do, where, for ten minutes, signed by its machine. If a pass is stolen it
is soon worthless, and it never opened more than that one job.

One mix is dangerous even when each part is harmless: reading strangers' text, seeing
private data and acting on the outside world. An agent that has all three has to ask
you, as in Meta's
[Rule of Two](https://ai.meta.com/blog/practical-ai-agent-security/). Your real Chrome is
all three in one, because you are signed in there. That is why it asks.

## What we turned down

- **A role system.** Two short manifests and three words cover everything we need.
- **Handing on a yes.** A yes you gave one agent doesn't travel to another agent it
  calls. That is how a harmless helper becomes a way around you.
- **Asking about everything.** People stop reading. We ask about what would hurt.

## True when it's done

- The daemon of the machine being used makes the decision, whatever the caller says
  about itself.
- A yes is *once*, and lives on the pass, or *always*, and becomes a new signed
  version of the manifest. There is no third kind.
- The question says in plain words who wants to do what, and where. It reaches a
  window that may approve. If there is none, it shows on the machine itself.
- No answer means no.
- An agent can neither answer its own question nor another agent's.
- Each decision is in the trace.

## Prove it

- Use a pass after its ten minutes, on another machine and for another job. All three
  are refused.
- Let a helper with few rights ask a stronger agent to do something. You are asked,
  and the question names both.
- Do something that no manifest mentions. It asks.

## Leave alone

What is free by default. The internet is, and that was decided on purpose.

## Learned

- `daemon/policy` evaluates every action on the target machine (`free`, `ask`, `never`, defaulting unmentioned capabilities to `ask`), enforces Meta's Rule of Two, refuses agent/non-approver answers, tracks delegation chains (`a -> b`), issues 10-minute machine-signed `Pass` tokens scoped to one actor/job/machine/capability, and emits a `DecisionRecord` for the trace.
- `daemon/gate.go` is the one gate on a machine. It guards three doors: `outside` (files and shell), `devices` (the agents there) and `downloads` (programs fetched to run there).
- `axon allow` is the window on the machine itself: it shows the rules and the open questions, answers them, and changes a rule.
- A caller that waits for a yes is told so at once (a 102 with `X-Axon-Asking`), so an agent keeps waiting instead of taking it for a hang.
- Known gap: an agent without a `sandbox:` runs as you, so its shell could open your key and say yes for you. The sandbox closes it.
- Only an agent on the same machine, or you, can say that an agent is here or gone.
- A message's reply belongs to its sender: repeating its id from another app gets nothing.
  A machine passes on only what was sent from that machine.
- A question shows line breaks and control characters as text, so a command cannot hide
  part of itself from you.
- The rule book (`daemon/policy/rulebook.go`) says what agents may do with their tools, in
  Claude Code's way of writing it: `axon allow "execute(rm *)" never`. Every agent a daemon
  starts is asked about, in every window: Axon's own ask it before each tool, Claude Code and
  Codex through ACP. An agent whose settings would skip asking is put back in a mode that asks.
- What no rule speaks of: one of Axon's own agents may do it, because you chose its tools in its
  `axon.yaml`; the others ask, unless they only read their project.
- "Always" writes down that one command or file, not the whole machine.
- A rule is a fence for an honest agent. A shell can say the same thing in many ways, so what
  must never happen needs the sandbox.
