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

## Browser tools (MCP via Cortex Browser Bridge, `cmd/axon/browser_mcp.go`)

new_page / navigate_page
- URL → page opens in the Cortex tab group only, never the user's other tabs
- bad URL / DNS fail → clear error, no hang

list_pages / select_page / close_page
- lists only Cortex tabs; unknown page id → error
- finish → every tab except the last closes by itself

take_snapshot
- returns `[eN]` uids for every control; radio/checkbox shown as "Option" in "Question"

take_screenshot
- returns an image path the model can see

click / hover / type_text / press_key
- by uid or visible label → acts, result says what changed + new page state
- missing uid/label → error naming it

fill / fill_form
- one call fills text, dropdowns, comboboxes, autocompletes, multiselects; verifies values
- page shows field errors → result lists them by field

upload_file
- file attached to the input; missing file → error

wait_for
- text appears → returns; never appears → timeout error

evaluate_script
- returns value; script throws → error with message

list_console_messages / list_network_requests
- page errors and failed requests listed

batch
- runs steps in order, stops at first failure and says which

form_autopilot
- all answers + files → runs every screen to confirmation
- missing answers → returns NEED ANSWERS list, not guesses

council
- prompt → ChatGPT + Claude + Gemini answers in one call, within ~2 min
- a judge fails → others still returned, failed pageId named

direction_checkpoint
- milestone text → published, returns ok

browser guard (axon `browser_guard.go`)
- host opened in browser, then `curl` that host in bash → refused
