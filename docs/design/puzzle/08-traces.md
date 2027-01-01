# 08 The traces bridge

## Why

When a voice request goes to Coder, and Coder asks a reviewer, and something goes
wrong, the question is: who called whom, and what came back? No single session can
answer that, because each one knows only its own agent.

A trace is service-to-service history, and agents fit it perfectly. Everything an
agent does is a call to somebody else: a model, a tool or another agent. Each call
is a span that knows its parent, and one thing you asked for is one trace.

Traces are also the most valuable thing Axon makes. The answers in them were paid
for and never come back. With them you can find what went wrong, compare two
versions of an agent, or give Axon Bench real work. Today they belong to the
terminal window, their lines don't know their parent, and they are deleted after
14 days like cheap logs.

The runtime already says what is happening so that windows can draw it. Telemetry
is one more listener, which is why it can be a plug.

## What we turned down

- **Our own trace format.** OpenTelemetry has names for agent, model and tool
  calls. They are still marked as in development, and that is another reason for a
  plug: if a name changes, one piece changes.
- **Traces as a kind of log.** Logs are about the program, and traces are about the
  work.

## True when it's done

- Every model call, tool call and agent call is a span with a parent, whichever
  window started the job.
- A job that passes through several agents is one trace.
- Traces go to ClickHouse and stay until you say otherwise.
- Their names follow OpenTelemetry's GenAI conventions.
- With the plug off, nothing is written. With the database away, no agent slows
  down or fails.
- The cost and time maps still work, and read from here.
- Secrets never reach a trace.

## Prove it

Ask for one job that uses a tool and a second agent. Open the trace: one root, no
span without a parent, and its cost equals the sum of its model calls. Then put a
known fake secret into a tool's output and search all stored traces for it.

## Leave alone

What the windows show while an agent works.

## Learned

A span is written when it ends, so a killed agent's trace has no turn around its
last calls. Readers have to live with that. An agent started by a command dies
with that command, before its copy is sent, so whoever closes next sends what
dead programs left behind. The old log sat between the loop and the model and
hid which model it was: with tracing on, Coder never got the part of its prompt
that says so. Now it does. A file here is removed only when the database has all of
it: traces from before this piece were never sent, so they stay.
