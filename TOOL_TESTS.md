# Tool behaviors — expected results

Repo: `C:\mono\axon`. Break these.

read_file
- huge file → max 100 KB, footer says where to read on
- offset past end → "past the end" message
- empty file → `[empty file]`

edit
- not read first → refused
- file changed since read → refused
- old string appears twice → refused, says how many
- old string missing, only whitespace differs → names the line, shows real text
- CRLF file → stays CRLF

write_file
- unread existing file → refused
- path is a folder → refused

bash
- 2M lines + error at end → tail shown + error line shown
- `sleep 300 &` → returns within 3s
- binary output → `[binary output ...]`, not garbage
- `read x` → no hang
- `cd`/`export` → kept in next call
- over timeout → killed, says timeout

bash_output / kill_shell
- running bg shell → new lines on each read
- kill → stops; unknown id → error

grep
- bad regex → error
- missing path → error
- per-file cap hit → says more matches exist

glob
- no match → says so; never lists .git

todo_write
- two in_progress → refused
- empty content → refused with item number

view_image
- non-image renamed .png → refused, session keeps working
- missing / folder → refused

screenshot
- infinite-loop page → timeout error ~30s
- bad viewport → error
- page throws → exception in result

memory_search
- empty query → error
- embed endpoint dead → keyword results within ~10s
