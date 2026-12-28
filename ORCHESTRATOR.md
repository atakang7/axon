# Stan: the orchestrator in Axon (v2)

Written 2026-12-08. Read with ROLES.md, BEHAVIORS.md, WORKING_CONTEXT.md.

## What v1 got wrong

v1 treated knowing the user as a lookup table ("stan → standard-ui") plus a
`memory_save` tool that the model calls when it feels like it. Both fail:

- **Tables don't generalize.** "my website" has seven candidates on this machine
  (`atakangul`, `atakangul-v2`, `atakangul-redesign`, `atakangul-covers`,
  `personal_blog`, `blog-static`, `gh-pages`). The right one is a fact about the
  world *now* (which repo serves atakangul.com, which one was touched last week),
  not a string mapping.
- **Casual memory rots.** Today's `memory.jsonl` (23 lines) already shows it:
  the same lesson three times in different words (`contract-first`,
  `contract-before-execution`, `contract-driven-review`), one key with two
  conflicting texts, every record scoped `project:repo` (wrong scope), and verdicts
  whose text is the injected `<AXON_MEMORY>` block itself (memory feeding on
  memory).
- **Pull doesn't happen.** A cheap model that must *remember to search memory*
  mostly won't. Context has to arrive before it decides.

## The use cases, generalized

| Example | General capability | What it actually needs |
|---|---|---|
| "hey stan colors are broken fix it" | **Grounding**: resolve vague references (nicknames, "it", "the site", "colors") to concrete things in the user's world | an index of the user's world with every name a thing is called, and a resolver that scores candidates with evidence |
| same | **Implicit standards**: apply the user's quality bar for this *kind* of task without asking | preferences indexed by *when they apply* ("UI/visual work"), not by what they say |
| same | **Situational awareness**: "broken" relative to what? | recent episodes on that entity (a worker edited `globals.css` yesterday, uncommitted) loaded with it |
| "hey fuck you" | **Proportion**: effort, tokens, tools and words proportional to the information in the message | the cheapest path is the default; nothing is loaded or saved unless something resolves |
| "workflow every 10 min" → "what kind?" | **Targeted clarification**: try to infer every missing slot first, ask only for the one that can't be inferred and changes the outcome | slot inference from context + a value-of-information rule for asking |
| "you know my website, check x, do y" | Grounding again, plus **environment choice** ("on my computer" → local scheduler) | the world index includes environments and how to run things in each |
| "done, tested, try-run?" | **Verified delivery** of something that keeps running | proof before report; the created workflow becomes a thing in the world ("stop that check" must resolve to it) |
| "leb" = leblebi | **Idiolect**: the user's own vocabulary, abbreviations, Turkish/English mix, typos | surface forms learned from use and corrections, matched fuzzily (prefix, edit distance) |
| "trading website" → clarify → URL | **Genesis + continuity**: a new long-lived thing is created and stays reachable by any later description ("the trading thing") | created artifacts registered automatically; episodes summarized and linked to them |

Five capabilities, then: **grounding, standards, proportion, continuity,
self-model** (what Stan can and cannot do). None of them is "remember this".

## Rule 1: derive what can be derived, remember only what can't

Most of "knowing everything" is not memory. It is ground truth that already
exists on disk and must be *read*, not memorized (memorized copies go stale).

**World index** (derived, rebuilt incrementally from sources, a cache you can delete):

| Source | Yields |
|---|---|
| `~/projects/*`: git remote, README title, `package.json`/`go.mod` name, `CNAME`, `vercel.json`, deploy workflows, last commit | projects, their domains and deployments, stack, activity |
| Axon session files (all of them, they carry cwd, title, edits) | episodes: what was done where, when, outcome |
| `schtasks /query` (Stan-tagged tasks), running dev servers | workflows and services that exist now |
| MCP `tools/list`, builtin tools, skills | capabilities; and by absence, limitations |

