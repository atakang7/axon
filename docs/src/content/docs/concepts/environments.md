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
      └──── your network ─────────┘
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

Every machine has its own key, and a daemon talks only to keys you approved.
Where a caller comes from opens nothing: not the same network, and not this
machine either. Axon's own programs here use this machine's key by themselves.

Two machines join with one yes on each:

```
on pc     axon key                    shows lab waiting; the daemons met by themselves
on pc     axon key approve lab
on lab    axon key approve pc
```

```
axon key                              this machine's key, who is approved, who waits
axon key approve <name> [publickey]   let a machine in
axon key revoke <name>                stop it at once, with its apps and agents
```

Until you approve it, a machine learns only the daemon's name. It is never sent
a command or a file.

## Settings

| Variable | Meaning |
|----------|---------|
| `AXON_ENVS` | extra daemons, `host[:port]` comma separated; `off` skips the probe |
| `AXON_ENV_NEIGHBOURS` | `off` looks only at this machine and `AXON_ENVS`, not at the local network |
| `AXON_KEY_DIR` | where this machine's key and the machines you approved are kept; by default `keys` in axon's config folder |
| `AXON_ENV_NAME` / `AXON_ENV_FOLDER` | defaults for `-name` / `-folder` |
| `AXON_ENV_LISTEN` | the default for `-listen`, the address the daemon answers at |
| `AXON_USER_NAME` | what the voice calls you; by default the first name on your computer account |
| `AXON_ENV_INSTALL` | `off` stops the daemon from installing missing dev tools when it starts |
| `AXON_OPENROUTER_URL` | another OpenRouter-compatible server |
| `AXON_ENV_SHARE` | this workspace's SMB share; daemons mount it before running commands |
