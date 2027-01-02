---
title: Sessions
description: Persistence, listing, switching, and undo.
---

## Persistence

An agent's file says where its sessions live:

```yaml
storage:
  sessions:
    use: clickhouse   # or file
```

- `file` keeps each session in one file on this machine, one per working directory.
- `clickhouse` works from the same local file and keeps a copy in ClickHouse, so a session started on one machine goes on on another. The address is the `records` setting in `axon.yaml`. When the database is away the agent keeps working, and the copy catches up later.

```
~/.local/share/agent/sessions/
├── myproject-a3f2c1.json
├── backend-b7e4d2.json
└── ...
```

A session is saved after your message, after each answer and after each group of tool calls, so a killed agent goes on from its last finished step. One that can't be read is kept beside the new one as `*.unreadable-<time>` and you are told. When two machines worked on the same session, both versions are kept and you are told.

From Go, a session given no store lives in memory and is never written:

```go
sess, err := axon.OpenSession(files.New(settings), files.Path(settings)) // plugs/files
agent, err := axon.New(axon.Config{Session: sess /* ... */})
```

Another place for sessions is a type with the four methods of `axon.SessionStore`, registered with `axon.RegisterSessions`.

## Memory

What the memory tool keeps has its own place, chosen the same way:

```yaml
storage:
  memory:
    use: clickhouse   # or file, the default
```

- `file` is one file on this machine (`memory.path` in the settings).
- `clickhouse` is one memory for all your machines. What this machine remembered before is brought over the first time, and the file is left as it was. When the database is away the agent works on without memory and says so once.

Another place for memory is a type with the methods of `axon.MemoryLog`, registered with `axon.RegisterMemory`.

## Traces

A trace is the story of a job: every turn of an agent, every model call and every tool call, with what went in, what came out, how long it took and what it cost. An agent traces only when its file says so:

```yaml
storage:
  traces:
    use: clickhouse   # or file
    keep: forever     # file also takes a number of days: 30d
```

- `file` writes one file per run in axon's cache folder, under `trace`. `axon stats`, `axon costmap` and `axon timemap` read it.
- `clickhouse` writes the same file and copies it to ClickHouse, where it stays until you delete it. The local file goes after 14 days. When the database is away nothing slows down, and the copy catches up later.

A job that goes through several agents is one trace: an agent started by another, from a command or through the daemon, goes on in the first one's trace. Names follow the OpenTelemetry conventions for generative AI, and what those have no name for starts with `axon.`.

Keys from your settings, and text that looks like a key, are replaced by `[secret]` before anything is written.

Another place for traces is a type with the methods of `axon.TraceStore`, registered with `axon.RegisterTraces`.

## Session struct

```go
type Session struct {
    ID          string
    StartedAt   time.Time
    Cwd         string
    Title       string       // derived from first user message
    Messages    []Msg
    Edits       []Edit       // for undo
    CurrentTask *Task
    Turn        int
}
```

## Listing sessions

```go
metas := agent.Sessions()
for _, m := range metas {
    fmt.Printf("%s  %s  (turn %d)%s\n",
        m.ID, m.Title, m.Turn,
        map[bool]string{true: " ← current", false: ""}[m.Current])
}
```

`Sessions` lists what is saved in the same place as the agent's own session, newest first, without loading transcripts.

```go
type SessionMeta struct {
    ID        string
    Cwd       string
    StartedAt time.Time
    Title     string
    Turn      int
    Path      string    // the name it is saved under
    UpdatedAt time.Time
    Current   bool
}
```

## Switching sessions

```go
err := agent.SwitchSession("/path/to/other-session.json")
```

This:
1. Kills all background shells
2. Loads the session (or creates a new one at that path)
3. Rebuilds the system prompt and tool bindings

## Reset

```go
agent.Reset()
```

Wipes the session, kills background shells, rebuilds tools. The agent keeps its model, system prompt, and custom tools.

## Undo

```go
path, ok := agent.Undo()
```

Reverts the last file edit atomically by writing the pre-edit content back. Returns the path that was restored. A system message is appended so the model knows the edit was reverted.

Edit history is capped at 8MiB total.
