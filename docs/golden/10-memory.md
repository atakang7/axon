# 10. Memory and history

[Contents](README.md) · Before: [Teams](09-teams.md) · Next: [The runtime](11-runtime.md)

Three things are easy to mix up:

| | What | Lives | Like in a computer |
|---|---|---|---|
| **Attention** | What the agent has in mind right now | In the question to the model | Working memory |
| **History** | Everything every agent did | ClickHouse | The archive |
| **Memory** | The few lines worth keeping | Text files on the LAB | The notes on your desk |

## Memory

One fact per file, in folders, in git. You can read, correct and delete it with any editor.

```
memory/
  you/            answers-short.md
  shop/           payment.md
```

```
The shop uses Stripe, in test mode until the owner says otherwise.

from: you, 3 March, by voice
```

- **Who reads:** a job gets a copy of `you/` and of its own project's folder, at most 20 facts in its
  first message. It never sees facts about other projects.
- **Who writes:** you, at once. **Agents only suggest**, and you accept with a tap. A hidden order in a
  web page is gone when the job ends. In memory it would come back every day.
- Facts are given to agents as notes, never as orders.

Settings, saved agents and the publish scripts live in the same way, next to `memory/`. Agents can
suggest changes there too. Keys are never in it.

## History

Every line an agent prints goes to **ClickHouse on the LAB**, as sessions do today. There you can search
and compare everything, for years.

1. Docker keeps the lines where the job runs.
2. The LAB copies them to a file, and from there to ClickHouse.
3. If ClickHouse does not answer, nothing stops. What is missing is sent when it is back.

ClickHouse is the archive, never the truth about what is running. That is [the book](08-lab.md#the-book).

## Limitations

- Search by words misses other words for the same thing.
- If you never look at the suggestions, the house learns only what you say.
- Nobody can guarantee that an agent uses a fact it was given.
- Output can contain private things, so ClickHouse knows as much as your agents do.
