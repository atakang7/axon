<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="assets/hero.png">
    <img src="assets/hero.webp" alt="Say it. It happens. Axon builds what you ask for, on any of your machines, and brings you the result." width="100%">
  </picture>
</p>

<p align="center">
  <a href="#get-axon"><b>Get Axon</b></a> ·
  <a href="#where-it-is-going">Where it is going</a> ·
  <a href="https://atakang7.github.io/axon/">Docs</a> ·
  <a href="https://github.com/atakang7/axon/releases/latest">Latest release</a>
</p>

Hold a key and say what you want. Axon picks up the work, stays quiet while it
does it, and comes back when there is something worth seeing. If it isn't
right, say so. The agent that made it fixes it.

<p align="center"><img src="assets/story.png" alt="You ask for a café page by voice. You see it, say 'make it darker', and the page turns dark." width="100%"></p>

## What you get

**A voice that gets things done.** Hold Right Ctrl and talk, from any app.

**All your machines as one.** Work can run on your PC, a server or a GPU box, and
you ask from wherever you are.

**It looks at its own work.** Axon opens the page it made and takes screenshots to check it.

**A memory.** It remembers your projects and picks up where you left off.

**Your choice of model.** Use OpenRouter, a local model through Ollama, or any
OpenAI-compatible service.

<p align="center"><img src="assets/editor.png" alt="Axon in the editor, showing an edit, a screenshot of the finished page, and an undo button." width="100%"></p>

## Get Axon

**1. Install it** on Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.ps1 | iex
```

This one brings Axon Desktop too. On macOS and Linux, end the line with `sh -s desktop` to get it.

<a id="configuration"></a>
**2. Give it a model.** Get a key from [OpenRouter](https://openrouter.ai/keys), then create two files in `~/.config/axon/`:

```yaml
# axon.yaml
provider: openrouter
model: deepseek/deepseek-v3.2
providers:
  openrouter:
    base_url: https://openrouter.ai/api
    api_key: ${OPENROUTER_API_KEY}
    models:
      deepseek/deepseek-v3.2:
```

```bash
# .env
OPENROUTER_API_KEY=sk-or-...
```

**3. Ask for something.**

| To use it from | Run |
|---|---|
| a project folder | `axon` |
| your voice | `axon voice`, or `axon voice install` to start it at every login |
| VS Code | install [axon-ui.vsix](https://github.com/atakang7/axon/releases/latest/download/axon-ui.vsix) with **Extensions: Install from VSIX** |

An agent stands behind every window, and you pick which one: `axon -agent <axon.yaml>`,
`axon voice -agent <axon.yaml>`, or the `axon.agent` setting in VS Code.

**4. Join another machine.** Run `axon env` on both. They find each other, and each
waits for your yes. Say it once on each machine:

```bash
axon key                  # who is in, who waits
axon key approve laptop   # let it in
```

The machine being used has the last word. The first time an agent from elsewhere,
your voice or a download wants something there, it asks you:

```bash
axon allow                   # what waits, and the rules
axon allow <question> once   # or: always, no
```

## Where it is going

Voice, terminal and editor all plug into the same Axon. Each new place to
ask from, and each new machine to work on, joins the same way.

<p align="center"><img src="assets/ecosystem.png" alt="Works today: your voice, editor, browser, terminal and servers. Where it is going: chat apps, wearables, home devices, shared skills, teams and your own apps." width="100%"></p>

The outer ring is direction, and it isn't built yet. If you want to bring one of
those closer, [open an issue](https://github.com/atakang7/axon/issues) or read
[how to contribute](CONTRIBUTING.md).

## Build on it

Axon runs on its own open agent runtime, a Go library you can put inside your
product. Start with the [quickstart](https://atakang7.github.io/axon/start/quickstart/),
then see [custom tools](https://atakang7.github.io/axon/tools/custom/),
[environments](https://atakang7.github.io/axon/concepts/environments/) and
the [architecture](https://atakang7.github.io/axon/internals/architecture/).

[MIT licensed](LICENSE).
