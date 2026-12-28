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
axon env share FOLDER                keep the shared project folder on this machine (Linux)
axon env uninstall                   stop starting it at login
axon env offer [-json]               daemons elsewhere and none here? ask
axon env decline                     never ask on this machine again
/env                                 in a session: list the daemons axon reaches
```

`axon env share` is run once, on the machine that keeps your projects. It sets up
Samba, the network folder server of Linux, and may ask for your password. Your other
machines find it through Tailscale and open it by themselves: as `~/axon-share` on
Linux and macOS, as a drive letter on Windows. On Linux, opening it needs administrator
rights. Only devices signed in to Tailscale as you get in.

When your project is in this folder, `env_exec` runs in it on the other machine and
copies nothing. If the folder is not open there, the command is refused and says why.
A project outside the folder is copied, as described above.

`env_exec` with a `name` starts a job that belongs to the machine: it goes on when the
agent ends, and any agent can read on, type into it or stop it with `env_output`. It ends
when the daemon on that machine ends.

## Agents on all your machines

```
fleet                                  who is there, on every machine
fleet start -name shop finish the shop start an agent in this folder
fleet start -on pc -with claude ...    on another machine, with another worker
fleet send shop use the blue logo      tell it something
fleet show shop                        its last answer
fleet stop shop                        stop it and everyone it started
fleet watch                            what happens, as it happens
```

`axon fleet` is the same command. An Axon agent started this way can start others itself,
and gets their reports. Helpers may be 3 levels deep, and 8 of one job can work at once.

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

## Settings

| Variable | Meaning |
|----------|---------|
| `AXON_ENVS` | extra daemons, `host[:port]` comma separated; `off` skips the probe |
| `AXON_ENV_NEIGHBOURS` | `off` looks only at this machine and `AXON_ENVS`, not at the local network |
| `AXON_ENVD_TOKEN` | the token for callers outside the tailnet |
| `AXON_ENV_NAME` / `AXON_ENV_FOLDER` | defaults for `-name` / `-folder` |
| `AXON_ENV_LISTEN` | the default for `-listen`, the address the daemon answers at |
| `AXON_USER_NAME` | what the voice calls you; by default the first name on your computer account |
| `AXON_ENV_INSTALL` | `off` stops the daemon from installing missing dev tools when it starts |
| `AXON_TELEGRAM_URL` / `AXON_OPENROUTER_URL` | another Telegram Bot API server / OpenRouter-compatible server |
| `AXON_ENV_SHARE` | this workspace's SMB share; daemons mount it before running commands |
