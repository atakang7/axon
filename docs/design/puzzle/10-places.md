# 10 Every part has its own place and name

## Why

Axon is an ecosystem: a runtime, agents made from it and windows to talk to them.
But the folder of the terminal program also holds the VS Code bridge, the ACP
adapter, the voice link and the saving of sessions. From the outside everything
looks like one program called `axon`, so nobody can see what depends on what.

Names do the same damage. The tools Voice uses to talk to your agents live in
`env/fleet`, a word that says nothing, and among them is a tool for a board we
already deleted. When a name doesn't say what a thing is, people keep it because
they are afraid to touch it.

A window is something you can close while the agent keeps working. That is the test
for what belongs where.

## What we turned down

- **A repository for each part.** They change together, and one repository keeps
  that simple.
- **Renaming what people type.** The commands and settings people use stay.

## True when it's done

- Each part in the README's table of names has one place, and its name says what it
  is.
- Dependencies point one way: windows and agents use the runtime, and the runtime
  uses none of them. No window imports another window.
- Tools that belong to Voice live with Voice.
- What is left of the removed board and its cards is gone.
- `CONTRIBUTING.md` and the architecture page describe the repository as it is.

## Prove it

Extend the boundary test so it covers every part and not only the runtime. Then
build each window alone, with the other windows' folders taken away.

## Leave alone

Behaviour. Nothing a person sees or types changes in this piece.

## Learned

Half of what was in the way had no user. The daemon still answered eight
addresses of the deleted board, and only our own tests ever called them. Before
giving a thing a better place, look for who uses it.

The cards themselves stay for now, because a finished job still comes back through
them. They go with piece 11.