Each thing becomes an **entity card**: id, type, the names it is known by
(derived: dir, package, title, domain), facts, relations ("serves
atakangul.com", "fork of"), last activity. Cards are small and generated.

**Memory** (written with attention, below) holds only what no source has:

| Kind | Example |
|---|---|
| surface form | user said "stan" and meant `standard-ui` (evidence: m-ids) |
| taste / rule | "UI work: strong product design, Google/OpenAI/Anthropic grade; decide, don't ask" + `applies_when` |
| verdict | user rejected / accepted a result, with the quote |
| decision / intent | "the trading site is for my own decisions, not public" |
| episode summary | only when the session file alone is not enough (cross-session story) |

Every record points at entities (`about: [project:standard-ui]`) and carries
`applies_when`, evidence quotes, source, confidence, status. That is what makes
it loadable automatically.

## Rule 2: context is pushed, assembled by code before every request

The read path runs before the model sees the message. No model call, target
under 50 ms.

1. **Mention detection**: n-grams of the message (and the previous turn) against
   all surface forms: exact, prefix (`leb` → `leblebi`), edit distance, Turkish
   normalization; plus cached embeddings of entity cards for descriptions ("the
   trading thing"). Pronouns and "it" resolve to the conversation's **focus
   stack** (entities active in the last turns).
2. **Candidate scoring**: lexical match × prior (memory surface forms with
   evidence) × recency/activity × focus. Keep the top candidates *with scores*.
3. **Expansion**: for each resolved entity, its card + its 1-3 newest episodes +
   memory records `about` it.
4. **Standards**: memory whose `applies_when` matches the task (message + the
   resolved entities' types, e.g. "frontend project" + "fix") via cached vectors.
5. **Budget and render**: one block, ranked, cut to a fixed budget (~1.5k tokens),
   appended after the user message so the cached prefix stays intact.

```
<context>
refs:
  "stan" → project standard-ui (projects/standard-ui) 0.94 · you called it stan 3× (m812, m977, m1204)
standards (frontend fix): strong product design, Google/OpenAI/Anthropic grade; decide, don't ask (user, m640)
recent: 12-07 worker in standard-ui changed globals.css, chat-sidebar.tsx · uncommitted
</context>
```

Ambiguity is shown, not hidden: `"my website" → atakangul 0.71 | atakangul-v2
0.22`. The model then decides by rule 4.

The prompt prefix (role, generated capability list, the user's always-on rules)
is static between turns and served from the provider cache.

## Rule 3: memory is written with attention, off the hot path

Not a tool the busy model calls mid-task. A **consolidation job** (the same cheap
model, batched) runs when a session goes idle and at session end, over the new
transcript slice only:

1. **Signals** it looks for: explicit statements ("I like", "always", "never");
   corrections ("no, I meant X", re-asks, the user editing or reverting output);
   verdicts (accepted, merged, "perfect", "ugly"); resolutions that went
   uncorrected (a guess the user accepted strengthens that surface form);
   new entities created.
2. **Extract** candidate records, each with an evidence quote from the transcript.
3. **Verify by code**: the quote must exist in the cited message (the explorer's
   quote check, reused). Injected context blocks are excluded from evidence, so
   memory can't learn from itself.
4. **Reconcile** against existing records about the same entity and key:
   ADD, UPDATE (merge paraphrases), SUPERSEDE (newer user statement wins),
   NOOP. This step is what stops the triplicates above.
5. **Gate**: user-stated records go active at once; inferred taste needs two
   independent episodes before it leaves `candidate`.

Memory stays a plain JSONL file the user can read; standard-ui gets a memory
panel to edit or delete records. Corrections there are the strongest signal.

## Rule 4: ask or act by the cost of being wrong

Act on the best reading when it is reversible or cheap, and say what was
assumed ("fixing colors in standard-ui"). Ask one question when the top
candidate is weak *and* the action is expensive, irreversible or external, or
when a required slot has no candidate at all ("what kind of workflow?").
Never ask what memory already answers (design taste).

## Rule 5: proportion

The model chooses the cheapest of answer / ask / act / delegate. A message that
resolves to nothing and asks for nothing gets one line, no tools, no memory
write. Real work goes to a worker session (the normal Axon session in that
repo, visible in standard-ui), async; Stan replies at once and reports the
verified result later.

## Measuring it (before building the orchestrator UI)

The context assembler is the product; it gets its own eval, built from real
transcripts (Axon sessions, Claude/Codex logs):

| Case | Expected |
|---|---|
| message + conversation so far | entities resolved, standards loaded, action class (answer/ask/act) |

Scored as recall of needed context within budget, precision (noise loaded),
wrong-confident resolutions, assembly latency, and cost per turn. Every bad
turn in real use becomes a case. The consolidator gets the same: transcript in,
expected records out, duplicates counted.

## Standards and prior art used

- ACP for standard-ui ↔ Axon (separate orchestrator session; `session/load`).
- MCP for external tools; Agent Skills (`SKILL.md`) for how-tos; OS scheduler for jobs.
- Entity linking (mention detection → candidate generation → ranking) as the read path.
- Consolidation pattern from Mem0 (extract, then ADD/UPDATE/DELETE/NOOP) and
  Letta's sleep-time memory agents; retrieval scoring by relevance × recency ×
  importance from Generative Agents. Temporal facts as in Zep/Graphiti, but kept
  in JSONL + in-memory index: thousands of records need no graph database.

## Build order

1. **World index**: projects (fs, git, README, CNAME, package), episodes from
   session files, scheduled tasks, capabilities. Entity cards.
2. **Memory v2 schema**: `about`, surface forms, `applies_when`, evidence,
   status; migrate and clean the 23 existing records.
3. **Context assembler** + its eval from real transcripts. Iterate here until
   it is right; everything else depends on it.
4. **Consolidator** + its eval. (Written, never connected to anything, taken
   out again on 2026-12-28; git has it.)
5. **Orchestrator profile and session** over ACP; `delegate` to worker sessions.
6. **Skills** loader + `schedule-workflow`.
7. **standard-ui**: Stan view on ACP, memory panel; remove the uncommitted
   server-side prototype (ChatGPT-via-Chrome brain, text `<tool_call>` parsing,
   prompt-file memory).

## Later: the session book

Already implied by the world index: episodes per project, rendered as a
changelog. Not now.
