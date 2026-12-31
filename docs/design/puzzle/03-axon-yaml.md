# 03 One axon.yaml is the agent

## Why

This is the piece the whole design is named after. Today what makes Coder *Coder*
is spread over Go code, a settings file, a project file and prompts inside the
runtime. Nobody can hold it in their hands. You can't read what an agent is, copy
it, compare two of them or sign one.

When everything is in one file, building a new agent is writing a page, not a
program. And the file becomes the thing that later pieces can protect: you can
only sign, version and approve something that exists in one place.

**Listed means allowed** comes from Kubernetes, and we loved it. A tool in the
file is on. A tool marked `off` is off. A tool that isn't there doesn't exist for
that agent. You can read an agent's whole power from its file, and forgetting
something leaves it out instead of letting it in.

Today it's the other way around: built-in tools come by themselves and can only be
taken away.

There is also a name problem. Two different files are called `axon.yaml` today,
one for the person's settings and one for a project. One word should mean one
thing. `axon.yaml` is the agent.

## What we turned down

- **A place in the file for "permissions".** The list of tools already is the
  permission. Two lists would disagree one day.
- **Letting plugs' settings into the runtime's types.** Each plug reads its own
  part. A new plug can bring any settings and the runtime stays the same.
- **Secrets in the file.** It will be shared, copied and signed. It names a secret
  and never holds one.

## True when it's done

- Coder starts from its file alone. Its prompt, tools and defaults are in the file,
  or in text files it points to, and not in the runtime.
- The smallest agent works: a name, one line of instructions, a model, sessions in
  RAM, no tools.
- An unknown field, tool or plug stops the start and says which line is wrong.
- A person's old settings still load, and the two meanings of the name are gone.
- With tools in the file, "excluding" built-in tools is no longer needed anywhere.

## Prove it

- Write a new agent that never existed, in YAML only, and use it for a real job.
- Remove `shell` from Coder's file and ask it to run a command. The model was never
  told about a shell, and a call to it made up by the model is refused.
- Capture the instructions and tool list that Coder sends to the model today.
  Afterwards they are the same.

One trap worth knowing: our YAML library reads a bare `off` as the *word* "off"
unless it is told to expect a yes or no. A tool that is off must never turn on
because of that.

## Leave alone

What Coder says and does. This piece moves Coder into a file. It doesn't improve
Coder.

## Learned

Parsing manifests via `yaml.Node` lets us catch both unknown fields/tools/plugs with exact line numbers and the YAML v3 bare `off`/`no` scalar trap in one place, while delegating plug-specific `model:` keys to `ModelPlug.Controls()`. Embedding Coder's `coding/config/coder/axon.yaml` and `coder.md` via `fs.FS` lets Coder start through the exact same `LoadManifestFS` + `NewFromManifest` path as any user-authored `axon.yaml`, and filtering `whereHint` by enabled manifest tools ensures removing `shell` removes every trace of bash/Shell from both tools and prompt.
