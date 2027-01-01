Implement the durable Write-Ahead Log (WAL) and Server-Sent Events (SSE) broker in this Go repository (standard library only, no external dependencies).

### 1. Write-Ahead Log (`internal/wal`)
Implement `Open(path string) (*Log, error)`, `Append(topic, data string) (Event, error)`, `Replay(afterID uint64, topic string) ([]Event, error)`, and `Close() error`:
- Persist events to an append-only framed file with a per-record **CRC32 (IEEE)** checksum and **fsync** on every `Append`.
- Assign strictly monotonic IDs starting at `1` (persisted across restarts; reopening an existing WAL resumes at `maxID + 1`).
- Set `Timestamp` to `time.Now().UnixMilli()` on append.
- **Crash / torn-write recovery:** if the WAL ends with a truncated or corrupted record (bad length or CRC mismatch), `Open` must cleanly truncate the file back to the last valid record boundary and recover all earlier valid events without returning an error.
- `Replay(afterID uint64, topic string)` returns all events with `ID > afterID`, filtered to `topic` when `topic != ""`, in ascending `ID` order.
- Must be safe for concurrent `Append` and `Replay` calls.

### 2. HTTP & SSE Broker (`internal/broker`)
Keep `New(log *wal.Log) *Broker`, `ServeHTTP`, `Close() error`, and `GET /health` (`200 OK`, `{"status":"ok"}`), and add:
- `POST /events`: accepts JSON `{"topic": "...", "data": "..."}`. Reject invalid JSON or empty/whitespace-only `topic` with `400 Bad Request`. Appends to the WAL, notifies live SSE subscribers, and returns `201 Created` with the persisted `Event` JSON.
- `GET /events?after=<id>&topic=<name>`: returns `200 OK` with `{"events": [...]}` (`[]` when empty, never `null`). Default `after=0`; invalid `after` (negative or non-integer) returns `400 Bad Request`.
- `GET /stream?topic=<name>`: Server-Sent Events (`Content-Type: text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`).
  - Supports `Last-Event-ID` request header (or `?after=<id>` query parameter when header is absent; header takes precedence). Invalid `Last-Event-ID` or `after` returns `400 Bad Request`.
  - **Seamless replay + live handoff:** replay missed events (`ID > lastID`, filtered by `topic` if provided) and then stream live events with **no gaps and no duplicates**, even when new events arrive concurrently during replay.
  - Format every SSE frame as:
    ```
    id: <id>
    event: <topic>
    data: <data>

    ```
    Split multi-line `data` into multiple `data: <line>` lines per the SSE specification.
  - Slow or disconnected clients must **not** block `POST /events` or other subscribers (use a bounded per-subscriber buffer and unsubscribe cleanly on client disconnect or `Broker.Close()`).

### 3. Tests & Verification
Add thorough unit and integration tests covering WAL durability, torn-write recovery, concurrent appends, HTTP validation, SSE replay + live handoff without gaps/duplicates, multi-line SSE data, slow clients, and clean shutdown. Verify everything passes under `go test -count=1 ./...`.
