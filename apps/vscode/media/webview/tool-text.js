// How a tool call reads: its title, icon, one-line summary and outcome.

// Tool names as the agent's work reads to a person.
const TOOL_TITLES = {
  read: "Read", read_file: "Read", write: "Edit", edit: "Edit", write_file: "Write",
  exec: "Bash", bash: "Bash", search: "Search", grep: "Search", glob: "Find files",
  explore: "Explore", checkpoint: "Checkpoint", recall: "Recall", goal: "Goal",
  task: "Plan", todo_write: "Plan", bash_output: "Output", kill_shell: "Stop process",
  new_page: "Open tab", navigate_page: "Navigate", select_page: "Switch tab", close_page: "Close tab", list_pages: "List tabs",
  take_snapshot: "Inspect page", take_screenshot: "Screenshot", screenshot: "Screenshot", view_image: "Look at image", click: "Click", hover: "Hover", drag: "Drag",
  fill: "Fill", fill_form: "Fill form", type_text: "Type", press_key: "Press key", wait_for: "Wait for",
  evaluate_script: "Page script", list_console_messages: "Console logs", list_network_requests: "Network", handle_dialog: "Dialog",
  council: "Frontier Council", mentor_consult: "Frontier Council", ideal_maximizer: "Frontier Council", direction_checkpoint: "Direction",
  chatgpt_chat: "ChatGPT", claude_chat: "Claude", gemini_chat: "Gemini",
};
// One mark per kind of work, so a row is known before it is read.
const TOOL_ICONS = {
  read: "file", read_file: "file", write: "pencil", edit: "pencil", write_file: "pencil",
  search: "search", grep: "search", glob: "search", explore: "compass", checkpoint: "fold", recall: "layers",
  goal: "flag", direction_checkpoint: "flag", task: "list", todo_write: "list",
  new_page: "page", navigate_page: "globe", select_page: "page", close_page: "page", list_pages: "page", take_snapshot: "page",
  take_screenshot: "camera", screenshot: "camera", view_image: "eye",
  click: "cursor", hover: "cursor", drag: "cursor", fill: "cursor", fill_form: "cursor", type_text: "cursor", press_key: "cursor",
  council: "people", mentor_consult: "people", ideal_maximizer: "people", chatgpt_chat: "people", claude_chat: "people", gemini_chat: "people",
};
const toolIcon = (name) => TOOL_ICONS[name] || (/web|url|fetch|network|http/.test(name || "") ? "globe" : "terminal");
// Arguments that are sentences, not code.
const PROSE_TOOLS = new Set(["explore", "council", "mentor_consult", "ideal_maximizer", "direction_checkpoint", "chatgpt_chat", "claude_chat", "gemini_chat", "checkpoint", "goal", "task", "todo_write", "click", "hover", "wait_for"]);
const PATH_TOOLS = new Set(["read", "read_file", "write", "edit", "write_file", "view_image"]);
// What a call works on. A path shows its file name bright and whole, its folders quiet.
function argNode(ev) {
  const text = summarize(ev);
  const a = parseJSON(ev.args);
  const path = PATH_TOOLS.has(ev.name) && a.path ? relPath(a.path) : "";
  if (!path || !text.startsWith(path)) return h("span", { class: "step-arg" + (PROSE_TOOLS.has(ev.name) ? " prose" : ""), title: text, text });
  const cut = path.lastIndexOf("/") + 1;
  return h("span", { class: "step-arg path", title: text },
    cut ? h("span", { class: "arg-dir", text: path.slice(0, cut) }) : null,
    h("span", { class: "arg-file", text: path.slice(cut) }),
    text.length > path.length ? h("span", { class: "arg-tail", text: text.slice(path.length) }) : null);
}
// How long a call took, once it is long enough to matter.
function duration(ms) {
  if (!(ms >= 1000)) return "";
  const s = ms / 1000;
  return s < 10 ? s.toFixed(1) + "s" : s < 60 ? Math.round(s) + "s" : Math.floor(s / 60) + "m " + Math.round(s % 60) + "s";
}
// A call's arguments as a person would write them: the command itself, or one per line.
function inputText(ev) {
  const a = parseJSON(ev.args), keys = Object.keys(a);
  if (!keys.length || Array.isArray(a)) return formatJSON(ev.args);
  const show = (v) => typeof v === "string" ? v : JSON.stringify(v, null, 2);
  if (a.command) return [String(a.command), ...keys.filter((k) => k !== "command").map((k) => "# " + k + ": " + show(a[k]))].join("\n");
  return keys.map((k) => { const v = show(a[k]); return k + ":" + (v.includes("\n") ? "\n  " + v.replace(/\n/g, "\n  ") : " " + v); }).join("\n");
}
// The output without the bookkeeping around it.
const outputText = (out) => formatJSON(String(out).replace(/^\[#[^\]]*\]\s*/, "").replace(/^exit_code: 0\n?/, ""));
const WRITE_TOOLS = new Set(["write", "edit", "write_file"]);
function toolTitle(ev) {
  if (ev.name === "write") { const a = parseJSON(ev.args); return a.mode === "save" ? "Write" : "Edit"; }
  return TOOL_TITLES[ev.name] || ev.name || "Tool";
}
function summarize(ev) {
  const a = parseJSON(ev.args);
  if (ev.name === "explore") return a.question || "";
  if (ev.name === "council") return a.prompt ? String(a.prompt).replace(/\s+/g, " ").slice(0, 72) : "3 Frontier brothers";
  if (ev.name === "mentor_consult") return [a.provider || "chatgpt", a.phase || "direction"].filter(Boolean).join(" · ");
  if (ev.name === "ideal_maximizer") return "3 Frontier judges · " + (a.phase || "verify");
  if (ev.name === "direction_checkpoint") return a.intent || ((a.checkpoints || []).length ? a.checkpoints.length + " milestones" : "");
  if (ev.name === "chatgpt_chat" || ev.name === "claude_chat" || ev.name === "gemini_chat") return a.prompt ? String(a.prompt).replace(/\s+/g, " ").slice(0, 70) : "";
  if (ev.name === "checkpoint") {
    const keep = Array.isArray(a.keep) ? a.keep.length : 0, notes = Array.isArray(a.notes) ? a.notes.length : 0;
    return "keep " + keep + (notes ? ", " + notes + " note" + (notes === 1 ? "" : "s") : "");
  }
  if (ev.name === "recall") return a.id || "";
  if (ev.name === "goal") return [a.action, (a.criteria || []).length ? (a.criteria.length + " criteria") : a.criterion].filter(Boolean).join(" ");
  if (ev.name === "task") return [a.action, (a.steps || []).length ? a.steps.length + " steps" : ""].filter(Boolean).join(" · ");
  if (ev.name === "todo_write" && Array.isArray(a.todos)) {
    const now = a.todos.find((t) => t && t.status === "in_progress");
    const done = a.todos.filter((t) => t && t.status === "completed").length;
    return (now ? now.content + " · " : "") + done + "/" + a.todos.length + " done";
  }
  if (a.url) return a.url;
  if (ev.name === "click" || ev.name === "hover") return a.uid ? "element " + a.uid : "";
  if (ev.name === "fill") return [a.uid ? "#" + a.uid : "", a.value ? JSON.stringify(String(a.value).slice(0, 40)) : ""].filter(Boolean).join(" = ");
  if (ev.name === "fill_form" && Array.isArray(a.elements)) return a.elements.length + " fields";
  if (ev.name === "type_text") return a.text ? JSON.stringify(String(a.text).slice(0, 40)) : "";
  if (ev.name === "press_key") return a.key || "";
  if (ev.name === "wait_for") return Array.isArray(a.text) ? a.text.join(", ") : (a.text || "");
  if (ev.name === "screenshot") return a.target || "";
  if (ev.name === "take_screenshot") return a.filePath ? relPath(a.filePath) : "viewport";
  if (Array.isArray(a.files) && a.files.length) return a.files.length === 1 ? String((a.files[0] && a.files[0].path) || a.files[0]) : a.files.length + " files: " + a.files.map((f) => fileName((f && f.path) || f)).join(", ");
  if (a.command) return shortCommand(a.command);
  if (a.pattern && (ev.name === "grep" || ev.name === "search")) return a.pattern + (a.path ? "  in " + relPath(a.path) : "") + (a.glob ? "  " + a.glob : "");
  if (a.path) return relPath(a.path) + (a.offset || a.limit ? ":" + (a.offset || 1) + (a.limit ? "–" + ((a.offset || 1) + a.limit - 1) : "") : "");
  return a.pattern || a.query || a.action || ev.detail || "";
}
// A path as the user knows it: relative to the workspace when inside it.
function relPath(p) {
  const cwd = String(state.meta.cwd || "").replace(/[\\]/g, "/").replace(/\/$/, "");
  const f = String(p).replace(/[\\]/g, "/");
  return cwd && f.toLowerCase().startsWith(cwd.toLowerCase() + "/") ? f.slice(cwd.length + 1) : f;
}
// The command without the directory change in front, first line only.
function shortCommand(cmd) {
  const lines = String(cmd).replace(/^\s*cd\s+("[^"]*"|'[^']*'|\S+)\s*(&&|;)\s*/, "").split("\n");
  return lines[0] + (lines.length > 1 ? " …" : "");
}
// outcome is what a finished call came to, in a few words, for its row.
function outcome(ev) {
  if (ev.status === "error") return { text: "failed", bad: true };
  if (ev.status !== "done" || WRITE_TOOLS.has(ev.name)) return null;
  const out = String(ev.result || "").replace(/^\[#[^\]]*\]\s*/, "");
  const count = (n, one, many) => n + " " + (n === 1 ? one : many);
  if (ev.name === "bash" || ev.name === "exec") {
    const m = out.match(/^exit_code: (-?\d+)\n?([\s\S]*)$/m);
    if (m && m[1] !== "0") return { text: "exit " + m[1], bad: true };
    const body = m ? m[2].trim() : "";
    return { text: body ? count(body.split("\n").length, "line", "lines") : "no output" };
  }
  const n = out.trim() ? out.trim().split("\n").length : 0;
  if (ev.name === "read_file" || ev.name === "read") return { text: count(n, "line", "lines") };
  if (ev.name === "grep" || ev.name === "search") return { text: /no match/i.test(out) || !n ? "no matches" : count(n, "match", "matches") };
  if (ev.name === "glob") return { text: /no files|no match/i.test(out) || !n ? "none" : count(n, "file", "files") };
  return null;
}
