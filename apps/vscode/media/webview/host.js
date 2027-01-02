// Messages from the extension host, and startup.

const SECTIONS = { model: "model", setup: "model", inference: "inference", route: "inference", pruner: "context", explorer: "context", context: "context", session: "session", workspace: "workspace", commands: "help", help: "help" };
let hydrated = false;

function report(e) { try { post("webviewError", { message: String((e && (e.stack || e.message)) || e).slice(0, 2000) }); } catch {} }
window.addEventListener("error", (e) => report(e.error || e.message));
window.addEventListener("unhandledrejection", (e) => report(e.reason));

// Another chat: block ids (m1, m2...) repeat across chats, so nothing keyed by
// them, and no context snapshot, may carry over.
function forgetChat() {
  nodes.clear();
  disclosure.clear();
  expandedSteps.clear();
  clearPictures();
  ctx.data = null;
  ctx.loading = false;
}

const fromHost = {
  hydrate(msg) {
    hydrated = true;
    const next = Object.assign({ messages: [], busy: false, meta: {}, events: [] }, msg.state || {});
    next.meta = next.meta || {};
    const deduped = withoutDuplicates(next.messages);
    // Ignore a stale poll snapshot that raced ahead of our optimistic send.
    if (optimisticUntil > Date.now() && !next.busy && deduped.length < optimisticCount && next.meta.sessionPath === state.meta.sessionPath) {
      return;
    }
    if (deduped.length >= optimisticCount || next.busy) optimisticUntil = 0;
    if (next.meta.sessionPath !== state.meta.sessionPath || next.meta.cwd !== state.meta.cwd) {
      forgetChat();
      lastGoalKey = "";
      lastDirKey = "";
      lastPlanKey = "";
      forceBottom = true;
      optimisticUntil = 0;
    }
    state = Object.assign(next, { messages: deduped });
    render();
  },
  switchContext(msg) {
    const s = (msg.savedState && typeof msg.savedState === "object") ? msg.savedState : {};
    els.prompt.value = s.draft || "";
    pendingAttachments = Array.isArray(s.attachments) ? s.attachments : [];
    ui.view = ["activity", "context"].includes(s.view) ? s.view : "chat";
    if (ui.panel) closePanel();
    closeMore();
    autoGrow();
    renderComposer();
  },
  message(msg) {
    if (msg.message && msg.message.role) {
      const optPrefix = msg.message.role === "user" ? "opt-user-" : "opt-asst-";
      state.messages = state.messages.filter((x) => !x || !String(x.id || "").startsWith(optPrefix));
    }
    optimisticUntil = 0;
    upsertMessage(msg.message);
    renderThread(msg.message && msg.message.role === "user");
  },
  assistantDelta(msg) {
    const m = state.messages.find((x) => x.id === msg.id);
    if (m) { m.content = (m.content || "") + msg.text; signatures.delete(m); renderThread(); }
  },
  image(msg) {
    pictureLoaded(msg.key, msg.preview);
  },
  copyResult(msg) {
    const pending = pendingCopies.get(msg.id);
    if (!pending) return;
    pendingCopies.delete(msg.id);
    if (msg.ok) pending.resolve(); else pending.reject(new Error(msg.error || "copy failed"));
  },
  messageUpdate(msg) {
    const i = state.messages.findIndex((x) => x.id === msg.message.id);
    if (i >= 0) state.messages[i] = msg.message; else state.messages.push(msg.message);
    renderThread();
  },
  sessionHistory(msg) {
    if (msg.meta) { state.meta = msg.meta; state.busy = Boolean(msg.busy); }
    state.messages = withoutDuplicates(Array.isArray(msg.messages) ? msg.messages : []);
    forgetChat();
    ui.view = "chat";
    forceBottom = true;
    render();
  },
  meta(msg) {
    const wasBusy = state.busy;
    state.meta = msg.meta || state.meta;
    state.busy = Boolean(msg.busy);
    if (wasBusy && !state.busy && (ui.view === "context" || ctx.data)) loadContext();
    render();
  },
  contextResults(msg) {
    ctx.loading = false;
    ctx.busy = Boolean(msg.busy);
    if (msg.data) ctx.data = msg.data;
    renderInspector();
    if (ui.view === "context") renderContext();
  },
  events(msg) {
    state.events = msg.events || [];
    state.journalError = msg.journalError;
    els.activityButton.setAttribute("aria-label", "Activity · " + state.events.length + " events");
    if (ui.view === "activity") renderActivity();
  },
  modelResults(msg) {
    models.data = msg.data || {};
    if (ui.panel === "settings") renderPanel();
  },
  endpointResults(msg) {
    routes.data = msg.data || null;
    if (ui.panel === "settings") renderPanel();
  },
  showControls(msg) {
    openPanel("settings", SECTIONS[msg.section] || "model");
  },
  showChats() {
    openPanel("history");
  },
  attachmentsAdded(msg) {
    addAttachments(msg.items);
    els.prompt.focus();
  },
  dictationState(msg) {
    setMic(Boolean(msg.recording), msg.disabled, msg.host);
  },
  dictationPartial(msg) {
    dictWrite(msg.text, false);
  },
  dictationFinal(msg) {
    dictWrite(msg.text, true);
  },
  dictationError() {
    setMic(false, false);
  },
  hostChrome(msg) {
    document.body.classList.toggle("host-sidebar-closed", msg.sidebarOpen === false);
  },
};

window.addEventListener("message", ({ data: msg }) => {
  if (msg && typeof msg === "object" && Object.hasOwn(fromHost, msg.type)) fromHost[msg.type](msg);
});

document.addEventListener("keydown", (e) => {
  if (e.altKey && ["1", "2", "3"].includes(e.key)) { e.preventDefault(); setView({ 1: "chat", 2: "activity", 3: "context" }[e.key]); }
  if ((e.ctrlKey || e.metaKey) && e.key === "Enter" && !e.isComposing && document.activeElement === els.prompt) { e.preventDefault(); send(); }
  if (e.key === "Escape" && !ui.panel && state.busy && document.activeElement !== els.prompt) { e.preventDefault(); post("cancel"); }
});

autoGrow();
render();
// Ask for the chat until it comes: a lost "ready" would leave the page blank forever.
post("ready");
const askAgain = setInterval(() => { if (hydrated) clearInterval(askAgain); else post("ready"); }, 1000);
if (ui.view === "context") loadContext();
