// The conversation list: only the changed turns and the visible window are redrawn.

function welcome() {
  const start = (text) => { els.prompt.value = text; onPromptInput(); els.prompt.focus(); };
  return h("div", { class: "welcome" },
    h("div", { class: "welcome-mark" }, h("span", { class: "spark", "aria-hidden": "true", text: "✻" }), h("span", { text: "What can we build?" })),
    h("p", { text: state.meta.error || "Axon explores your code, makes the change, and proves it with your project's own checks." }),
    [["Understand this project", "Architecture, entry points and conventions", "Explain this project's architecture and main entry points. Do not modify files."],
     ["Review my changes", "Bugs, edge cases and missing tests", "Review the current git diff for correctness issues and missing edge cases. Do not modify files."],
     ["Fix a failing test", "Find the cause, change it, prove it", "Run the tests, find why the failing one fails, fix it and prove it with the test."]]
      .map(([title, sub, prompt]) => h("button", { class: "suggestion", onclick: () => start(prompt) }, title, h("span", { text: sub }))));
}

// Unchanged messages keep their DOM node while a response streams, so
// selection, focus and open rows survive.
const nodes = new Map();
let threadFrame = 0, threadTimer = 0, forceBottom = false, lastStreamPaint = 0;
const WINDOW_STEP = 20;
const STEP_CAP = 40;
const expandedSteps = new Set();
let windowSize = WINDOW_STEP, windowChat;
function setThreadScrollTop(target) {
  const before = els.thread.scrollTop;
  els.thread.scrollTop = target;
  if (els.thread.scrollTop !== before) programmaticScroll = true;
  lastTop = els.thread.scrollTop;
}
function scheduleGrowWindow() {
  if (growingWindow || windowSize >= state.messages.length) return;
  growingWindow = true;
  requestAnimationFrame(() => {
    try { growWindow(); } finally { growingWindow = false; }
    if (els.thread.scrollTop < 240 && windowSize < state.messages.length) scheduleGrowWindow();
  });
}
function growWindow() {
  if (windowSize >= state.messages.length) return;
  const fromBottom = els.thread.scrollHeight - els.thread.scrollTop;
  windowSize += WINDOW_STEP;
  paintThread();
  setThreadScrollTop(Math.max(0, els.thread.scrollHeight - fromBottom));
}
function nearBottom() { return els.thread.scrollHeight - els.thread.scrollTop - els.thread.clientHeight <= 80; }
function scrollToBottom() {
  setThreadScrollTop(els.thread.scrollHeight);
}
function renderThread(bottom) {
  forceBottom = forceBottom || Boolean(bottom);
  if (threadFrame) return;
  const paint = () => {
    if (!threadFrame) return;
    threadFrame = 0;
    if (threadTimer) { clearTimeout(threadTimer); threadTimer = 0; }
    lastStreamPaint = Date.now();
    try { paintThread(); } catch (e) { report(e); }
  };
  const gap = state.busy && !forceBottom ? cadenceMs(ui.streamCadence) : 0;
  const wait = gap ? Math.max(0, gap - (Date.now() - lastStreamPaint)) : 0;
  if (wait > 0) {
    threadFrame = 1;
    threadTimer = setTimeout(paint, wait);
    return;
  }
  threadFrame = requestAnimationFrame(paint) || 1;
  threadTimer = setTimeout(paint, 100);
}
// Fast structural fingerprint for messages so cloned objects arriving from
// hydrate polls never trigger expensive JSON.stringify across all messages.
const signatures = new WeakMap();
function signatureOf(m, isLive) {
  let s = signatures.get(m);
  if (s !== undefined) return s;
  if (isLive) {
    s = JSON.stringify(m);
  } else {
    const content = typeof m.content === "string" ? m.content : "";
    const evs = Array.isArray(m.events) ? m.events : [];
    const lastEv = evs.length ? evs[evs.length - 1] : null;
    const evTail = lastEv ? `${lastEv.id || ""}:${lastEv.status || ""}:${(lastEv.output || lastEv.text || "").length}:${(lastEv.images || []).length}:${(lastEv.files || []).length}` : "";
    const atts = Array.isArray(m.attachments) ? m.attachments.map((a) => `${a.path || ""}:${a.preview ? a.preview.length : 0}`).join(",") : "";
    s = `${m.id || ""}|${m.role || ""}|${m.status || ""}|${content.length}:${content.slice(0, 32)}:${content.slice(-32)}|${evs.length}:${evTail}|${atts}|${m.notice || ""}|${m.error || ""}`;
  }
  signatures.set(m, s);
  return s;
}
// A turn is pushed live ("message") and arrives again inside the whole
// history snapshot that follows a hydrate or sessionHistory post, so the same
// id can show up twice. Keep the first copy of each id, in order.
function withoutDuplicates(messages) {
  const seen = new Set();
  return (Array.isArray(messages) ? messages : []).filter((m) => {
    if (!m || !m.id) return true;
    if (seen.has(m.id)) return false;
    seen.add(m.id);
    return true;
  });
}
function upsertMessage(message) {
  if (!message) return;
  const i = message.id ? state.messages.findIndex((x) => x && x.id === message.id) : -1;
  if (i >= 0) state.messages[i] = message; else state.messages.push(message);
}
function paintThread() {
  threadFrame = 0;
  const follow = forceBottom || pinned;
  forceBottom = false;
  const desired = [];
  const seen = new Set();
  if (!state.messages.length) desired.push(nodes.get("__welcome") || (nodes.set("__welcome", welcome()), nodes.get("__welcome")));
  // Windowing: only the latest messages are drawn; scrolling up draws more.
  if (windowChat !== state.meta.sessionPath) { windowChat = state.meta.sessionPath; windowSize = WINDOW_STEP; }
  const first = Math.max(0, state.messages.length - windowSize);
  state.messages.forEach((m, i) => {
    if (i < first) return;
    const id = m.id || "history-" + i;
    seen.add(id);
    const isLast = i === state.messages.length - 1;
    const isLive = isLast && (state.busy || m.status === "running");
    const signature = signatureOf(m, isLive), flags = isLast ? (state.busy ? "1" : "0") + (state.meta.undoing ? "1" : "0") : "";
    let entry = nodes.get(id);
    if (!entry || entry.flags !== flags || entry.signature !== signature) { entry = { signature, flags, node: messageNode(m) }; nodes.set(id, entry); }
    desired.push(entry.node);
  });
  for (const k of [...nodes.keys()]) if (k !== "__welcome" && !seen.has(k)) nodes.delete(k);
  let cur = els.thread.firstElementChild;
  for (const node of desired) { if (node === cur) cur = cur.nextElementSibling; else els.thread.insertBefore(node, cur); }
  while (cur) { const next = cur.nextElementSibling; cur.remove(); cur = next; }
  if (follow) { pinned = true; scrollToBottom(); }
  els.jump.classList.toggle("hidden", ui.view !== "chat" || pinned);
}
