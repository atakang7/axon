---
title: File Locations
description: Where Axon reads and writes files.
---

## Config files

| File | Default | Override |
|------|---------|----------|
| `settings.yaml` | `~/.config/axon/settings.yaml`, or an older `axon.yaml` beside it | `$AXON_SETTINGS` or `$AXON_CONFIG` |
| `.env` | `~/.config/axon/.env` | `$AXON_ENV` |

Both follow XDG: `$XDG_CONFIG_HOME/axon/` when set. An `axon.yaml` in a project folder is something else: it describes an agent.

## State files

| File | Default | Override |
|------|---------|----------|
| Session data | `~/.local/share/agent/` | `$AXON_DATA_DIR` or `session.data_dir` in yaml |
| Session file | derived from cwd hash | `$AXON_SESSION_PATH` or `session.path` in yaml |
| Background logs | `{data_dir}/bg/{pid}/` | follows data_dir |

## Why did it stop?

The daemon and Voice run without a window, so each keeps a small log of its own trouble: crashes, errors, restarts. `axon log` shows both and where they are. A log takes at most about 1 MB, and holds no conversation and no secrets.

## Session file derivation

Each working directory gets its own session file: `{data_dir}/sessions/{basename}-{hash}.json`.

The basename makes the file recognizable. The hash (SHA-256 of the absolute path, 6 bytes) keeps two same-named directories apart.

```
~/.local/share/agent/sessions/
├── myproject-a3f2c1d8e9f0.json
├── backend-7b2e4d1c5a3f.json
└── ...
```

## Environment variables

These say *where something is*, never *what it contains*.

| Variable | Purpose |
|----------|---------|
| `AXON_SETTINGS` | Path to `settings.yaml` |
| `AXON_CONFIG` | The same, by its older name |
| `AXON_ENV` | Path to `.env` |
| `AXON_DATA_DIR` | Where state is written |
| `AXON_SESSION_PATH` | Pin one session file |

`AXON_DATA_DIR` and `AXON_SESSION_PATH` override the config rather than defaulting under it — their purpose is to redirect state without editing a file (e.g., a container mounting a volume, or a test that must not touch the developer's real session).
