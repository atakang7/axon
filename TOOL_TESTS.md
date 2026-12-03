# Tool contract tests

Repo: `C:\mono\axon` (Go, package `axon`, tools built by `builtinTools` in setup.go).
Call each tool through a real agent session, not unit tests. Pass = every expectation in the row holds.

| Tool | Expected behavior | Hard test |
|---|---|---|
| read_file | Numbered lines; caps at 100 KB with a "read on from line N" footer; past-EOF says so; empty file says `[empty file]`; CRLF hidden; no phantom last line. | 50 MB one-line-per-number file: read it fully, then at offset past the end, then a 0-byte file and a CRLF file. Must never flood and every case gets its message. |
| edit | Must read first; refuses if file changed since read; old string must match exactly once (dup and not-found are clear errors); a whitespace-only miss names the line and shows the real text; keeps CRLF; refuses a directory. | Read a CRLF file, change it externally, edit (must refuse). Re-read, edit with wrong indentation (hint must name the line), then a correct edit; check bytes still CRLF. |
| write_file | Overwriting needs a prior read; new files OK; refuses a directory; creates parent dirs. | Write `a/b/c/new.txt` (ok), overwrite an unread existing file (refuse), write to a folder path (refuse). |
| bash | cd/export persist across calls; stdin is empty (no hang); timeout kills; huge output keeps the tail + rescued error lines; background child doesn't block; binary hidden; ANSI stripped; exit 141 noted. | One call: `seq 1 2000000; echo "error: boom at end"` must show the tail and the error line. Then `sleep 300 &` returns in ≤3s. Then `cat /bin/ls` shows `[binary output...]`. Then `read x` doesn't hang. |
| bash_output / kill_shell | Background shell output is readable incrementally; kill stops it; unknown id is a clear error. | Start `while true; do date; sleep 1; done` in background, read twice (new lines), kill, read again (stopped), kill id `nope` (error). |
| grep | literal by default, regex mode; bad regex is an error; missing path is an error; per-file cap says more matches exist; works without rg. | Regex `(` (error), path `nope/` (error), literal `func` in a 5k-match file with max_matches 3 (note says more exist). |
| glob | Matches `**` patterns, relative paths, no .git, empty result is clear. | `**/*.go` in repo (no .git paths), `**/*.zzz` (clear empty). |
| todo_write | Validates statuses; one in_progress; rejects empty content. | Send two in_progress items, then an item with empty content: both rejected with the item number. |
| view_image | Requires path; missing file / folder / too-big / non-image all rejected by content, not extension. | Rename a .txt to `fake.png` and view it: must be rejected and the session must keep working. Then a real PNG must be shown. |
| screenshot | Serves local file/folder; default desktop + phone; validates viewports; 30s hang timeout; returns PNG paths + console errors. | Page with `while(true){}` gets the timeout message within ~35s. Viewport `phone:10x10` gets the range error. A page that throws gets the exception in the result. |
| memory_search | Requires query; slow embedding falls back to keyword search within 10s. | Empty query (error), then a normal query with the embed endpoint unreachable returns keyword results within 12s. |
