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

<p align="center"><img src="assets/story.png" alt="You ask for a café page by voice. A picture of it arrives on your phone, you reply 'make it darker', and the darker page comes back." width="100%"></p>

## What you get

**A voice that gets things done.** Hold Right Ctrl and talk, from any app.

**Your phone as the remote.** Results arrive in Telegram as pictures. Reply with
text or a voice note to change them, or a thumbs up to approve. There is no new
app to install.

**All your machines as one.** Work can run on your PC, a server or a GPU box, and
you ask from wherever you are.

**Proof, with pictures.** Axon opens the page it made, takes a screenshot and shows you.

**A memory.** It remembers your projects and picks up where you left off.

**Your choice of model.** Use OpenRouter, a local model through Ollama, or any
OpenAI-compatible service.

<p align="center"><img src="assets/editor.png" alt="Axon in the editor, showing an edit, a screenshot of the finished page, and an undo button." width="100%"></p>

## Get Axon

**1. Install it** on Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.sh | sh
```

On Windows, download [axon_windows_amd64.exe](https://github.com/atakang7/axon/releases/latest/download/axon_windows_amd64.exe),
rename it to `axon.exe` and put it in a folder on your `PATH`.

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
| your phone | `axon env install`, then `axon env phone` |
| VS Code | install [axon-ui.vsix](https://github.com/atakang7/axon/releases/latest/download/axon-ui.vsix) with **Extensions: Install from VSIX** |

## Where it is going

Voice, phone and editor all plug into the same Axon. Each new place to
ask from, and each new machine to work on, joins the same way.

<p align="center"><img src="assets/ecosystem.png" alt="Works today: your voice, phone, editor, browser, terminal and servers. Where it is going: chat apps, wearables, home devices, shared skills, teams and your own apps." width="100%"></p>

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
