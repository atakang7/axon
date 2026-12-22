---
title: Environments
description: Run commands on other machines through their daemons.
---

An environment is a machine axon can run commands on: your PC, a lab pod, a
GPU box. Each one runs a single daemon, `axon env`. The machine owns it, and
every axon there shares it.

```
 PC                          lab pod
 axon env  :19336            axon env  :19336      one daemon per machine
 offers C:\...\projects      offers /app/repos     the folder commands run in
      ▲                           ▲
      └──── tailnet ──────────────┘
                 ▲
            axon (anywhere): env_list · env_exec · env_output · env_fetch
```

## Who starts what

| Part | Started by | When |
|------|-----------|------|
| `axon env` on a PC | the login item `axon env install` adds | every login |
| `axon env` in a pod | the pod, as one more container | with the pod |
| axon | you | per session; it never starts a daemon |

At startup axon checks this machine and `AXON_ENVS` (about 7 ms when nothing
answers). If a daemon answers, the agent gets `env_list`, `env_exec`, `env_output` and
`env_fetch`. A command still running after 15 s becomes a job the agent collects
with `env_output`, so it keeps working meanwhile. If none answers, its tools
run locally and nothing changes.

## How they find each other

axon looks for daemons on this machine and its network neighbours. Every few
minutes each daemon also checks in with the daemons it can find, and lists the
ones that checked in with it. A machine that cannot see another one itself, such
as a pod, finds it through a daemon that can.

```
PC daemon ── check in ──▶ lab daemon   (notes the PC)
lab axon  ── status ────▶ lab daemon   ──▶ seen: PC
lab axon  ── exec ──────▶ PC daemon
```

## The install offer

If axon finds daemons on other machines but none on this one, it asks once:

```
axon env runs on lab but not on this machine. Install it here, offering
C:\Users\you\projects, so they can run commands on it?
  yes: axon env install   no: axon env decline   (in a session: /env install, /env no)
```

- **CLI**: the question shows in the session. Answer with `/env install` or `/env no`.
- **axon UI**: the Environment card shows **Install here** and **No**.
- **Anywhere**: `axon env offer` asks the same question, and `axon env offer -json` returns it for a UI.

`No` is remembered in `~/.config/axon/env-declined`. `axon env install` still works afterwards.

## Commands

```
axon env [-name pc] [-folder DIR]    run the daemon here (in the foreground)
axon env install                     start it at every login, and now
axon env uninstall                   stop starting it at login
axon env offer [-json]               daemons elsewhere and none here? ask
axon env decline                     never ask on this machine again
/env                                 in a session: list the daemons axon reaches
```

The default folder is the one that holds your projects. Inside a git checkout,
that's its parent directory. Otherwise it's the current directory.

| OS | `axon env install` uses | Admin rights |
|----|------------------------|--------------|
| Windows | a `HKCU\...\Run` entry, run headless | no |
| macOS | a LaunchAgent | no |
| Linux | a systemd user unit | no |

## Trust

The daemon serves only this machine and the tailnet (`100.64.0.0/10`). Any
other caller is refused with a message that names `AXON_ENVD_TOKEN`: set it on
both sides to let that caller in.

It works the other way round too. Anything on the same Wi-Fi can answer like a
daemon, so a machine that was only found there must first show that it knows the
token, without sending it. Until then it gets no token, commands or files, and
nothing it reports is shown. An address you name in `AXON_ENVS` is taken at your
word.

## Your own machines are one Axon

Machines signed in to Tailscale as the same user share what Axon knows: the
conversation, what it learned about you, your timers, and the connection to your
phone. When the machine your phone was connected on is off, another one answers.
It needs its own OpenRouter key to think.

Machines of other users, tagged servers and whatever answers on the local
network get none of this, even when axon can run commands on them. Name an
address in `AXON_OWN` on both sides to include it.

## Your phone

Say "connect my phone" to axon voice, or open `http://127.0.0.1:19336/phone` on
the computer. Point the phone's camera at the code there. The phone lands in
Axon over your own Tailscale network: no account, no key, nothing in between.
Say anything, see results, answer them, stop work. Add the page to the home
screen to have it one tap away. If the phone is not on Tailscale yet, the code
leads there first.

To be told when something is done while the page is closed, press **Tell me here
when something is done** on the phone (on an iPhone, from the home screen).
Your computer calls the phone itself, with a message only that phone can read.
Browsers allow this only over https, so Tailscale needs **Enable HTTPS** on its
[DNS page](https://login.tailscale.com/admin/dns) once; Axon does the rest and
leaves your other `tailscale serve` addresses alone. It puts the computer's
Tailscale name in the public list of certificates.

A chat works too, if you prefer one: say "message me on my phone", or run `axon
env phone`. Axon opens Telegram, where you name a bot of your own, and picks up
the token when you copy it. `axon env phone off` disconnects.

## Settings

| Variable | Meaning |
|----------|---------|
| `AXON_ENVS` | extra daemons, `host[:port]` comma separated; `off` skips the probe |
| `AXON_ENV_NEIGHBOURS` | `off` looks only at this machine and `AXON_ENVS`, not at the local network |
| `AXON_ENVD_TOKEN` | the token for callers outside the tailnet |
| `AXON_OWN` | addresses of more machines that are yours, comma separated; `off` shares nothing |
| `AXON_ENV_NAME` / `AXON_ENV_FOLDER` | defaults for `-name` / `-folder` |
| `AXON_ENV_LISTEN` | the default for `-listen`, the address the daemon answers at |
| `AXON_USER_NAME` | what the voice calls you; by default the first name on your computer account |
| `AXON_ENV_INSTALL` | `off` stops the daemon from installing missing dev tools when it starts |
| `AXON_TELEGRAM_URL` / `AXON_OPENROUTER_URL` | another Telegram Bot API server / OpenRouter-compatible server |
| `AXON_ENV_SHARE` | this workspace's SMB share; daemons mount it before running commands |
