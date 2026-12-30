/* Axon webview.
 *
 * VS Code owns the runtime process; this view owns rendering and input. It
 * speaks the protocol in extension-v2.js (AxonViewProvider) and nothing
 * else: every control here posts one message the host already handles.
 *
 * Layout follows the Claude Code panel: a quiet top bar, boxed user turns,
 * tool calls as dotted rows that open to their input and output, a status
 * line while the agent works, and one composer with its controls inside.
 */
(function () {
  "use strict";

  const vscode = acquireVsCodeApi();
  const saved = (vscode.getState && vscode.getState()) || {};

  const STREAM_CADENCES = [
    { id: "realtime", label: "Real-time (instant)", ms: 0 },
    { id: "balanced", label: "Balanced (120ms)", ms: 120 },
    { id: "calm", label: "Calm (300ms)", ms: 300 },
    { id: "low", label: "Low CPU (1s)", ms: 1000 },
  ];
  const cadenceMs = (id) => (STREAM_CADENCES.find((x) => x.id === id) || STREAM_CADENCES[1]).ms;

  let state = { messages: [], busy: false, meta: {}, events: [] };
  const ui = {
    view: ["activity", "context"].includes(saved.view) ? saved.view : "chat",
    panel: "", // "", "history" or "settings"
    tab: "model",
    eventFilter: "all",
    eventQuery: "",
    historyQuery: "",
    menu: [],
    menuIndex: 0,
    busySince: 0,
    spin: 0,
    simple: Boolean(saved.simple),
    streamCadence: STREAM_CADENCES.some((x) => x.id === saved.streamCadence) ? saved.streamCadence : "balanced",
  };
  document.body.classList.toggle("simple", ui.simple);
  const disclosure = new Map();
  const models = { data: {}, provider: "", query: "", filter: "all", timer: 0, asked: "" };
  const routes = { data: null, asked: "" };
  // The context view: the next request as the model will see it.
  const ctx = { data: null, busy: false, loading: false, filter: "all", query: "" };
  let returnFocus = null;

  const post = (type, payload) => vscode.postMessage(Object.assign({ type }, payload || {}));

  // ---------------------------------------------------------------------------
  // DOM helpers
  // ---------------------------------------------------------------------------

  const PROPS = new Set(["value", "disabled", "checked", "selected", "open", "tabIndex", "type", "title", "placeholder", "id", "href", "target", "rel"]);

  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k === "class") el.className = v;
      else if (k === "text") el.textContent = v;
      else if (k === "html") el.innerHTML = v; // fixed icon markup only
      else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
      else if (PROPS.has(k)) el[k] = v;
      else el.setAttribute(k, v === true ? "" : String(v));
    }
    for (const kid of kids.flat(Infinity)) if (kid !== null && kid !== undefined && kid !== false) el.append(kid);
    return el;
  }

  const ICONS = {
    chevron: '<svg viewBox="0 0 16 16"><path d="m4 6 4 4 4-4"/></svg>',
    plus: '<svg viewBox="0 0 16 16"><path d="M8 3v10M3 8h10"/></svg>',
    gear: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="2.2"/><path d="M8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2M3.4 3.4l1.4 1.4M11.2 11.2l1.4 1.4M3.4 12.6l1.4-1.4M11.2 4.8l1.4-1.4"/></svg>',
    pulse: '<svg viewBox="0 0 16 16"><path d="M1.5 8h3l2-5 3 10 2-5h3"/></svg>',
    layers: '<svg viewBox="0 0 16 16"><path d="m8 2 6 3-6 3-6-3z"/><path d="m2 8 6 3 6-3M2 11l6 3 6-3"/></svg>',
    close: '<svg viewBox="0 0 16 16"><path d="m4 4 8 8M12 4l-8 8"/></svg>',
    folder: '<svg viewBox="0 0 16 16"><path d="M1.5 4.5a1 1 0 0 1 1-1h3.5l1.5 1.5h6a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1z"/></svg>',
    cpu: '<svg viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1"/><path d="M6 1.5v2M10 1.5v2M6 12.5v2M10 12.5v2M1.5 6h2M1.5 10h2M12.5 6h2M12.5 10h2"/></svg>',
    mic: '<svg viewBox="0 0 16 16"><rect x="6" y="1.5" width="4" height="8" rx="2"/><path d="M3.5 7.5a4.5 4.5 0 0 0 9 0M8 12v2.5M5.5 14.5h5"/></svg>',
    send: '<svg viewBox="0 0 16 16"><path d="M8 13V3M3.5 7.5 8 3l4.5 4.5"/></svg>',
    stop: '<svg viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1.5"/></svg>',
    slash: '<svg viewBox="0 0 16 16"><path d="M10.5 2.5 5.5 13.5"/></svg>',
    sidebar: '<svg viewBox="0 0 16 16"><rect x="1.5" y="2.5" width="13" height="11" rx="1.5"/><path d="M10 2.5v11"/></svg>',
    terminal: '<svg viewBox="0 0 16 16"><path d="m3 5 3 3-3 3M7.5 11H13"/></svg>',
    desktop: '<svg viewBox="0 0 16 16"><rect x="2" y="2.5" width="12" height="8.5" rx="1.2"/><path d="M5.5 13.5h5M8 11v2.5"/></svg>',
    paperclip: '<svg viewBox="0 0 16 16"><path d="m13.2 7.3-5.6 5.6a3.2 3.2 0 0 1-4.5-4.5l5.9-5.9a2.1 2.1 0 0 1 3 3L6.3 11.2a1 1 0 0 1-1.4-1.4l5.1-5.1"/></svg>',
    file: '<svg viewBox="0 0 16 16"><path d="M4 2h5l3 3v9H4z"/><path d="M9 2v3h3"/></svg>',
    eye: '<svg viewBox="0 0 16 16"><path d="M1.5 8s2.5-4.5 6.5-4.5S14.5 8 14.5 8s-2.5 4.5-6.5 4.5S1.5 8 1.5 8z"/><circle cx="8" cy="8" r="1.8"/></svg>',
    globe: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2a9.5 9.5 0 0 1 0 12M8 2a9.5 9.5 0 0 0 0 12"/></svg>',
    bolt: '<svg viewBox="0 0 16 16"><path d="M9.2 1.5 3.5 9h4l-.7 5.5L12.5 7h-4z"/></svg>',
    spark: '<svg viewBox="0 0 16 16"><path d="M8 1.8 9.6 6.4 14.2 8 9.6 9.6 8 14.2 6.4 9.6 1.8 8 6.4 6.4z"/></svg>',
    search: '<svg viewBox="0 0 16 16"><circle cx="7" cy="7" r="4.5"/><path d="m10.4 10.4 3.6 3.6"/></svg>',
    pencil: '<svg viewBox="0 0 16 16"><path d="M10.8 2.6l2.6 2.6L5.6 13H3v-2.6z"/><path d="M9 4.4 11.6 7"/></svg>',
    compass: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="m10.6 5.4-1.5 3.7-3.7 1.5 1.5-3.7z"/></svg>',
    thought: '<svg viewBox="0 0 16 16"><path d="M2 3h12v8.5H7.5L4.5 14v-2.5H2z"/><path d="M5 7.2h.01M8 7.2h.01M11 7.2h.01"/></svg>',
    cursor: '<svg viewBox="0 0 16 16"><path d="m3 2.5 10 4.2-4.2 1.6-1.6 4.2z"/></svg>',
    list: '<svg viewBox="0 0 16 16"><path d="m2 4 1 1 2-2M2 8.5l1 1 2-2M2 13l1 1 2-2M7.5 4H14M7.5 8.5H14M7.5 13H14"/></svg>',
    page: '<svg viewBox="0 0 16 16"><rect x="2" y="2.5" width="12" height="11"/><path d="M2 5.5h12"/></svg>',
    camera: '<svg viewBox="0 0 16 16"><path d="M2 4.5h3l1-1.5h4l1 1.5h3V13H2z"/><circle cx="8" cy="8.5" r="2.3"/></svg>',
    people: '<svg viewBox="0 0 16 16"><circle cx="6" cy="5" r="2.3"/><path d="M1.8 13c0-2.6 1.7-4 4.2-4s4.2 1.4 4.2 4M10.5 3a2.2 2.2 0 0 1 0 4.1M12 9.3c1.4.5 2.2 1.800 2.2 3.700"/></svg>',
    flag: '<svg viewBox="0 0 16 16"><path d="M3.5 14V2.500h8.500l-2 3 2 3H3.500"/></svg>',
    fold: '<svg viewBox="0 0 16 16"><path d="M8 1.500v4M5.800 3.800 8 6l2.200-2.200M8 14.500v-4M5.800 12.200 8 10l2.200 2.200M2 8h12"/></svg>',
    alert: '<svg viewBox="0 0 16 16"><path d="M8 2 14.500 13.500h-13z"/><path d="M8 6.500v3.500M8 12h.01"/></svg>',
    info: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="M8 7.500V11M8 5.200h.01"/></svg>',
    more: '<svg viewBox="0 0 16 16"><circle cx="3.5" cy="8" r="1.15" fill="currentColor" stroke="none"/><circle cx="8" cy="8" r="1.15" fill="currentColor" stroke="none"/><circle cx="12.5" cy="8" r="1.15" fill="currentColor" stroke="none"/></svg>',
  };
  const icon = (name) => h("span", { html: ICONS[name], "aria-hidden": "true", style: "display:inline-grid" });
  const iconButton = (name, label, onclick, extra) => h("button", Object.assign({ class: "icon-button", "aria-label": label, title: label, onclick }, extra || {}), icon(name));

  // ---------------------------------------------------------------------------
  // Frame
  // ---------------------------------------------------------------------------

  const els = {};
  els.titleText = h("span", { class: "title-text", text: "Axon" });
  els.version = h("span", { class: "title-version hidden" });
  els.stateDot = h("span", { class: "state-dot", "aria-hidden": "true" });
  els.titleButton = h("button", { class: "title-button", "aria-label": "Past conversations", "aria-haspopup": "dialog", "aria-expanded": "false", onclick: () => openPanel("history") },
    els.stateDot, els.titleText, els.version, h("span", { class: "title-chevron" }, icon("chevron")));
  const menuItem = (name, label, onclick, extra) => h("button", Object.assign({ class: "more-item", "aria-label": label, title: label, onclick: (e) => { closeMore(); onclick(e); } }, extra || {}), icon(name), h("span", { class: "more-label", text: label }));
  els.activityButton = menuItem("pulse", "Activity", () => setView(ui.view === "activity" ? "chat" : "activity"), { "aria-pressed": "false" });
  els.contextButton = menuItem("layers", "Context", () => setView(ui.view === "context" ? "chat" : "context"), { "aria-pressed": "false" });
  els.tuiButton = menuItem("terminal", "Terminal TUI", () => post("openTerminal"));
  els.browserButton = menuItem("globe", "Isolated Chrome browser", () => { if (!state.busy) post("setBrowser", { on: !state.meta.browser }); }, { "aria-pressed": "false" });
  els.newButton = h("button", { class: "new-chat-btn", "aria-label": "New chat", title: "New chat", onclick: newChat }, icon("plus"), h("span", { class: "new-chat-label", text: "New" }));
  els.settingsButton = iconButton("gear", "Axon controls", () => openPanel("settings"), { "aria-haspopup": "dialog" });
  ui.inspector = saved.inspector !== undefined ? saved.inspector : "closed"; // "open" or "closed" (hidden by default)
  els.inspectorButton = menuItem("sidebar", "Toggle inspector", () => {
    const currentlyShown = ui.inspector === "open";
    ui.inspector = currentlyShown ? "closed" : "open";
    if (!currentlyShown && !ctx.data && !state.busy) loadContext();
    persist();
    render();
  }, { "aria-pressed": "false" });
  let moreOpen = false;
  function closeMore() {
    if (!moreOpen) return;
    moreOpen = false;
    els.moreMenu.classList.add("hidden");
    els.moreButton.setAttribute("aria-expanded", "false");
  }
  els.moreButton = iconButton("more", "More tools", (e) => {
    e.stopPropagation();
    moreOpen = !moreOpen;
    els.moreMenu.classList.toggle("hidden", !moreOpen);
    els.moreButton.setAttribute("aria-expanded", String(moreOpen));
  }, { "aria-haspopup": "menu", "aria-expanded": "false" });
  els.moreMenu = h("div", { class: "more-menu hidden", role: "menu", "aria-label": "Workspace tools" },
    els.inspectorButton, els.contextButton, els.activityButton,
    h("div", { class: "more-sep", role: "separator" }),
    els.browserButton, els.tuiButton);
  const moreWrap = h("div", { class: "more-wrap" }, els.moreButton, els.moreMenu);
  document.addEventListener("mousedown", (e) => { if (moreOpen && !moreWrap.contains(e.target)) closeMore(); });
  document.addEventListener("keydown", (e) => { if (moreOpen && e.key === "Escape") { e.stopPropagation(); closeMore(); els.moreButton.focus(); } });
  const topbar = h("header", { class: "topbar" }, els.titleButton, els.newButton, moreWrap, els.settingsButton);

  els.bannerText = h("p");
  els.banner = h("section", { class: "banner hidden", role: "alert" }, els.bannerText,
    h("button", { class: "btn", text: "Reconnect", onclick: () => post("restart") }));

  els.thread = h("div", { id: "thread", class: "thread", role: "log", "aria-label": "Conversation", tabIndex: 0 });
  // Whether the thread follows new output, kept from scroll events so a
  // streaming frame never forces a layout just to ask.
  let pinned = true;
  let lastTop = 0;
  let programmaticScroll = false;
  let growingWindow = false;
  const BOTTOM_SLOP = 24;
  const unpin = () => { pinned = false; els.jump.classList.remove("hidden"); };
  els.thread.addEventListener("wheel", (e) => { if (e.deltaY < 0) unpin(); }, { passive: true });
  els.thread.addEventListener("touchmove", unpin, { passive: true });
  els.thread.addEventListener("pointerdown", (e) => {
    // Clicking/dragging the scrollbar track immediately unpins so auto-scroll never fights the user.
    if (e.offsetX >= els.thread.clientWidth - 2) unpin();
  }, { passive: true });
  els.thread.addEventListener("keydown", (e) => { if (["ArrowUp", "PageUp", "Home"].includes(e.key)) unpin(); });
  els.thread.addEventListener("scroll", () => {
    const top = els.thread.scrollTop;
    if (programmaticScroll) {
      programmaticScroll = false;
      lastTop = top;
      return;
    }
    const atBottom = els.thread.scrollHeight - top - els.thread.clientHeight <= BOTTOM_SLOP;
    if (top < lastTop - 2 && !atBottom) pinned = false;
    else if (atBottom) pinned = true;
    lastTop = top;
    if (top < 240 && !growingWindow && windowSize < state.messages.length) scheduleGrowWindow();
    els.jump.classList.toggle("hidden", pinned);
  }, { passive: true });
  els.thread.addEventListener("toggle", (e) => { const k = e.target && e.target.dataset && e.target.dataset.key; if (k) disclosure.set(k, e.target.open); }, true);
  els.jump = h("button", { class: "jump hidden", text: "↓ Latest", onclick: () => { pinned = true; scrollToBottom(); els.jump.classList.add("hidden"); } });

  els.activity = h("section", { id: "activity", class: "activity hidden", "aria-label": "Runtime activity", tabIndex: 0 });
  els.context = h("section", { id: "contextView", class: "activity context-view hidden", "aria-label": "Model context", tabIndex: 0 });
  els.main = h("main", { class: "main", "aria-label": "Axon workspace" }, els.thread, els.activity, els.context, els.jump);

  els.direction = h("section", { id: "directionBar", class: "direction-card hidden", "aria-label": "Direction checkpoints" });
  els.goal = h("div", { id: "goal", class: "goal-bar hidden", role: "status", "aria-live": "polite" });
  els.plan = h("details", { class: "plan hidden" });
  els.plan.addEventListener("toggle", () => disclosure.set("plan", els.plan.open));
  els.statusLine = h("div", { class: "status-line hidden", "aria-hidden": "true" });
  const dock = h("div", { class: "dock" }, els.direction, els.goal, els.plan, els.statusLine);

  els.menu = h("div", { id: "slashMenu", class: "menu hidden", role: "listbox", "aria-label": "Commands" });
  els.prompt = h("textarea", { id: "prompt", rows: 1, placeholder: "Ask Axon to build, fix or explain…", "aria-label": "Message Axon", "aria-describedby": "composerHelp" });
  els.cwdChip = h("button", { class: "chip", "aria-label": "Working directory", onclick: () => openPanel("settings", "workspace") }, icon("folder"), h("span"));
  els.modelChip = h("button", { class: "chip", "aria-label": "Model", onclick: () => openPanel("settings", "model") }, icon("cpu"), h("span"));
  els.slashButton = iconButton("slash", "Commands", () => { if (!els.prompt.value.startsWith("/")) els.prompt.value = "/" + els.prompt.value; els.prompt.focus(); onPromptInput(); });
  els.meterFill = document.createElementNS("http://www.w3.org/2000/svg", "circle");
  els.meterLabel = h("span");
  els.meter = h("button", { class: "meter", "aria-label": "Context usage", onclick: () => openPanel("settings", "context") });
  {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("aria-hidden", "true");
    const track = document.createElementNS("http://www.w3.org/2000/svg", "circle");
    for (const c of [track, els.meterFill]) { c.setAttribute("cx", "8"); c.setAttribute("cy", "8"); c.setAttribute("r", "6"); }
    track.setAttribute("class", "track");
    els.meterFill.setAttribute("class", "fill");
    els.meterFill.setAttribute("stroke-dasharray", String(2 * Math.PI * 6));
    svg.append(track, els.meterFill);
    els.meter.append(svg, els.meterLabel);
  }
  let pendingAttachments = Array.isArray(saved.attachments) ? saved.attachments : [];
  els.attachButton = iconButton("paperclip", "Attach files or images", () => post("pickAttachments"));
  els.attachTray = h("div", { id: "attachTray", class: "attach-tray hidden", "aria-label": "Attached files" });
  els.attachWarn = h("div", { id: "attachWarn", class: "attach-warn hidden", role: "status" });
  els.mic = iconButton("mic", "Dictate", () => post(dictation.on ? "dictationStop" : "dictationStart"), { "aria-pressed": "false" });
  els.mic.classList.add("mic");
  els.send = h("button", { class: "send", "aria-label": "Send message", title: "Send (Enter)", onclick: () => (state.busy ? post("cancel") : send()) }, icon("send"));
  const composerHelp = h("span", { id: "composerHelp", class: "sr-only", text: "Enter to send · Shift+Enter for a new line · / for commands" });
  els.footCost = h("span", { class: "telemetry-cost" });
  els.footTokens = h("span", { class: "telemetry-tokens" });
  els.footRight = h("button", { class: "telemetry-btn", "aria-label": "Token usage and session cost", onclick: () => openPanel("settings", "session") }, els.footCost, els.footTokens);
  els.maximizerChip = h("button", { class: "chip maximizer-chip hidden", "aria-label": "Toggle Ideal Maximizer (3 Frontier Judges)", onclick: () => { if (!state.busy) post("setMentor", { on: true, maximizer: !state.meta.maximizer }); } });
  els.routeBadge = h("button", { class: "chip route-chip", "aria-label": "Provider route", onclick: () => openPanel("settings", "model") });
  const composer = h("div", { class: "composer" }, els.menu, els.attachTray, els.attachWarn,
    h("div", { class: "composer-input-row" }, els.prompt),
    h("div", { class: "composer-bar" },
      h("div", { class: "composer-left" }, els.attachButton, els.slashButton, els.mic, els.footRight),
      h("div", { class: "composer-right" }, els.modelChip, els.routeBadge, els.send)));
  const underBar = h("div", { class: "composer-meta hidden" }, els.cwdChip, els.maximizerChip, els.meter);
  els.composerWrap = h("div", { id: "composerWrap", class: "composer-wrap" }, composer, composerHelp, underBar);

  els.inspector = h("aside", { id: "inspector", class: "inspector", "aria-label": "Environment and context inspector" });
  const chatCol = h("div", { class: "chat-col" }, els.main, dock, els.composerWrap);
  const split = h("div", { class: "workspace-split" }, chatCol, els.inspector);

  els.updateBar = h("section", { class: "update-bar hidden", role: "status", "aria-label": "Axon update" });
  els.app = h("div", { class: "app" }, topbar, els.banner, els.updateBar, split);
  els.overlay = h("div", { class: "overlay hidden", onmousedown: (e) => { if (e.target === els.overlay) closePanel(); } });
  els.announcer = h("div", { class: "sr-only", role: "status", "aria-live": "polite", "aria-atomic": "true" });
  const skip = h("a", { class: "skip-link", href: "#prompt", text: "Skip to message", onclick: (e) => { e.preventDefault(); setView("chat"); els.prompt.focus(); } });
  document.body.append(skip, els.app, els.overlay, els.announcer);

  els.prompt.value = saved.draft || "";

  // ---------------------------------------------------------------------------
  // Formatting
  // ---------------------------------------------------------------------------

  function parseJSON(v) { if (!v) return {}; if (typeof v === "object") return v; try { return JSON.parse(v); } catch { return {}; } }
  function formatJSON(v) { if (typeof v === "string") { try { return JSON.stringify(JSON.parse(v), null, 2); } catch { return v; } } return JSON.stringify(v, null, 2); }
  function fileName(v) { return String(v || "").split(/[\\/]/).filter(Boolean).pop() || ""; }
  function shortPath(v) { if (!v) return ""; const parts = String(v).replace(/\\/g, "/").split("/").filter(Boolean); return parts.length > 2 ? "…/" + parts.slice(-2).join("/") : String(v); }
  function kTokens(n) { n = Number(n) || 0; return n >= 1000 ? (n / 1000).toFixed(n >= 100000 ? 0 : 1).replace(/\.0$/, "") + "K" : String(n); }
  function money(n) { n = Number(n) || 0; return n === 0 ? "$0" : n < 0.01 ? "$" + n.toFixed(4) : "$" + n.toFixed(2); }
  function perM(v) { return v > 0 ? "$" + (v * 1e6).toFixed(2) : "free"; }
  function dateGroup(v) { const d = new Date(v); if (Number.isNaN(d.getTime())) return "Older"; const days = Math.floor((Date.now() - d.getTime()) / 86400000); return days < 1 ? "Today" : days < 7 ? "Previous 7 days" : "Older"; }
  function announce(text) { if (els.announcer.textContent !== text) els.announcer.textContent = text; }

  // VS Code runs a webview as a subframe with the extension's own permissions,
  // where navigator.clipboard is refused ("Document is not focused") and
  // execCommand("copy") does nothing. The extension host owns a real clipboard,
  // so that is the route that works; the frame-local one is tried first only
  // because it is synchronous and therefore cheaper.
  //
  // That local attempt is not to be trusted with the outcome: it can reject,
  // it can throw before it ever returns a promise (a denied permission does),
  // and it can stay pending forever. Each of those must fall through to the
  // host, so it is wrapped and given a short deadline of its own.
  const LOCAL_COPY_MS = 250;
  const HOST_COPY_MS = 3000;
  let copySeq = 0;
  const pendingCopies = new Map();
  function tryLocalCopy(text) {
    let pending;
    try {
      pending = navigator.clipboard && navigator.clipboard.writeText
        ? navigator.clipboard.writeText(text)
        : null;
    } catch { return Promise.resolve(false); }
    if (!pending || typeof pending.then !== "function") return Promise.resolve(false);
    return Promise.race([
      pending.then(() => true, () => false),
      new Promise((resolve) => setTimeout(() => resolve(false), LOCAL_COPY_MS)),
    ]);
  }
  function copyText(value) {
    const text = String(value == null ? "" : value);
    return tryLocalCopy(text).then((done) => {
      if (done) return;
      return new Promise((resolve, reject) => {
        const id = ++copySeq;
        pendingCopies.set(id, { resolve, reject });
        post("copyToClipboard", { id, text });
        setTimeout(() => { if (pendingCopies.delete(id)) reject(new Error("copy timed out")); }, HOST_COPY_MS);
      });
    });
  }

  // A copy button says what happened: "Copied" only when the text really
  // reached the clipboard, "Copy failed" when neither route took it. The
  // label it returns to is the one it shipped with, not a hardcoded "Copy".
  function wireCopy(button, value, label) {
    const idle = label || button.textContent || "Copy";
    let reset = 0;
    button.onclick = () => {
      const text = typeof value === "function" ? value() : value;
      clearTimeout(reset);
      copyText(text).then(
        () => { button.textContent = "Copied"; announce("Copied"); },
        () => { button.textContent = "Copy failed"; announce("Could not copy"); }
      ).then(() => {
        reset = setTimeout(() => { button.textContent = idle; }, 1200);
      });
    };
    return button;
  }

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

  // ---------------------------------------------------------------------------
  // Markdown: the subset agents write. Text is always set as text, never HTML.
  // ---------------------------------------------------------------------------

  function markdown(container, text) {
    const fence = "```";
    const lines = String(text).split(/\r?\n/);
    let paragraph = [], code = [], inCode = false, language = "", list = null;
    const flushParagraph = () => {
      if (!paragraph.length) return;
      const p = h("p");
      paragraph.forEach((line, i) => { inline(p, line.trimEnd()); if (i < paragraph.length - 1) p.append(line.endsWith("  ") ? h("br") : document.createTextNode(" ")); });
      container.append(p); paragraph = [];
    };
    const flushList = () => { if (list) { container.append(list); list = null; } };
    const flushCode = () => {
      const codeEl = h("code", { class: language ? "language-" + language : null, text: code.join("\n") });
      const copy = wireCopy(h("button", { class: "code-copy", text: "Copy", "aria-label": "Copy code block" }), () => codeEl.textContent);
      container.append(h("pre", null, copy, codeEl)); code = []; language = "";
    };
    const flush = () => { flushParagraph(); flushList(); };
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (line.trimStart().startsWith(fence)) {
        if (inCode) { flushCode(); inCode = false; } else { flush(); inCode = true; language = line.trim().slice(3).trim().split(/\s+/)[0] || ""; }
        continue;
      }
      if (inCode) { code.push(line); continue; }
      if (!line.trim()) { flush(); continue; }
      const heading = line.match(/^(#{1,6})\s+(.+?)\s*#*$/);
      if (heading) { flush(); const el = h("h" + Math.min(3, heading[1].length)); inline(el, heading[2]); container.append(el); continue; }
      if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) { flush(); container.append(h("hr")); continue; }
      if (/^\s*>/.test(line)) {
        flush(); const quoted = [];
        while (i < lines.length && /^\s*>/.test(lines[i])) { quoted.push(lines[i].replace(/^\s*>\s?/, "")); i++; }
        i--; const q = h("blockquote"); markdown(q, quoted.join("\n")); container.append(q); continue;
      }
      if (line.includes("|") && i + 1 < lines.length && /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)+\|?\s*$/.test(lines[i + 1])) {
        flush(); const rows = [line]; i += 2;
        while (i < lines.length && lines[i].includes("|") && lines[i].trim()) { rows.push(lines[i]); i++; }
        i--; container.append(table(rows)); continue;
      }
      const bullet = line.match(/^\s*[-*+]\s+(.+)$/), ordered = line.match(/^\s*\d+[.)]\s+(.+)$/);
      if (bullet || ordered) {
        flushParagraph(); const tag = ordered ? "ol" : "ul";
        if (!list || list.tagName.toLowerCase() !== tag) { flushList(); list = h(tag); }
        const value = (bullet || ordered)[1], task = value.match(/^\[([ xX])\]\s+(.+)$/), li = h("li");
        if (task) { li.append(h("input", { type: "checkbox", disabled: true, checked: task[1].toLowerCase() === "x", "aria-label": task[2] })); inline(li, " " + task[2]); } else inline(li, value);
        list.append(li); continue;
      }
      paragraph.push(line);
    }
    flush(); if (inCode) flushCode();
  }
  function table(rows) {
    const head = h("thead"), body = h("tbody");
    rows.forEach((row, i) => {
      const tr = h("tr");
      row.trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((v) => v.replace(/\\\|/g, "|").trim())
        .forEach((v) => { const cell = h(i ? "td" : "th"); inline(cell, v); tr.append(cell); });
      (i ? body : head).append(tr);
    });
    return h("table", null, head, body);
  }
  function inline(container, text) {
    const pattern = /(\[[^\]]+\]\(https?:\/\/[^\s)]+\)|`[^`]+`|\*\*[^*]+\*\*|~~[^~]+~~|\*[^*\s][^*]*\*|https?:\/\/[^\s)]+)/g;
    let last = 0;
    for (const m of String(text).matchAll(pattern)) {
      if (m.index > last) container.append(document.createTextNode(text.slice(last, m.index)));
      const t = m[0]; let el;
      const link = t.match(/^\[([^\]]+)\]\((https?:\/\/[^)]+)\)$/);
      if (link) el = h("a", { href: link[2], text: link[1], target: "_blank", rel: "noopener noreferrer" });
      else if (t.startsWith("`")) el = h("code", { text: t.slice(1, -1) });
      else if (t.startsWith("**")) el = h("strong", { text: t.slice(2, -2) });
      else if (t.startsWith("~~")) el = h("s", { text: t.slice(2, -2) });
      else if (t.startsWith("*")) el = h("em", { text: t.slice(1, -1) });
      else el = h("a", { href: t, text: t, target: "_blank", rel: "noopener noreferrer" });
      container.append(el); last = m.index + t.length;
    }
    if (last < text.length) container.append(document.createTextNode(text.slice(last)));
  }

  // ---------------------------------------------------------------------------
  // Conversation
  // ---------------------------------------------------------------------------

  function details(key, className, defaultOpen) {
    const el = h("details", { class: className });
    el.dataset.key = key;
    el.open = disclosure.has(key) ? disclosure.get(key) : Boolean(defaultOpen);
    return el;
  }

  function messageNode(m) {
    if (m.role === "user") {
      const content = m.content || "";
      const atts = Array.isArray(m.attachments) ? m.attachments : [];
      const attNodes = atts.length ? h("div", { class: "msg-attachments" }, atts.map((a) =>
        a.kind === "image" && a.preview
          ? h("button", { class: "msg-img-card", title: a.path || a.name, "aria-label": "Open attached image " + (a.name || ""), onclick: () => a.path && post("openAttachment", { path: a.path }) },
              h("img", { src: a.preview, alt: a.name || "Attached image" }),
              h("span", { class: "msg-img-name", text: a.name || fileName(a.path) }))
          : h("button", { class: "msg-file-pill", title: a.path || a.name, "aria-label": "Open attached file " + (a.name || ""), onclick: () => a.path && post("openAttachment", { path: a.path }) },
              icon("file"), h("span", { text: a.name || fileName(a.path) })))) : null;
      const copy = wireCopy(h("button", { class: "ghost", text: "Copy", "aria-label": "Copy prompt" }), content);
      const reuse = h("button", { class: "ghost", text: "Reuse", "aria-label": "Edit in composer", onclick: () => {
        els.prompt.value = content;
        if (atts.length) pendingAttachments = atts.map((x) => Object.assign({}, x));
        onPromptInput(); els.prompt.focus();
      } });
      const boxKids = [attNodes, content ? h("div", { class: "user-text", text: content }) : null].filter(Boolean);
      return h("article", { class: "turn user", "data-message-id": m.id || "", "aria-label": "You" },
        h("div", { class: "user-wrap" }, h("div", { class: "user-box" }, boxKids), (content || atts.length) ? h("div", { class: "user-actions" }, copy, reuse) : null));
    }
    const art = h("article", { class: "turn assistant", "data-message-id": m.id || "", "aria-label": "Axon" });
    const events = m.reasoning ? [{ id: "reasoning", kind: "thinking", text: m.reasoning }, ...(m.events || [])] : m.events || [];
    if (events.length) {
      // A long turn draws only its latest steps: hundreds at once froze the chat for seconds on open.
      const from = expandedSteps.has(m.id) ? 0 : Math.max(0, events.length - STEP_CAP);
      let start = from;
      while (start > 0 && events[start].kind === "tool" && events[start].reply != null && events[start - 1].reply === events[start].reply) start--;
      const more = start ? h("button", { class: "ghost earlier-steps", text: "Show " + start + " earlier steps", onclick: () => { expandedSteps.add(m.id); nodes.delete(m.id); renderThread(); } }) : null;
      art.append(h("div", { class: "steps" }, more, flowNodes(m, events.slice(start))));
    }
    const changes = events.filter((e) => e.kind === "tool" && WRITE_TOOLS.has(e.name) && e.change);
    if (changes.length) art.append(changesCard(changes));
    const text = h("div", { class: "text" });
    if (m.content) markdown(text, m.content);
    art.append(text);
    const files = fileVersions(events.flatMap((e) => e.files || []));
    if (files.length) art.append(fileStrip(files, m.id));
    if (m.notice) art.append(h("div", { class: "notice" + (m.status === "failed" ? " failed" : ""), text: m.notice }));
    if (m.content && m.status !== "running") {
      const copy = wireCopy(h("button", { class: "ghost", text: "Copy", "aria-label": "Copy response" }), m.content);
      const toolCount = events.filter((e) => e.kind === "tool").length;
      const editCount = changes.length;
      const metaBits = [toolCount ? toolCount + (toolCount === 1 ? " step" : " steps") : "", editCount ? editCount + (editCount === 1 ? " file edited" : " files edited") : ""].filter(Boolean).join(" · ");
      art.append(h("div", { class: "message-actions" }, copy, metaBits ? h("span", { class: "turn-meta", text: metaBits }) : null));
    }
    return art;
  }

  // flowNodes lays out a turn in the order it happened: each model reply's
  // thinking, what it said, then its calls. Calls made in one reply ran
  // together and are grouped as such; a lone call is a single step.
  function flowNodes(m, events) {
    const nodes = [];
    const lastThought = events.map((e) => e.kind).lastIndexOf("thinking");
    for (let i = 0; i < events.length; i++) {
      const ev = events[i];
      const first = nodes.length;
      if (ev.kind === "thinking") {
        // A thought is one line where it happened; click for all of it.
        // The one being written stays open.
        const live = m.status === "running" && i === lastThought && i === events.length - 1;
        const d = details("thinking:" + m.id + ":" + (ev.id || i), "thinking" + (live ? " live" : ""), live);
        d.append(h("summary", { "aria-label": live ? "Thinking" : "Thought" },
          h("span", { class: "step-icon" }, icon("thought")), h("span", { class: "think-name", text: live ? "Thinking" : "Thought" }),
          h("span", { class: "thinking-body", text: (ev.text || "").replace(/\*\*/g, "").trim() }), h("span", { class: "step-chevron" }, icon("chevron"))));
        nodes.push(d);
      } else if (ev.kind === "text") {
        const t = h("div", { class: "text interim" });
        markdown(t, ev.text || "");
        nodes.push(t);
      } else if (ev.kind === "tool" && ev.reply != null) {
        let j = i;
        while (j + 1 < events.length && events[j + 1].kind === "tool" && events[j + 1].reply === ev.reply) j++;
        const calls = events.slice(i, j + 1);
        const batch = calls.map((e, k) => stepNode(m, e, i + k));
        const label = (calls.some((e) => e.status === "running") ? "Running " : "Ran ") + batch.length + " at once";
        nodes.push(batch.length > 1 ? h("div", { class: "batch", role: "group", "aria-label": label }, h("div", { class: "batch-head", text: label }), batch) : batch[0]);
        i = j;
      } else nodes.push(stepNode(m, ev, i));
      // A new model reply starts a little apart from the one before.
      if (first && ev.reply != null && ev.reply !== events[i - 1].reply && nodes[first]) nodes[first].classList.add("reply-start");
    }
    return nodes;
  }

  function stepNode(m, ev, index) {
    if (ev.kind !== "tool") {
      // Context work, notices and errors: one quiet line each.
      const glyph = ev.kind === "prune" ? "fold" : ev.kind === "error" || ev.status === "error" ? "alert" : "info";
      const row = h("div", { class: "note-row " + (ev.kind === "error" || ev.status === "error" ? "error " : "") + (ev.status === "running" ? "running" : "") },
        h("span", { class: "step-icon" }, icon(glyph)),
        h("span", { class: "note-text" }, h("strong", { text: ev.name || ev.title || ev.kind }), ev.detail ? " · " + ev.detail : "", ev.status === "skipped" ? " · skipped" : ""));
      return row;
    }
    const key = "step:" + m.id + ":" + (ev.id || index);
    const status = ev.status || "running";
    const d = details(key, "step " + status, false);
    const meta = [];
    if (WRITE_TOOLS.has(ev.name) && ev.change) meta.push(h("span", { class: "delta" }, h("span", { class: "add", text: "+" + (ev.change.added || 0) }), h("span", { class: "del", text: "-" + (ev.change.removed || 0) })));
    if (status === "reverted") meta.push("reverted");
    const result = outcome(ev);
    if (result) meta.push(h("span", { class: result.bad ? "bad" : "", text: result.text }));
    if (status !== "running" && duration(ev.ms)) meta.push(h("span", { text: duration(ev.ms) }));
    d.append(h("summary", { "aria-label": toolTitle(ev) + " " + summarize(ev) + " " + status },
      h("span", { class: "step-icon" }, icon(toolIcon(ev.name))),
      h("span", { class: "step-name", text: toolTitle(ev) }),
      argNode(ev),
      meta.length ? h("span", { class: "step-meta" }, meta) : null,
      h("span", { class: "step-chevron" }, icon("chevron"))));
    const body = h("div", { class: "step-body" });
    // Steps inside the call (an explorer's reads and searches). While it runs
    // the newest few show under the row and the chat goes on below; once done
    // one line counts them, and the row opens to the whole list.
    const steps = ev.steps || [];
    let live = null;
    if (steps.length) {
      const running = status === "running";
      const recent = running ? steps.slice(-3) : [];
      live = h("div", { class: "substeps", role: running ? "status" : null },
        running && steps.length > recent.length ? h("div", { class: "substep more", text: "+" + (steps.length - recent.length) + " earlier" }) : null,
        recent.map((s, i) => h("div", { class: "substep" + (i === recent.length - 1 ? " current" : ""), text: s })),
        running ? null : h("button", { class: "substep more", text: steps.length + " step" + (steps.length === 1 ? "" : "s") + " · show", "aria-label": "Show the " + steps.length + " steps", onclick: () => { d.open = true; } }));
      body.append(h("ol", { class: "substep-list", "aria-label": "Steps" }, steps.map((s) => h("li", { text: s }))));
    }
    if (ev.args) body.append(h("div", { class: "io" }, h("span", { class: "io-label", text: parseJSON(ev.args).command ? "Command" : "Input" }), h("pre", { tabIndex: 0, text: inputText(ev) })));
    const out = ev.result || ev.detail || "";
    body.append(h("div", { class: "io" + (status === "error" ? " err" : "") }, h("span", { class: "io-label", text: status === "error" ? "Error" : "Output" }),
      h("pre", { tabIndex: 0, text: outputText(out) ? outputText(out) : status === "running" ? "Running…" : "No output." })));
    const a = parseJSON(ev.args), filePath = a.path || a.file;
    if (filePath) {
      const actions = h("div", { class: "step-actions" }, h("button", { class: "btn", text: "Open file", onclick: () => post("openToolPath", { tool: ev }) }));
      if (WRITE_TOOLS.has(ev.name)) {
        if (ev.change && ev.change.path) actions.append(h("button", { class: "btn", text: "Open diff", onclick: () => post("openDiff", { path: ev.change.path }) }));
        actions.append(h("button", {
          class: "btn", text: status === "reverted" ? "Reverted" : "Undo " + fileName(filePath),
          disabled: state.busy || state.meta.undoing || status === "reverted" || !(ev.change && ev.change.undoable),
          title: status === "reverted" ? "This write was reverted" : ev.change && ev.change.undoable ? "Restore this write byte for byte" : "Undo newer writes before this one",
          onclick: () => post("undo", { path: (ev.change && ev.change.path) || filePath }),
        }));
      }
      body.append(actions);
    }
    d.append(body);
    const shots = (ev.images || []).length ? h("div", { class: "shots" }, ev.images.map(shotCard)) : null;
    return (live || shots) ? h("div", { class: "step-wrap" }, d, live, shots) : d;
  }

  // Pictures the agent takes or looks at. Rows are rebuilt while a turn
  // streams, so the pixels are kept here by key and asked for only once.
  // A picture that has not decoded yet sits behind a placeholder and is
  // fetched again; clicking a failed card retries immediately.
  const MAX_PICTURE_TRIES = 3;
  const PICTURE_RETRY_MS = 900;
  const MAX_PICTURES = 80;
  const pictures = new Map(); // key -> { data, tries, error, timer }
  function clearPictures() {
    for (const p of pictures.values()) if (p && p.timer) clearTimeout(p.timer);
    pictures.clear();
  }
  function trimPictures() {
    while (pictures.size > 32) {
      const oldest = pictures.keys().next().value;
      if (!oldest) break;
      const p = pictures.get(oldest);
      if (p && p.timer) clearTimeout(p.timer);
      pictures.delete(oldest);
    }
  }
  const pictureFor = (key) => {
    let entry = pictures.get(key);
    if (!entry) {
      entry = { data: "", tries: 0, error: false, timer: 0 };
      pictures.set(key, entry);
      if (pictures.size > MAX_PICTURES) trimPictures();
    }
    return entry;
  };
  function shotCard(image) {
    const entry = pictureFor(image.key);
    const img = h("img", { alt: image.name, "data-shot": image.key, decoding: "async" });
    img.hidden = !entry.data;
    const slot = h("span", { class: "shot-rect", "aria-hidden": "true" });
    const card = h("button", {
      class: "browser-shot",
      title: image.path,
      "data-path": image.path,
      "aria-label": "Open image " + image.name,
      onclick: () => {
        if (entry.error) {
          entry.error = false;
          entry.tries = 0;
          entry.data = "";
          showPicture(card, image, entry);
          return;
        }
        post("openAttachment", { path: image.path });
      },
    }, slot, img);
    img.addEventListener("load", () => {
      card.classList.remove("loading", "failed");
      card.removeAttribute("aria-busy");
      img.hidden = false;
      slot.hidden = true;
    });
    img.addEventListener("error", () => {
      if (!img.getAttribute("src")) return;
      img.removeAttribute("src");
      img.hidden = true;
      entry.data = "";
      retryPicture(image.key);
    });
    showPicture(card, image, entry);
    return card;
  }
  // Puts one card into the state its picture is in: loading (and asks for the
  // pixels), loaded, or a failed-to-load error.
  function showPicture(card, image, entry) {
    const img = card.querySelector("img"), slot = card.querySelector(".shot-rect");
    if (entry.data) {
      card.classList.remove("loading", "failed");
      card.removeAttribute("aria-busy");
      card.title = image.path;
      entry.error = false;
      if (img.getAttribute("src") !== entry.data) img.src = entry.data;
      if (img.complete && img.naturalWidth > 0) {
        img.hidden = false;
        if (slot) slot.hidden = true;
      } else {
        img.hidden = false;
        if (slot) slot.hidden = true;
      }
      return;
    }
    if (entry.error) {
      card.classList.remove("loading");
      card.classList.add("failed");
      card.removeAttribute("aria-busy");
      img.hidden = true;
      if (slot) { slot.hidden = false; slot.textContent = "Image failed to load"; }
      card.title = "Could not load " + image.name + " (click to retry)";
      return;
    }
    card.classList.remove("failed");
    card.classList.add("loading");
    card.setAttribute("aria-busy", "true");
    card.title = "Loading image " + image.name + (entry.tries ? " (try " + Math.min(entry.tries + 1, MAX_PICTURE_TRIES) + " of " + MAX_PICTURE_TRIES + ")" : "");
    img.hidden = true;
    if (slot) { slot.hidden = false; slot.textContent = "Loading…"; }
    requestPicture(image.key, image.path, entry);
  }
  function requestPicture(key, path, entry) {
    if (!key) return;
    if (entry.timer) return;
    if (entry.tries >= MAX_PICTURE_TRIES) { entry.error = true; refreshPictures(key); return; }
    entry.tries += 1;
    post("loadImage", { path, key, attempt: entry.tries });
    entry.timer = setTimeout(() => { entry.timer = 0; retryPicture(key); }, PICTURE_RETRY_MS);
  }
  // No pixels came back (an empty preview or no answer at all): one driver per
  // key. Retry state never depends on the DOM — the card may be rebuilt at any
  // moment while a turn streams, so refreshPictures paints whatever is on
  // screen and the counter alone decides when to give up.
  function retryPicture(key) {
    const entry = pictures.get(key);
    if (!entry || entry.data || entry.error) return;
    clearTimeout(entry.timer);
    entry.timer = 0;
    if (entry.tries >= MAX_PICTURE_TRIES) { entry.error = true; refreshPictures(key); return; }
    refreshPictures(key);
  }
  // An empty answer (file not on disk yet, host busy) is asked again, a few
  // times, instead of leaving the card blank for good.
  function pictureLoaded(key, preview) {
    const entry = pictureFor(key);
    if (entry.timer) { clearTimeout(entry.timer); entry.timer = 0; }
    if (preview) { entry.data = preview; entry.error = false; refreshPictures(key); }
    else retryPicture(key);
  }
  const imageName = (card) => (card.getAttribute("aria-label") || "").replace(/^Open image /, "");
  const cssEscape = (value) => (window.CSS && CSS.escape ? CSS.escape(value) : String(value).replace(/["\\]/g, "\\$&"));
  function refreshPictures(key) {
    const entry = pictures.get(key);
    if (!entry) return;
    for (const img of document.querySelectorAll("img[data-shot]")) {
      if (img.dataset.shot !== key) continue;
      const card = img.closest(".browser-shot");
      if (card) showPicture(card, { key, name: imageName(card), path: card.dataset.path || "" }, entry);
    }
  }

  // Every screenshot call saves to a folder of its own, so pictures with one
  // name are versions of one thing. Any other file is itself: two index.html
  // in two folders are two pages. Oldest first, both inside and across groups.
  function fileVersions(files) {
    const latest = new Map();
    for (const file of files) { latest.delete(file.path); latest.set(file.path, file); }
    const groups = new Map();
    for (const file of latest.values()) {
      const key = /\.(?:png|jpe?g|webp|gif)$/i.test(file.name) ? file.name.toLowerCase() : file.path;
      const versions = [...(groups.get(key) || []), file];
      groups.delete(key);
      groups.set(key, versions);
    }
    return [...groups.values()];
  }

  // Files sit in one row of small chips; a click opens the file (or its folder).
  const FILE_CHIPS = 4;
  function fileChip(versions) {
    const file = versions[versions.length - 1], n = versions.length;
    const act = () => post(file.openable && !window.axonRemoteFiles ? "openFile" : "revealFile", { path: file.path });
    return h("button", { class: "file-chip", title: file.path + (n > 1 ? " (" + n + " versions)" : ""), "aria-label": "Open " + file.name, onclick: act,
      oncontextmenu: (e) => { e.preventDefault(); post("revealFile", { path: file.path }); } },
      icon("file"), h("span", { class: "file-name", text: file.name }), n > 1 ? h("span", { class: "file-ver", text: "v" + n }) : null);
  }
  function fileStrip(files, messageId) {
    const strip = h("div", { class: "files", role: "group", "aria-label": "Files" }, files.slice(0, FILE_CHIPS).map(fileChip));
    if (files.length > FILE_CHIPS) {
      const d = details("files:" + (messageId || ""), "file-more");
      d.append(h("summary", { text: "+" + (files.length - FILE_CHIPS) + " more" }), ...files.slice(FILE_CHIPS).map(fileChip));
      strip.append(d);
    }
    return strip;
  }

  function changesCard(events) {
    const unique = new Map();
    events.forEach((e) => unique.set(e.change.path, e.change));
    const changes = [...unique.values()];
    const sum = (k) => changes.reduce((n, c) => n + (c[k] || 0), 0);
    const undo = h("button", { class: "btn", text: state.meta.undoing ? "Undoing…" : "Undo", disabled: state.busy || state.meta.undoing, title: undoTarget(), onclick: () => post("undo") });
    return h("div", { class: "changes" },
      h("div", { class: "changes-head" },
        h("span", { class: "changes-title", text: "Edited " + changes.length + " file" + (changes.length === 1 ? "" : "s") }),
        h("span", { class: "delta" }, h("span", { class: "add", text: "+" + sum("added") }), h("span", { class: "del", text: "-" + sum("removed") }), undo)),
      changes.map((c) => {
        const rel = c.relative || c.path || "", slash = rel.lastIndexOf("/");
        return h("button", { class: "change-row", "aria-label": "Open diff " + (c.name || rel), onclick: () => post("openDiff", { path: c.path }) },
          h("span", { class: "change-path" }, h("strong", { text: c.name || fileName(rel) }), slash >= 0 ? h("span", { text: "  " + rel.slice(0, slash + 1) }) : null),
          h("span", { class: "delta" }, h("span", { class: "add", text: "+" + (c.added || 0) }), h("span", { class: "del", text: "-" + (c.removed || 0) })));
      }));
  }

  function undoTarget() {
    const edits = state.meta.edits || [];
    const last = edits[edits.length - 1];
    const p = (last && (last.Path || last.path)) || "";
    return "Restore " + (p ? shortPath(p) : "the last edit") + " byte for byte";
  }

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

  // ---------------------------------------------------------------------------
  // Dock: goal, plan, status line
  // ---------------------------------------------------------------------------

  let lastDirKey = "";
  function renderDirection() {
    const d = state.meta.direction;
    if (!d || (!d.intent && !(d.checkpoints || []).length) || ui.view !== "chat") {
      if (lastDirKey !== "") {
        lastDirKey = "";
        els.direction.classList.add("hidden");
        els.direction.replaceChildren();
      }
      return;
    }
    const key = JSON.stringify(d);
    if (key === lastDirKey) return;
    lastDirKey = key;
    const laneLabel = d.lane === "maximizer" ? "✦ 3-Judge Maximizer" : (d.reviewerTier || (d.lane === "fast" ? "Fast Lane" : "Frontier Gate"));
    const head = h("div", { class: "dir-head" },
      h("span", { class: "dir-glyph", "aria-hidden": "true", text: "✦" }),
      h("span", { class: "dir-intent", text: d.intent || "Direction", title: d.intent || "" }),
      h("span", { class: "dir-badges" },
        h("span", { class: "dir-tier" + (d.lane === "maximizer" ? " max" : ""), text: laneLabel }),
        typeof d.confidence === "number" ? h("span", { class: "dir-conf", text: d.confidence + "%", title: "Confidence: " + d.confidence + "%" }) : null));
    const glyphFor = { done: "✓", active: "●", redirected: "↺", pending: "○" };
    const steps = (d.checkpoints || []).length
      ? h("div", { class: "dir-steps" }, d.checkpoints.map((c) =>
          h("span", {
            class: "dir-step " + (c.status || "pending"),
            title: c.title + (c.note ? " — " + c.note : ""),
            "aria-label": c.title + " (" + (c.status || "pending") + ")",
          }, h("span", { class: "dir-step-mark", "aria-hidden": "true", text: glyphFor[c.status] || "○" }), h("span", { text: c.title }))))
      : null;
    let cmp = null;
    if (d.comparison && Array.isArray(d.comparison.options) && d.comparison.options.length) {
      cmp = h("div", { class: "dir-compare" },
        h("div", { class: "dir-compare-q", text: d.comparison.question || "Tradeoff comparison" }),
        h("div", { class: "dir-compare-opts" }, d.comparison.options.map((opt) =>
          h("button", {
            class: "dir-opt" + (opt.recommended ? " rec" : ""),
            "aria-label": "Steer direction: " + opt.label,
            title: "Steer toward " + opt.label,
            onclick: () => {
              const steerText = "Direction choice: " + opt.label + (opt.summary ? " — " + opt.summary : "");
              if (!state.busy) post("ask", { prompt: steerText, images: [], files: [] });
              else { els.prompt.value = steerText; onPromptInput(); els.prompt.focus(); }
            }
          },
            h("span", { class: "dir-opt-top" },
              h("strong", { text: opt.label }),
              opt.recommended ? h("span", { class: "dir-rec-tag", text: "Recommended" }) : null),
            opt.summary ? h("span", { class: "dir-opt-sub", text: opt.summary }) : null))));
    }
    els.direction.replaceChildren(head, steps, cmp);
    els.direction.classList.remove("hidden");
  }

  let lastGoalKey = "";
  function renderGoal() {
    const g = state.meta.goal;
    if (!g || ui.view !== "chat") {
      if (lastGoalKey !== "") {
        lastGoalKey = "";
        els.goal.classList.add("hidden");
        els.goal.replaceChildren();
      }
      return;
    }
    const key = JSON.stringify(g);
    if (key === lastGoalKey) return;
    lastGoalKey = key;
    const label = { met: "✓", failed: "✗", stale: "↻", open: "·", unverifiable: "?" };
    const crits = g.criteria || [];
    const metCount = crits.filter((k) => k.state === "met").length;
    const anyFailed = crits.some((k) => k.state === "failed") || Boolean(g.unchecked);
    const badgeText = g.unchecked ? "unchecked" : crits.length ? `${metCount}/${crits.length} ${metCount === crits.length ? "✓" : "·"}` : "";
    const badgeClass = anyFailed ? "goal-badge err" : (crits.length && metCount === crits.length) ? "goal-badge ok" : "goal-badge";
    const box = details("goal", "goal-pill", false);
    const summary = h("summary", { class: "goal-summary" },
      h("span", { class: "goal-intent", text: "Goal: " + g.intent, title: g.intent }),
      badgeText ? h("span", { class: badgeClass, text: badgeText }) : null);
    const bodyItems = [];
    if (g.unchecked) bodyItems.push(h("span", { class: "goal-crit unchecked", text: "no check recorded", title: "Files changed but no criteria were recorded" }));
    for (const k of crits) {
      bodyItems.push(h("span", {
        class: "goal-crit " + k.state, text: k.id + " " + (label[k.state] || k.state), "aria-label": k.id + " " + k.state + ": " + k.text,
        title: k.text + " — " + k.state + (k.evidence ? " (#" + k.evidence + ")" : "") + (k.oracle ? " · oracle: " + k.oracle : "") + (k.note ? " · " + k.note : ""),
      }));
    }
    box.replaceChildren(summary, h("div", { class: "goal-body" }, h("div", { class: "goal-full", text: g.intent }), bodyItems.length ? h("div", { class: "goal-crits" }, ...bodyItems) : null));
    els.goal.replaceChildren(box);
    els.goal.classList.remove("hidden");
  }

  let lastPlanKey = "";
  function renderPlan() {
    const t = state.meta.task;
    if (!t || !(t.steps || []).length || ui.view !== "chat") {
      if (lastPlanKey !== "") { lastPlanKey = ""; els.plan.classList.add("hidden"); }
      return;
    }
    const key = JSON.stringify(t);
    if (key === lastPlanKey) return;
    lastPlanKey = key;
    const done = t.steps.filter((s) => s.done).length;
    els.plan.open = disclosure.has("plan") ? disclosure.get("plan") : false;
    els.plan.replaceChildren(h("summary", { text: "☰ Plan · " + done + "/" + t.steps.length + (t.goal ? " · " + t.goal : "") }),
      ...t.steps.map((s, i) => h("div", { class: "plan-step" + (s.done ? " done" : i === t.current_step ? " current" : ""), text: (s.done ? "✓ " : i === t.current_step ? "› " : "  ") + (s.description || "") })));
    els.plan.classList.remove("hidden");
  }

  function statusVerb() {
    const s = String(state.meta.status || "");
    const tool = s.match(/^Running (\w+)/);
    if (tool) return ({ read: "Reading", write: "Editing", exec: "Running", search: "Searching", explore: "Exploring", checkpoint: "Checkpointing", recall: "Recalling", goal: "Recording the goal", task: "Planning", council: "Consulting 3-Judge Council", mentor_consult: "Consulting Frontier Council", ideal_maximizer: "Consulting 3-Judge Council", direction_checkpoint: "Updating direction", chatgpt_chat: "Chatting with ChatGPT", claude_chat: "Chatting with Claude", gemini_chat: "Chatting with Gemini" })[tool[1]] || "Working";
    if (/checkpoint/i.test(s)) return "Checkpointing";
    if (/compact|fold/i.test(s)) return "Compacting";
    if (/undo/i.test(s)) return "Undoing";
    return "Thinking";
  }
  const statusVerbEl = h("span", { class: "status-verb" });
  const statusSecsEl = h("span");
  els.statusLine.append(
    h("span", { class: "spinner", text: "■" }),
    statusVerbEl,
    statusSecsEl,
    h("span", { class: "status-hint", text: "esc to interrupt" }),
  );
  function renderStatusLine() {
    const busy = state.busy || state.meta.undoing;
    els.statusLine.classList.toggle("hidden", !busy || ui.view !== "chat");
    if (!busy) return;
    const secs = Math.max(0, Math.round((Date.now() - ui.busySince) / 1000));
    const verb = statusVerb() + "…";
    if (statusVerbEl.textContent !== verb) statusVerbEl.textContent = verb;
    const secText = "(" + secs + "s)";
    if (statusSecsEl.textContent !== secText) statusSecsEl.textContent = secText;
  }
  setInterval(() => { if (state.busy || state.meta.undoing) renderStatusLine(); }, 1000);

  // ---------------------------------------------------------------------------
  // Composer
  // ---------------------------------------------------------------------------

  const COMMANDS = [
    ["/new", "Start a new conversation"], ["/undo", "Restore the last edit byte for byte"], ["/cd", "Change the working directory"],
    ["/pwd", "Show the working directory"], ["/model", "Choose the model"], ["/pruner", "Choose who decides checkpoints"],
    ["/explorer", "Choose the read-only explorer"], ["/session", "Session details"], ["/switch", "Past conversations"],
    ["/trace", "Open the trace log"], ["/timemap", "Heatmap of where time and tokens went"], ["/config", "Open the configuration"], ["/tui", "Open the Axon terminal UI"],
    ["/browser", "Connect existing Chrome Tab-Group extension"],
    ["/mentor", "Toggle Frontier Mentor (or /mentor login)"], ["/maximizer", "Toggle 3-Judge Ideal Maximizer"], ["/agile", "Toggle agile mode: fast actions, short thinking"],
    ["/quit", "Stop the Axon runtime"], ["/help", "Commands and shortcuts"],
  ];

  function autoGrow() { els.prompt.style.height = "auto"; els.prompt.style.height = Math.min(180, Math.max(20, els.prompt.scrollHeight)) + "px"; }
  function persist() {
    if (vscode.setState) {
      const slim = pendingAttachments.map((a) => ({ path: a.path, name: a.name, kind: a.kind, isImageFile: a.isImageFile, size: a.size, preview: (a.preview || "").length <= 120000 ? a.preview : "" }));
      vscode.setState({ simple: ui.simple, view: ui.view, draft: els.prompt.value, inspector: ui.inspector, streamCadence: ui.streamCadence, attachments: slim });
    }
  }

  function hasBlockedImages() {
    return !state.meta.vision && pendingAttachments.some((a) => a.kind === "image");
  }

  function addAttachments(items) {
    for (const item of items || []) {
      if (!item || !item.path) continue;
      if (pendingAttachments.some((x) => x.path === item.path)) continue;
      pendingAttachments.push(item);
    }
    renderComposer();
    persist();
  }

  function stageBrowserFiles(fileList) {
    for (const f of fileList || []) {
      if (!f || f.size > 8 * 1024 * 1024) continue;
      const reader = new FileReader();
      reader.onload = () => {
        const res = String(reader.result || "");
        const comma = res.indexOf(",");
        if (comma < 0) return;
        post("stageAttachment", { name: f.name || "pasted-image.png", mime: f.type || "", data: res.slice(comma + 1) });
      };
      reader.readAsDataURL(f);
    }
  }

  let optimisticCount = 0, optimisticUntil = 0;

  function send() {
    const text = els.prompt.value.trim();
    if ((!text && !pendingAttachments.length) || state.busy || hasBlockedImages()) return;
    const images = pendingAttachments.filter((a) => a.kind === "image").map((a) => a.path);
    const files = pendingAttachments.filter((a) => a.kind !== "image").map((a) => a.path);
    const optimisticAttachments = pendingAttachments.map((a) => ({ path: a.path, name: a.name, kind: a.kind, preview: a.preview || "" }));
    post("ask", { prompt: text, images, files });
    els.prompt.value = "";
    pendingAttachments = [];
    onPromptInput();
    forceBottom = true;
    // Optimistically render user turn at 0ms for normal prompts (not slash commands).
    if (!text.startsWith("/")) {
      const now = Date.now();
      const iso = new Date(now).toISOString();
      state.messages.push(
        { id: "opt-user-" + now, role: "user", content: text, ...(optimisticAttachments.length ? { attachments: optimisticAttachments } : {}), createdAt: iso },
        { id: "opt-asst-" + now, role: "assistant", content: "", events: [], status: "running", createdAt: iso },
      );
      state.busy = true;
      state.meta.status = "Thinking";
      ui.busySince = now;
      optimisticCount = state.messages.length;
      optimisticUntil = now + 4000;
      renderNow();
    }
  }

  function onPromptInput() {
    autoGrow();
    renderMenu();
    renderComposer();
    persist();
  }

  function renderMenu() {
    const v = els.prompt.value.trimStart();
    const open = v.startsWith("/") && !v.includes(" ") && !v.includes("\n");
    ui.menu = open ? COMMANDS.filter(([c]) => c.startsWith(v.toLowerCase())) : [];
    if (!ui.menu.length) { els.menu.classList.add("hidden"); els.prompt.removeAttribute("aria-activedescendant"); return; }
    ui.menuIndex = Math.min(ui.menuIndex, ui.menu.length - 1);
    els.menu.replaceChildren(...ui.menu.map(([cmd, desc], i) => h("button", {
      class: "menu-item", id: "cmd-" + i, role: "option", "aria-selected": String(i === ui.menuIndex), tabIndex: -1,
      onmousedown: (e) => { e.preventDefault(); pickCommand(i); },
    }, h("code", { text: cmd }), h("span", { text: desc }))));
    els.menu.classList.remove("hidden");
    els.prompt.setAttribute("aria-activedescendant", "cmd-" + ui.menuIndex);
  }

  function pickCommand(i) {
    const cmd = ui.menu[i] && ui.menu[i][0];
    if (!cmd) return;
    if (cmd === "/cd") { els.prompt.value = "/cd "; onPromptInput(); els.prompt.focus(); return; }
    els.prompt.value = cmd;
    send();
  }

  els.prompt.addEventListener("input", onPromptInput);
  els.prompt.addEventListener("keydown", (e) => {
    if (ui.menu.length) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); ui.menuIndex = (ui.menuIndex + (e.key === "ArrowDown" ? 1 : ui.menu.length - 1)) % ui.menu.length; renderMenu(); return; }
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !e.isComposing)) { e.preventDefault(); pickCommand(ui.menuIndex); return; }
      if (e.key === "Escape") { e.preventDefault(); if (els.prompt.value.trim() === "/") { els.prompt.value = ""; onPromptInput(); } else { ui.menu = []; els.menu.classList.add("hidden"); els.prompt.removeAttribute("aria-activedescendant"); } return; }
    }
    if (e.key === "Escape" && state.busy) { e.preventDefault(); post("cancel"); return; }
    if (e.key === "Enter" && !e.shiftKey && !e.altKey && !e.isComposing) { e.preventDefault(); send(); }
  });

  function shortModel(v) {
    if (!v) return "";
    const parts = String(v).split("/");
    return parts.length > 1 ? parts.slice(1).join("/") : String(v);
  }

  els.prompt.addEventListener("paste", (e) => {
    const dt = e.clipboardData;
    if (!dt || !dt.items) return;
    const files = [];
    for (const item of dt.items) {
      if (item.kind === "file") {
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    }
    if (files.length) {
      e.preventDefault();
      stageBrowserFiles(files);
    }
  });
  chatCol.addEventListener("dragover", (e) => {
    if (e.dataTransfer && Array.from(e.dataTransfer.types || []).includes("Files")) {
      e.preventDefault();
      chatCol.classList.add("drag-over");
    }
  });
  chatCol.addEventListener("dragleave", (e) => {
    if (e.target === chatCol || !chatCol.contains(e.relatedTarget)) chatCol.classList.remove("drag-over");
  });
  chatCol.addEventListener("drop", (e) => {
    chatCol.classList.remove("drag-over");
    if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) {
      e.preventDefault();
      stageBrowserFiles(e.dataTransfer.files);
    }
  });

  function renderAttachments() {
    const vision = Boolean(state.meta.vision);
    els.attachButton.title = vision
      ? "Attach images or files (or paste screenshot / drop files)"
      : "Attach files (current model is text-only — switch to a Vision model for image input)";
    els.attachButton.setAttribute("aria-label", vision ? "Attach files or images" : "Attach files");
    if (!pendingAttachments.length) {
      els.attachTray.classList.add("hidden");
      els.attachTray.replaceChildren();
      els.attachWarn.classList.add("hidden");
      els.attachWarn.replaceChildren();
      return;
    }
    els.attachTray.classList.remove("hidden");
    els.attachTray.replaceChildren(...pendingAttachments.map((a, idx) => {
      const unsupported = a.kind === "image" && !vision;
      return h("div", { class: "attach-chip" + (unsupported ? " unsupported" : "") },
        a.kind === "image" && a.preview
          ? h("img", { class: "attach-thumb", src: a.preview, alt: a.name || "Image" })
          : icon("file"),
        h("span", { class: "attach-name", text: a.name || fileName(a.path), title: a.path }),
        h("button", { class: "attach-remove", text: "×", "aria-label": "Remove " + (a.name || "attachment"), onclick: () => {
          pendingAttachments.splice(idx, 1);
          renderComposer();
          persist();
        } }));
    }));
    if (hasBlockedImages()) {
      els.attachWarn.classList.remove("hidden");
      els.attachWarn.replaceChildren(
        h("span", { text: (shortModel(state.meta.model) || "Selected model") + " does not support image input." }),
        h("span", { class: "attach-warn-actions" },
          h("button", { class: "ins-link", text: "Pick Vision model", onclick: () => { models.filter = "vision"; models.asked = ""; openPanel("settings", "model"); } }),
          h("button", { class: "ins-link", text: "Send as file path", onclick: () => {
            pendingAttachments = pendingAttachments.map((a) => (a.kind === "image" ? Object.assign({}, a, { kind: "file" }) : a));
            renderComposer();
            persist();
          } })));
    } else {
      els.attachWarn.classList.add("hidden");
      els.attachWarn.replaceChildren();
    }
  }

  let lastSendBusy = null;
  function renderComposer() {
    const m = state.meta;
    const busy = state.busy;
    renderAttachments();
    if (lastSendBusy !== busy) {
      lastSendBusy = busy;
      els.send.classList.toggle("stop", busy);
      els.send.replaceChildren(icon(busy ? "stop" : "send"));
      els.send.setAttribute("aria-label", busy ? "Stop current turn" : "Send message");
    }
    els.send.title = busy ? "Stop (Esc)" : hasBlockedImages() ? "Current model does not support images" : "Send (Enter)";
    const hasInput = Boolean(els.prompt.value.trim()) || pendingAttachments.length > 0;
    els.send.disabled = !busy && (!hasInput || Boolean(m.undoing) || hasBlockedImages());
    els.prompt.placeholder = busy ? "Axon is working — Esc to stop" : "Type / for commands";
    els.prompt.setAttribute("aria-busy", String(busy));
    els.cwdChip.lastChild.textContent = fileName(m.cwd) || shortPath(m.cwd) || "Workspace";
    els.cwdChip.title = m.cwd ? "Working directory: " + m.cwd : "Choose working directory";
    els.modelChip.lastChild.textContent = shortModel(m.model) || "Model";
    els.modelChip.title = (m.model || "Choose model") + (m.route ? " via " + m.route : "");
    els.maximizerChip.textContent = !m.mentor ? "✦ Council Off" : (m.maximizer ? "✦ Strict 3×" : "✦ Council 3×");
    els.maximizerChip.classList.toggle("active", Boolean(m.mentor));
    els.maximizerChip.disabled = state.busy || m.mentorAvailable === false;
    els.maximizerChip.title = m.maximizer
      ? "Strict Council ON: checks with all 3 Frontier brothers on every edit (click for adaptive 3-Judge Council)"
      : m.mentor
        ? "3-Judge Council ON (ChatGPT + Claude + Gemini in parallel) — click to toggle Strict Always-Check"
        : "Frontier Council OFF — click to enable";
    els.routeBadge.textContent = m.route || m.provider || "Auto";
    els.routeBadge.title = m.route ? "Route: " + m.route : "Provider: " + (m.provider || "default");
    const used = (m.usage && m.usage.lastPrompt) || 0, limit = m.checkpointTokens || 0;
    const ratio = limit ? Math.min(1, used / limit) : 0;
    els.meterFill.setAttribute("stroke-dashoffset", String(2 * Math.PI * 6 * (1 - ratio)));
    els.meter.classList.toggle("high", ratio >= 0.6);
    els.meterLabel.textContent = used ? kTokens(used) : (limit ? "0%" : "");
    els.meter.title = limit ? "Context ~" + kTokens(used) + " / " + kTokens(limit) + " (" + Math.round(ratio * 100) + "%)" : "Context usage";
    els.meter.setAttribute("aria-label", "Context usage " + (limit ? Math.round(ratio * 100) + "% of checkpoint size" : ""));
    const u = m.usage || {};
    const hit = u.prompt && u.cached ? Math.round((u.cached / u.prompt) * 100) : 0;
    els.footCost.textContent = money(u.cost || 0);
    const tokenBits = [
      u.prompt ? kTokens(u.prompt) + " in" : "0 in",
      u.completion ? kTokens(u.completion) + " out" : "0 out",
      hit ? hit + "% cache" : "",
    ].filter(Boolean);
    els.footTokens.textContent = " · " + tokenBits.join(" · ");
    els.footRight.title = "Cost: " + money(u.cost || 0) + " · Input: " + (u.prompt || 0) + " · Output: " + (u.completion || 0) + (u.cached ? " · Cached: " + u.cached + " (" + hit + "%)" : "");
  }

  // ---------------------------------------------------------------------------
  // Dictation: the host relays audio to the speech gateway; partials carry the
  // whole transcript so far, so dictation owns one span of the prompt.
  // ---------------------------------------------------------------------------

  const dictation = { on: false, span: null, stream: null, ctx: null, proc: null, source: null };
  function dictBegin() {
    const v = els.prompt.value, a = els.prompt.selectionStart == null ? v.length : els.prompt.selectionStart, b = els.prompt.selectionEnd == null ? a : els.prompt.selectionEnd;
    dictation.span = { before: v.slice(0, a), after: v.slice(b) };
  }
  function dictWrite(text, final) {
    if (!dictation.span) dictBegin();
    const t = String(text || "").trim(), d = dictation.span;
    const pre = t && d.before && d.before.slice(-1).trim() ? " " : "";
    const post2 = final && t && d.after && d.after.charAt(0).trim() ? " " : "";
    const head = d.before + pre + t + post2;
    els.prompt.value = head + d.after;
    els.prompt.selectionStart = els.prompt.selectionEnd = head.length;
    onPromptInput();
    if (final) { dictation.span = null; els.prompt.focus(); }
  }
  function setMic(on, disabled, host) {
    if (on && !dictation.on) dictBegin();
    dictation.on = on;
    els.mic.classList.toggle("recording", on);
    els.mic.setAttribute("aria-pressed", String(on));
    els.mic.disabled = Boolean(disabled);
    if (!on || host) stopCapture(); else if (!dictation.stream) startCapture();
  }
  async function startCapture() {
    try { dictation.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false }); }
    catch { setMic(false, false); post("dictationAbort"); return; }
    dictation.ctx = new AudioContext({ sampleRate: 48000 });
    dictation.source = dictation.ctx.createMediaStreamSource(dictation.stream);
    const ratio = 48000 / 16000;
    dictation.proc = dictation.ctx.createScriptProcessor(4096, 1, 1);
    dictation.proc.onaudioprocess = (e) => {
      const input = e.inputBuffer.getChannelData(0), n = Math.floor(input.length / ratio), out = new Int16Array(n);
      for (let i = 0; i < n; i++) { const s = Math.max(-1, Math.min(1, input[Math.floor(i * ratio)])); out[i] = s < 0 ? s * 0x8000 : s * 0x7fff; }
      let bytes = ""; for (let i = 0; i < out.length; i++) bytes += String.fromCharCode(out[i] & 0xff, (out[i] >> 8) & 0xff);
      post("dictationChunk", { data: btoa(bytes) });
    };
    dictation.source.connect(dictation.proc); dictation.proc.connect(dictation.ctx.destination);
  }
  function stopCapture() {
    for (const k of ["proc", "source"]) if (dictation[k]) { dictation[k].disconnect(); dictation[k] = null; }
    if (dictation.stream) { dictation.stream.getTracks().forEach((t) => t.stop()); dictation.stream = null; }
    if (dictation.ctx) { dictation.ctx.close(); dictation.ctx = null; }
  }

  // ---------------------------------------------------------------------------
  // Panels: past conversations and controls
  // ---------------------------------------------------------------------------

  function openPanel(kind, tab) {
    if (!ui.panel) returnFocus = document.activeElement;
    ui.panel = kind;
    if (tab) ui.tab = tab;
    els.overlay.classList.remove("hidden");
    els.app.inert = true;
    els.titleButton.setAttribute("aria-expanded", String(kind === "history"));
    renderPanel();
    const first = kind === "history" ? els.overlay.querySelector(".search") : els.overlay.querySelector('.tab[aria-selected="true"]');
    (first || els.overlay.querySelector(".panel")).focus();
  }
  function closePanel() {
    if (!ui.panel) return;
    ui.panel = "";
    els.overlay.classList.add("hidden");
    els.overlay.replaceChildren();
    els.app.inert = false;
    els.titleButton.setAttribute("aria-expanded", "false");
    (returnFocus && returnFocus.isConnected ? returnFocus : els.prompt).focus();
  }
  els.overlay.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { e.preventDefault(); closePanel(); return; }
    if (e.key !== "Tab") return;
    const controls = [...els.overlay.querySelectorAll("button:not(:disabled),input:not(:disabled),select:not(:disabled)")].filter((x) => x.getClientRects().length);
    const first = controls[0], last = controls[controls.length - 1];
    if (!first) { e.preventDefault(); return; }
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  });

  // Re-rendering a panel keeps the focused control and any text being typed.
  function renderPanel() {
    if (!ui.panel) return;
    const active = document.activeElement;
    const controls = [...els.overlay.querySelectorAll("button,input,select")];
    const index = controls.indexOf(active), value = active && active.value, caret = active && active.selectionStart;
    const panel = ui.panel === "history" ? historyPanel() : settingsPanel();
    els.overlay.replaceChildren(panel);
    if (index >= 0) {
      const next = els.overlay.querySelectorAll("button,input,select")[index];
      if (next) {
        next.focus({ preventScroll: true });
        if (next.tagName === "INPUT" && typeof value === "string") { next.value = value; try { next.setSelectionRange(caret, caret); } catch { /* not a text input */ } }
      }
    }
  }

  function panelFrame(title, ...body) {
    return h("div", { class: "panel", role: "dialog", "aria-modal": "true", "aria-label": title, tabIndex: -1 },
      h("div", { class: "panel-head" }, h("h2", { text: title }), iconButton("close", "Close", closePanel)), ...body);
  }

  function historyPanel() {
    const q = ui.historyQuery.toLowerCase();
    // Chats nobody wrote in are not past conversations.
    const sessions = (state.meta.sessions || []).filter((s) => (s.current || s.turn !== 0) && (!q || ((s.title || "") + " " + (s.cwd || "")).toLowerCase().includes(q)));
    const search = h("input", { type: "search", class: "search", placeholder: "Search conversations", "aria-label": "Search saved conversations", value: ui.historyQuery,
      oninput: (e) => { ui.historyQuery = e.target.value; renderPanel(); } });
    const list = [];
    let group = "";
    for (const s of sessions) {
      const g = dateGroup(s.started_at);
      if (g !== group) { list.push(h("div", { class: "group-label", text: g })); group = g; }
      list.push(h("button", {
        class: "row-button chat-row" + (s.current ? " active" : ""), disabled: state.busy, "aria-current": s.current ? "true" : null,
        "aria-label": s.title || "Untitled chat", onclick: () => { post("selectSession", { path: s.path }); closePanel(); },
      }, h("span", { class: "row-main" }, h("div", { class: "row-title", text: s.title || "Untitled chat" }), h("div", { class: "row-sub", text: shortPath(s.cwd || s.path) })),
        h("span", { class: "row-end", text: s.turn ? s.turn + " turns" : "" })));
    }
    if (!sessions.length) list.push(h("div", { class: "empty-note", text: q ? "No conversations match your search." : "No conversations yet." }));
    return panelFrame("Past conversations",
      h("div", { class: "panel-body" }, h("div", { class: "inline" }, search, h("button", { class: "btn", text: "New chat", onclick: () => { closePanel(); newChat(); } })), list));
  }

  // Only a host that can switch versions sends meta.update.
  function renderUpdateBar() {
    const u = state.meta.update || {};
    const key = JSON.stringify([u.offer, u.installing, u.reload, u.error, u.current, u.latest]);
    if (els.updateBar.dataset.key === key) return;
    els.updateBar.dataset.key = key;
    let body = [];
    if (u.installing) body = [h("p", { text: "Switching to axon " + u.installing + "…" })];
    else if (u.reload) body = [h("p", { text: "The Axon extension was updated too. Reload the window to use it." }), h("button", { class: "btn primary", text: "Reload", onclick: () => post("reloadWindow") })];
    else if (u.offer) body = [h("p", { text: u.error || (u.current === u.latest ? "The Axon extension has an update to " + u.latest + "." : "Axon " + u.latest + " is available. You have " + u.current + ".") }),
      h("button", { class: "btn primary", text: "Update", onclick: () => post("installRelease", { tag: u.latest }) }),
      h("button", { class: "btn", text: "All versions", onclick: () => openPanel("settings", "version") }),
      h("button", { class: "btn", text: "Skip", title: "Do not ask again about " + u.latest, onclick: () => post("skipRelease") })];
    els.updateBar.replaceChildren(...body);
    els.updateBar.classList.toggle("hidden", !body.length);
  }

  function versionTab() {
    const u = state.meta.update || {};
    const note = u.installing ? "Switching to axon " + u.installing + "…" : u.error || (u.loading ? "Looking for releases…" : "");
    return h("div", { class: "section" },
      h("div", { class: "inline version-head" }, h("div", { class: "section-title", text: "Axon " + (u.current || "version unknown") }),
        h("button", { class: "btn", text: "Check now", disabled: Boolean(u.loading || u.installing), onclick: () => post("checkReleases") })),
      note ? h("div", { class: "notice" + (u.error && !u.installing ? " failed" : ""), role: "status", text: note }) : null,
      (u.releases || []).map((r) => {
        const current = r.tag === u.current;
        return h("div", { class: "version-row" + (current ? " active" : "") },
          h("span", { class: "row-main" }, h("span", { class: "row-title", text: r.tag + (r.tag === u.latest ? " · latest" : "") }), h("span", { class: "row-sub", text: new Date(r.date).toLocaleDateString() })),
          current ? h("span", { class: "row-end", text: "Installed" })
            : h("button", { class: "btn", text: "Use", "aria-label": "Use axon " + r.tag, disabled: Boolean(u.installing), onclick: () => post("installRelease", { tag: r.tag }) }));
      }));
  }

  const TABS = [["model", "Model"], ["inference", "Inference"], ["context", "Context"], ["workspace", "Workspace"], ["session", "Session"], ["version", "Version"], ["help", "Help"]];
  function settingsPanel() {
    const tabList = TABS.filter(([k]) => k !== "version" || state.meta.update);
    const tabs = h("div", { class: "tabs", role: "tablist", "aria-label": "Controls", "aria-orientation": "vertical" }, tabList.map(([k, label]) => h("button", {
      class: "tab", role: "tab", "aria-selected": String(ui.tab === k), tabIndex: ui.tab === k ? 0 : -1, text: label,
      onclick: () => { ui.tab = k; renderPanel(); },
      onkeydown: (e) => {
        if (!["ArrowRight", "ArrowLeft", "ArrowDown", "ArrowUp"].includes(e.key)) return;
        e.preventDefault();
        const fwd = e.key === "ArrowRight" || e.key === "ArrowDown";
        const i = tabList.findIndex(([x]) => x === ui.tab), n = (i + (fwd ? 1 : tabList.length - 1)) % tabList.length;
        ui.tab = tabList[n][0]; renderPanel(); els.overlay.querySelector('.tab[aria-selected="true"]').focus();
      },
    })));
    const body = h("div", { class: "panel-body", role: "tabpanel", "aria-label": (TABS.find(([k]) => k === ui.tab) || TABS[0])[1] });
    if (ui.tab === "model") body.append(modelTab());
    else if (ui.tab === "inference") body.append(inferenceTab());
    else if (ui.tab === "context") body.append(contextTab());
    else if (ui.tab === "session") body.append(sessionTab());
    else if (ui.tab === "workspace") body.append(workspaceTab());
    else if (ui.tab === "version" && state.meta.update) body.append(versionTab());
    else body.append(helpTab());
    const simple = h("label", { class: "simple-toggle", title: "Simple view: only the answer, files and what is running" },
      h("input", { type: "checkbox", checked: ui.simple, onchange: (e) => { ui.simple = e.target.checked; document.body.classList.toggle("simple", ui.simple); persist(); } }),
      h("span", { text: "Simple view" }));
    const nav = h("nav", { class: "settings-nav", "aria-label": "Settings sections" }, tabs, simple);
    return panelFrame("Axon controls", h("div", { class: "settings-shell" }, nav, body));
  }

  function askModels() {
    const provider = selectedProvider();
    const key = provider + "\u0000" + models.query + "\u0000" + models.filter;
    if (models.asked === key) return;
    models.asked = key;
    post("modelsSearch", { provider, query: models.query, filter: models.filter });
  }
  function isFav(id) { return (state.meta.favorites || []).includes(id); }
  function providerNames() {
    const names = Object.keys(state.meta.providers || {});
    if (state.meta.provider && !names.includes(state.meta.provider)) names.unshift(state.meta.provider);
    return [...new Set(names)].sort();
  }
  function selectedProvider() {
    const names = providerNames();
    if (!models.provider || !names.includes(models.provider)) models.provider = state.meta.provider || names[0] || "";
    return models.provider;
  }
  function providerIsOpenRouter(provider) {
    return provider === "openrouter" || (provider === state.meta.provider && Boolean(state.meta.openrouter));
  }
  function modelList(list, provider) {
    const m = state.meta;
    return h("div", { class: "model-list", role: "list" }, list.map((x) => {
      const fav = isFav(x.id);
      const openrouter = providerIsOpenRouter(provider);
      return h("div", { class: "model-row" + (provider === m.provider && x.id === m.model ? " active" : ""), role: "listitem" },
        openrouter ? h("button", { class: "icon-button star" + (fav ? " on" : ""), text: fav ? "★" : "☆", "aria-label": (fav ? "Remove from favorites: " : "Add to favorites: ") + x.id,
          onclick: () => { post("toggleFavorite", { model: x.id, on: !fav }); models.asked = ""; post("modelsSearch", { provider, query: models.query, filter: models.filter }); } }) : null,
        h("button", { class: "model-pick", title: x.id, "aria-label": "Use " + provider + "/" + x.id, onclick: () => post("selectModel", { provider, model: x.id }) },
          h("span", { class: "model-name" }, x.name || x.id, x.vision ? h("span", { class: "cap-badge", text: "Vision" }) : null),
          h("span", { class: "model-meta", text: x.id + (x.variable ? " · variable pricing: bills the model it routes to" : x.prompt !== undefined ? " · in " + perM(x.prompt) + " · out " + perM(x.completion) + "/M" : "") })));
    }));
  }
  function modelTab() {
    const m = state.meta, provider = selectedProvider(), openrouter = providerIsOpenRouter(provider);
    if (openrouter) askModels();
    const d = openrouter
      ? (models.data.provider && models.data.provider !== provider ? {} : models.data)
      : { provider, models: ((m.providers || {})[provider] || []).map((id) => ({ id, name: id })) };
    const providerSelect = h("select", { "aria-label": "Model provider" });
    for (const name of providerNames()) providerSelect.append(h("option", { value: name, text: name, selected: name === provider }));
    providerSelect.onchange = () => {
      models.provider = providerSelect.value;
      models.data = {};
      models.asked = "";
      routes.data = null;
      routes.asked = "";
      renderPanel();
    };
    const search = h("input", { type: "search", class: "search model-search", placeholder: "Search OpenRouter models…", "aria-label": "Search OpenRouter models", value: models.query,
      oninput: (e) => { models.query = e.target.value; clearTimeout(models.timer); models.timer = setTimeout(() => { models.asked = ""; askModels(); }, 250); } });
    const filters = h("div", { class: "segments", role: "group", "aria-label": "Model filter" }, [["all", "All"], ["free", "Free"], ["vision", "Vision"]].map(([k, label]) =>
      h("button", { text: label, "aria-pressed": String(models.filter === k), onclick: () => { models.filter = k; models.asked = ""; askModels(); renderPanel(); } })));
    return h("div", null,
      h("div", { class: "inline", style: "margin-bottom:8px" },
        h("div", { style: "min-width:130px" }, providerSelect),
        h("div", { class: "current", style: "flex:1;margin:0" }, m.model ? [h("strong", { text: shortModel(m.model) }), m.route ? " · " + m.route : "", h("span", { class: "cap-badge" + (m.vision ? "" : " muted"), text: m.vision ? "Vision" : "Text" })] : "No model")),
      openrouter && (d.favorites || []).length ? [h("div", { class: "section-title", text: "Favorites" }), modelList(d.favorites, provider)] : null,
      openrouter ? h("div", { class: "inline", style: "margin-top:8px" }, search, filters) : null,
      h("div", { class: "field-help", style: "margin:4px 0" }, (d.models || []).length + ((d.models || []).length === 1 ? " model" : " models")),
      h("div", { class: "model-scroll" }, modelList(d.models || [], provider)));
  }

  function inferenceTab() {
    const m = state.meta, openrouter = Boolean(m.openrouter);
    const REASONING_EFFORTS = [["", "Default"], ["none", "Off"], ["minimal", "Min"], ["low", "Low"], ["medium", "Med"], ["high", "High"], ["xhigh", "XHi"], ["max", "Max"]];
    const currentEffort = m.reasoningEffort || "";
    const setOR = (patch) => {
      if ("webSearch" in patch) state.meta.webSearch = patch.webSearch;
      if ("excludeReasoning" in patch) state.meta.excludeReasoning = patch.excludeReasoning;
      if ("verbosity" in patch) state.meta.verbosity = patch.verbosity;
      if ("clearTemperature" in patch) state.meta.temperature = null;
      if ("temperature" in patch) state.meta.temperature = patch.temperature;
      if ("providerSort" in patch) state.meta.providerSort = patch.providerSort;
      if ("providerZdr" in patch) state.meta.providerZdr = patch.providerZdr;
      if ("middleOut" in patch) state.meta.middleOut = patch.middleOut;
      renderPanel();
      renderInspector();
      post("setOpenRouterOpts", patch);
    };
    const tempInput = h("input", {
      type: "number", step: "0.1", min: "0", max: "2", placeholder: "default",
      value: typeof m.temperature === "number" ? String(m.temperature) : "",
      "aria-label": "Sampling temperature",
      disabled: state.busy,
      onchange: () => {
        const raw = tempInput.value.trim();
        if (!raw) setOR({ clearTemperature: true });
        else { const v = Number(raw); if (Number.isFinite(v)) setOR({ temperature: v }); }
      },
    });
    return h("div", null,
      h("div", { class: "section-title", style: "margin-top:0", text: "Thinking effort" }),
      h("div", { class: "segments wrap", role: "group", "aria-label": "Thinking effort" }, REASONING_EFFORTS.map(([k, label]) =>
        h("button", { text: label, "aria-pressed": String(currentEffort === k), disabled: state.busy, onclick: () => { state.meta.reasoningEffort = k; renderPanel(); renderInspector(); post("setReasoningEffort", { effort: k }); } }))),
      openrouter ? h("div", { class: "section" },
        h("div", { class: "section-title", text: "OpenRouter toggles" }),
        h("div", { class: "opt-grid" },
          h("button", { class: "btn" + (m.webSearch ? " primary" : ""), "aria-pressed": String(Boolean(m.webSearch)), disabled: state.busy, onclick: () => setOR({ webSearch: !m.webSearch }), text: m.webSearch ? "Web search: ON" : "Web search: OFF" }),
          h("button", { class: "btn" + (m.excludeReasoning ? " primary" : ""), "aria-pressed": String(Boolean(m.excludeReasoning)), disabled: state.busy, onclick: () => setOR({ excludeReasoning: !m.excludeReasoning }), text: m.excludeReasoning ? "Hide thoughts: ON" : "Hide thoughts: OFF" }),
          h("button", { class: "btn" + (m.providerZdr ? " primary" : ""), "aria-pressed": String(Boolean(m.providerZdr)), disabled: state.busy, onclick: () => setOR({ providerZdr: !m.providerZdr }), text: m.providerZdr ? "ZDR: ON" : "ZDR: OFF" }),
          h("button", { class: "btn" + (m.middleOut ? " primary" : ""), "aria-pressed": String(Boolean(m.middleOut)), disabled: state.busy, onclick: () => setOR({ middleOut: !m.middleOut }), text: m.middleOut ? "Middle-out: ON" : "Middle-out: OFF" })),
        h("div", { class: "opt-grid" },
          h("div", null,
            h("div", { class: "section-title", style: "margin-top:2px", text: "Verbosity" }),
            h("div", { class: "segments", role: "group", "aria-label": "Verbosity" }, [["", "Auto"], ["low", "Low"], ["medium", "Med"], ["high", "Hi"], ["max", "Max"]].map(([k, label]) =>
              h("button", { text: label, "aria-pressed": String((m.verbosity || "") === k), disabled: state.busy, onclick: () => setOR({ verbosity: k }) })))),
          h("div", null,
            h("div", { class: "section-title", style: "margin-top:2px", text: "Provider sort" }),
            h("div", { class: "segments", role: "group", "aria-label": "Provider sort" }, [["", "Auto"], ["price", "Price"], ["throughput", "Speed"], ["latency", "Fast"]].map(([k, label]) =>
              h("button", { text: label, "aria-pressed": String((m.providerSort || "") === k), disabled: state.busy, onclick: () => setOR({ providerSort: k }) }))))),
        h("label", { class: "field", style: "max-width:180px" }, h("span", { class: "field-label", text: "Temperature (0–2)" }), tempInput)) : null,
      openrouter ? routeSection(m.provider) : null);
  }
  function routeSection(provider) {
    const m = state.meta, s = h("div", { class: "section" }, h("div", { class: "section-title", text: "OpenRouter route" }));
    const r = routes.data;
    if (!r || r.model !== m.model) {
      if (routes.asked !== provider + "\u0000" + m.model) { routes.asked = provider + "\u0000" + m.model; post("loadEndpoints", { provider, model: m.model }); }
      s.append(h("div", { class: "field-help", text: "Loading OpenRouter routes…" }));
      return s;
    }
    const eps = [...(r.endpoints || [])].sort((a, b) => (b.eligible - a.eligible) || (a.cost_per_request - b.cost_per_request));
    const p = r.profile || {};
    s.append(h("div", { class: "field-help", text: "Cost per request for your usage: ~" + Math.round((p.input || 0) / 1000) + "K in, ~" + Math.round((p.output || 0) / 100) / 10 + "K out, " + Math.round((p.hit_rate || 0) * 100) + "% cache hits" }));
    // Nothing is chosen for you: until you pick a provider, this section says so
    // and the request goes wherever the config says.
    if (!m.routeChosen) s.append(h("div", { class: "field-help", text: "No provider picked yet for this model — it follows your config until you choose one." }));
    const row = (label, sub, active, disabled, route) => h("button", { class: "route-pick", disabled, "aria-pressed": String(active), onclick: () => post("selectRoute", { route }) },
      h("span", { class: "model-name", text: label }), h("span", { class: "model-meta", text: sub }));
    s.append(h("div", { class: "model-list" },
      eps.map((e) => row(e.tag, "$" + e.cost_per_request.toFixed(4) + "/request · in " + perM(e.prompt) + " · cache " + perM(e.cache_read) + " · out " + perM(e.completion) + "/M" + (e.uptime >= 0 ? " · up " + Math.round(e.uptime) + "%" : "") + (e.eligible ? "" : " · not usable"),
        m.routeChosen && m.route === e.tag, !e.eligible, e.tag))));
    return s;
  }

  // Models a role can use: the configured ones plus favourites and free models.
  function rolePool() {
    const m = state.meta, d = models.data, provider = m.provider || "openrouter";
    const extra = [...(d.favorites || []).map((x) => x.id), ...(d.free || []).map((x) => x.id)];
    return Object.assign({}, m.providers, { [provider]: [...new Set([...((m.providers || {})[provider] || []), ...extra])] });
  }
  function roleField(label, noneLabel, provider, model, type, help) {
    const select = h("select", { "aria-label": label });
    const fallbackProvider = provider || state.meta.provider || "";
    select.append(h("option", { value: "", text: noneLabel, selected: !model }));
    let found = !model;
    for (const [p, list] of Object.entries(rolePool())) {
      const group = h("optgroup", { label: p });
      for (const id of [...new Set(list || [])].sort()) {
        const selected = Boolean(model) && p === fallbackProvider && id === model;
        found = found || selected;
        group.append(h("option", { value: p + "\u0000" + id, text: id, selected }));
      }
      select.append(group);
    }
    if (!found) select.append(h("option", { value: fallbackProvider + "\u0000" + model, text: model, selected: true }));
    select.onchange = () => { const [p, id] = select.value ? select.value.split("\u0000") : ["", ""]; post(type, { provider: p, model: id }); };
    return h("label", { class: "field" }, h("span", { class: "field-label", text: label }), select, h("span", { class: "field-help", text: help }));
  }
  function stat(k, v, wide) { return h("div", { class: "stat" + (wide ? " wide" : "") }, h("span", { class: "k", text: k }), h("span", { class: "v", text: v, title: String(v) })); }

  // The context limit scale. Discrete, not continuous: the range runs from no
  // ceiling to one no model has, and a linear slider across that would put
  // every useful value in its first pixel.
  const LIMIT_SCALE = [0, 100000, 200000, 400000, 600000, 800000, 1000000, 1500000, 2000000, 4000000];
  const limitLabel = (tokens) => (tokens ? kTokens(tokens) : "Unlimited");
  function limitIndex(n) {
    if (!n) return 0;
    let best = 1, dist = Infinity;
    LIMIT_SCALE.forEach((v, i) => {
      if (!v) return;
      const d = Math.abs(v - n);
      if (d < dist) { dist = d; best = i; }
    });
    return best;
  }
  // Auto-compact trigger modes: human-readable cadence + live token threshold.
  const TRIGGER_MODES = [
    ["extreme", 20, "Aggressive", "Compacts often to keep context lean and cheap"],
    ["moderate", 32, "Balanced", "Default balance of memory retention and cost"],
    ["low", 48, "Relaxed", "Keeps more history before compacting"],
  ];
  function triggerLabel(m, share, name) {
    const limit = typeof m.contextLimit === "number" ? m.contextLimit : 1000000;
    return limit ? name + " · " + kTokens(Math.round((limit * share) / 1000)) : name;
  }

  function contextLimitRow(m) {
    const current = typeof m.contextLimit === "number" && m.contextLimit >= 0 ? m.contextLimit : 1000000;
    const readout = h("span", { class: "field-label", text: limitLabel(current) });
    const slider = h("input", {
      type: "range", min: "0", max: String(LIMIT_SCALE.length - 1), step: "1",
      value: String(limitIndex(current)), "aria-label": "Context limit", style: "flex:1", disabled: state.busy,
    });
    slider.oninput = () => { readout.textContent = limitLabel(LIMIT_SCALE[Number(slider.value)]); };
    slider.onchange = () => {
      readout.textContent = limitLabel(LIMIT_SCALE[Number(slider.value)]);
      post("setContextLimit", { tokens: LIMIT_SCALE[Number(slider.value)] });
    };
    return h("div", { class: "inline" }, slider, readout);
  }

  function contextTab() {
    askModels();
    const m = state.meta, u = m.usage || {};
    const hit = u.prompt ? Math.round(((u.cached || 0) / u.prompt) * 100) : 0;
    const unlimited = typeof m.contextLimit === "number" && m.contextLimit === 0;
    return h("div", null,
      h("div", { class: "stats" },
        stat("Context now", kTokens(u.lastPrompt || 0)), stat("Auto-compact at", unlimited ? "Off" : kTokens(m.checkpointTokens || 0)),
        stat("Checkpoints", String(m.checkpoints || 0)), stat("Cache hits", hit + "%"),
        stat("Explorer tokens", kTokens(u.explorer || 0)), stat("Session cost", money(u.cost || 0))),
      h("div", { class: "section-title", text: "Context limit" }),
      contextLimitRow(m),
      h("div", { class: "field-help", text: "Max estimated tokens per request. Past it, old tool results are cleared and finished runs folded. Unlimited disables the cap." }),
      h("div", { class: "section-title", text: "Auto-compact frequency" }),
      h("div", { class: "segments", role: "group", "aria-label": "Auto-compact frequency" }, TRIGGER_MODES.map(([mode, share, name, desc]) =>
        h("button", {
          text: triggerLabel(m, share, name),
          title: unlimited ? "Set a Context limit above to enable auto-compaction" : desc,
          "aria-pressed": String(!unlimited && mode === (m.pruneMode || "moderate")),
          disabled: state.busy || unlimited,
          onclick: () => post("setPruneMode", { mode }),
        }))),
      h("div", {
        class: "field-help",
        text: unlimited
          ? "Auto-compaction is off while Context limit is Unlimited. Pick a Context limit above to enable."
          : "Compacts old tool outputs once context hits the selected threshold. Dropped results stay recallable.",
      }),
      h("div", { class: "section-title", text: "Models" }),
      roleField("Checkpoint model", "Main model (default)", m.prunerProvider, m.pruner, "selectPruner", "Decides which older tool results stay in context. The main model is the default and usually the cheapest: its prompt is already cached."),
      roleField("Explorer (read-only)", "Off", m.explorerProvider, m.explorer, "selectExplorer", "A cheaper model the agent can ask where things are. It only reads and searches; every quote it reports is checked against the files."),
      m.explorer && (m.explorerModels || []).length ? h("div", { class: "field-help", text: "If it fails, then in turn: " + m.explorerModels.join(", ") + " (explorer.models in the config)." }) : null);
  }
  function sessionTab() {
    const m = state.meta, u = m.usage || {}, edits = m.edits || [];
    const last = edits[edits.length - 1];
    return h("div", null,
      h("div", { class: "stats" },
        stat("Title", m.sessionTitle || "", true), stat("Turns", String(m.turn || 0)), stat("Messages", String(m.messageCount || 0)),
        stat("Undo stack", String(edits.length)), stat("Tokens", kTokens(u.prompt || 0) + " in · " + kTokens(u.completion || 0) + " out"),
        stat("Requests", String(u.requests || 0)), stat("Cost", money(u.cost || 0)),
        stat("Next undo", last ? shortPath(last.Path || last.path) : "nothing to undo", true), stat("Session file", m.sessionPath || "", true)),
      h("div", { class: "actions" },
        h("button", { class: "btn", text: m.undoing ? "Undoing…" : "Undo last edit", disabled: state.busy || m.undoing || !edits.length, title: undoTarget(), onclick: () => post("undo") }),
        h("button", { class: "btn", text: "Past conversations", onclick: () => openPanel("history") }),
        h("button", { class: "btn", text: "Open session JSON", onclick: () => post("openSession") }),
        h("button", { class: "btn", text: "Open trace", onclick: () => post("openTrace") }),
        h("button", { class: "btn", text: "Open event log", onclick: () => post("openEventLog") }),
        h("button", { class: "btn danger", text: "Reset session", disabled: state.busy || m.undoing, onclick: () => post("resetSession") })));
  }
  function workspaceTab() {
    const m = state.meta;
    const apply = () => { if (!state.busy) post("changeCwd", { path: input.value }); };
    const input = h("input", { value: m.cwd || "", "aria-label": "Working directory path", onkeydown: (e) => { if (e.key === "Enter") { e.preventDefault(); apply(); } } });
    const streamSelect = h("select", {
      "aria-label": "Token streaming rate",
      onchange: () => {
        ui.streamCadence = streamSelect.value;
        persist();
        post("setStreamCadence", { mode: ui.streamCadence, ms: cadenceMs(ui.streamCadence) });
      },
    }, STREAM_CADENCES.map((opt) => h("option", { value: opt.id, text: opt.label, selected: ui.streamCadence === opt.id })));
    const brotherSite = m.mentorSite || "chatgpt";
    return h("div", null,
      h("label", { class: "field" }, h("span", { class: "field-label", text: "Working directory" }),
        h("div", { class: "inline" }, input, h("button", { class: "btn primary", text: "Apply", disabled: state.busy, onclick: apply }))),
      h("label", { class: "field" },
        h("span", { class: "field-label", text: "Token streaming" }),
        streamSelect,
        h("span", { class: "field-help", text: "Regulates how often streaming tokens repaint the UI to avoid lag." })),
      h("div", { class: "section-title", text: "Brother & Frontier Council" }),
      h("div", { class: "segments", role: "group", "aria-label": "Brother LLM" }, [["chatgpt", "ChatGPT"], ["claude", "Claude"], ["gemini", "Gemini"]].map(([k, label]) =>
        h("button", {
          text: label,
          "aria-pressed": String(Boolean(m.mentor) && brotherSite === k),
          disabled: state.busy || m.mentorAvailable === false,
          onclick: () => { state.meta.mentor = true; state.meta.mentorSite = k; renderPanel(); renderInspector(); post("setMentor", { on: true, provider: k }); },
        }))),
      h("div", { class: "actions" },
        h("button", { class: "btn" + (m.mentor ? " primary" : ""), disabled: state.busy || m.mentorAvailable === false, onclick: () => post("setMentor", { on: !m.mentor }), text: m.mentor ? "Brother / Council: ON" : "Brother / Council: OFF" }),
        h("button", { class: "btn" + (m.maximizer ? " primary" : ""), disabled: state.busy || m.mentorAvailable === false, onclick: () => post("setMentor", { on: true, maximizer: !m.maximizer }), text: m.maximizer ? "Strict Always-Check: ON" : "Strict Always-Check: OFF" }),
        h("button", { class: "btn", disabled: m.mentorAvailable === false, onclick: () => post("openMentorLogin"), text: m.chromeExtensionConnected ? "Council tabs" : "Connect Ext" })),
      h("div", { class: "section-title", text: "Browser & Environment" }),
      h("div", { class: "actions" },
        h("button", { class: "btn" + (m.browser ? " primary" : ""), disabled: state.busy || m.browserAvailable === false, onclick: () => post("setBrowser", { on: !m.browser }), text: m.browser ? "Chrome Tab Groups: ON" : "Chrome Tab Groups: OFF" }),
        !m.chromeExtensionConnected ? h("button", { class: "btn", onclick: () => post("setupChromeExtension"), text: "Connect Chrome Ext" }) : null),
      h("div", { class: "section-title", text: "Runtime" }),
      h("div", { class: "actions" },
        h("button", { class: "btn", text: "Open configuration", onclick: () => post("openConfig") }),
        h("button", { class: "btn", text: "Open Axon TUI", onclick: () => post("openTerminal") }),
        h("button", { class: "btn", text: "Restart runtime", disabled: state.busy, onclick: () => post("restart") }),
        h("button", { class: "btn danger", text: "Stop runtime", onclick: () => post("stopRuntime") })));
  }
  function helpTab() {
    const keys = [["Enter", "Send"], ["Shift+Enter", "New line"], ["Esc", "Stop the current turn, or close a panel"], ["/", "Commands"], ["Alt+1 / 2 / 3", "Conversation / Activity / Context"], ["Ctrl+Enter", "Send"]];
    return h("div", null,
      h("div", { class: "section-title", text: "Commands" }),
      h("div", { class: "keys" }, COMMANDS.map(([c, d]) => [h("code", { text: c }), h("span", { text: d })])),
      h("div", { class: "section-title", text: "Keys" }),
      h("div", { class: "keys" }, keys.map(([k, d]) => [h("kbd", { text: k }), h("span", { text: d })])));
  }

  // ---------------------------------------------------------------------------
  // Activity: the runtime event ledger
  // ---------------------------------------------------------------------------

  const EVENT_LABELS = { runtime_ready: "Runtime connected", session_start: "Session started", session_end: "Session ended", user_input: "Message submitted", turn_start: "Turn started", api_call: "Model request", token: "Response stream", reasoning: "Reasoning stream", assistant_end: "Response completed", tool_arg_delta: "Tool input stream", tool_call: "Tool started", tool_result: "Tool completed", tool_error: "Tool failed", usage: "Token usage", turn_end: "Turn ended", prune_start: "Checkpoint started", prune_end: "Context reduced", info: "Runtime notice", error: "Runtime error", turn_complete: "Turn complete", turn_cancelled: "Turn stopped", turn_failed: "Turn failed" };
  const groupOf = (e) => /error|failed/.test(e.kind) ? "errors" : /^tool_/.test(e.kind) ? "tools" : /prune/.test(e.kind) ? "context" : /token|reasoning|assistant|api_call|usage/.test(e.kind) ? "model" : "session";
  const activityParts = (() => {
    const search = h("input", { type: "search", class: "search", placeholder: "Search activity", "aria-label": "Search runtime events", oninput: (e) => { ui.eventQuery = e.target.value.toLowerCase(); renderActivity(); } });
    const filters = h("div", { class: "filters", role: "group", "aria-label": "Filter runtime events" }, [["all", "All"], ["tools", "Tools"], ["model", "Model"], ["context", "Context"], ["session", "Session"], ["errors", "Errors"]].map(([k, label]) =>
      h("button", { class: "filter", text: label, "data-filter": k, "aria-pressed": String(k === ui.eventFilter), onclick: () => { ui.eventFilter = k; renderActivity(); } })));
    const note = h("div", { class: "activity-note" });
    const list = h("ol", { class: "event-list", "aria-label": "Runtime activity, oldest first" });
    list.addEventListener("toggle", (e) => { const k = e.target && e.target.dataset && e.target.dataset.key; if (k) disclosure.set(k, e.target.open); }, true);
    els.activity.append(h("div", { class: "activity-tools" }, h("button", { class: "btn", text: "← Chat", onclick: () => setView("chat") }), search, h("button", { class: "btn", text: "Open log", onclick: () => post("openEventLog") })), filters, note, list);
    return { search, filters, note, list };
  })();
  let activityFrame = 0;
  function renderActivity() {
    if (activityFrame) return;
    activityFrame = requestAnimationFrame(() => {
      activityFrame = 0;
      for (const b of activityParts.filters.children) b.setAttribute("aria-pressed", String(b.dataset.filter === ui.eventFilter));
      const all = state.events || [];
      const rows = all.filter((e) => (ui.eventFilter === "all" || groupOf(e) === ui.eventFilter) && (!ui.eventQuery || JSON.stringify(e).toLowerCase().includes(ui.eventQuery)));
      const scroll = els.activity.scrollTop;
      activityParts.list.replaceChildren(...(rows.length ? rows.map((e) => {
        const d = details("event:" + e.id, "event", false);
        d.dataset.error = String(/error|failed/.test(e.kind || ""));
        const t = new Date(e.time);
        d.append(h("summary", null,
          h("span", { class: "dot", "aria-hidden": "true", text: "●" }),
          h("span", { class: "event-name", text: EVENT_LABELS[e.kind] || String(e.kind || "Unknown event").replace(/_/g, " ") }),
          h("span", { class: "event-desc", text: [e.tool && (e.tool.Name || e.tool.name), e.text || e.error, e.chunks > 1 ? e.chunks + " chunks" : ""].filter(Boolean).join(" · ").slice(0, 180) }),
          h("time", { class: "event-time", text: Number.isNaN(t.getTime()) ? "" : t.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }) })),
          h("pre", { tabIndex: 0, "aria-label": "Event payload", text: formatJSON(e) }),
          h("button", { class: "btn", text: "Copy event", onclick: (ev) => {
            const btn = ev.currentTarget;
            clearTimeout(btn._reset);
            copyText(formatJSON(e)).then(
              () => { btn.textContent = "Copied"; announce("Event copied"); },
              () => { btn.textContent = "Copy failed"; announce("Could not copy event"); }
            ).then(() => { btn._reset = setTimeout(() => { btn.textContent = "Copy event"; }, 1200); });
          } }));
        return h("li", null, d);
      }) : [h("li", { class: "empty-note", text: all.length ? "No events match these filters." : "Runtime activity appears here when you start a conversation." })]));
      activityParts.note.textContent = state.journalError ? "Journal unavailable: " + state.journalError : rows.length + " entries · streaming chunks grouped · full payloads in Open log";
      els.activity.scrollTop = scroll;
    });
  }

  // ---------------------------------------------------------------------------
  // Context: what the model will receive next, and why each block looks so
  // ---------------------------------------------------------------------------

  // What the model receives. Each finished thing is said once: folded
  // requests keep only the words, one history note says what the work did,
  // and what was taken out is one index in the closing state block.
  const CTX_STATES = [
    ["full", "Full", "Sent as recorded"],
    ["trimmed", "Trimmed", "A checkpoint kept only some lines"],
    ["folded", "Folded", "A finished request, or its final answer"],
    ["history", "History", "The one note on what finished work did"],
    ["system", "System", "The system prompt, or a runtime message in the log"],
    ["state", "State", "The goal and the index of what is out of context"],
  ];
  // What the model does not receive, but sees listed in the index.
  const OUT_STATES = { dropped: ["Dropped", "Taken out by a checkpoint or the governor"], stale: ["Stale", "A newer copy or a later edit made it redundant"] };
  function loadContext() {
    ctx.loading = true;
    post("loadContext");
    renderContext();
  }
  function firstText(text) {
    for (const line of String(text || "").split("\n")) {
      const t = line.trim();
      if (t && !/^\[#m\d+\]$/.test(t)) return t;
    }
    return "";
  }
  function renderContext() {
    const d = ctx.data;
    const head = h("div", { class: "activity-tools" },
      h("button", { class: "btn", text: "← Chat", onclick: () => setView("chat") }),
      h("strong", { class: "ctx-title", text: d ? "Next request ~" + kTokens(d.tokens) + " tokens" : "Next request" }),
      h("span", { class: "spacer" }),
      h("button", { class: "btn", text: ctx.loading ? "Loading…" : "Refresh", disabled: ctx.loading || state.busy, onclick: loadContext }));
    const parts = [head];
    if (state.busy || ctx.busy) parts.push(h("div", { class: "activity-note", text: "The context is shown between turns; it refreshes when this turn ends." }));
    if (!d) {
      if (!state.busy && !ctx.loading) parts.push(h("div", { class: "empty-note", text: "Open this view to see what the model receives." }));
      els.context.replaceChildren(...parts);
      return;
    }
    const sums = {};
    const counts = {};
    for (const b of d.blocks || []) {
      sums[b.state] = (sums[b.state] || 0) + (b.tokens || 0);
      counts[b.state] = (counts[b.state] || 0) + 1;
    }
    const total = Math.max(1, d.tokens || 0);
    const segments = [["tools", d.tools || 0], ...CTX_STATES.map(([k]) => [k, sums[k] || 0])].filter(([, n]) => n > 0);
    parts.push(h("div", { class: "ctx-bar", "aria-hidden": "true" }, segments.map(([k, n]) => h("span", { class: "seg seg-" + k, style: "width:" + Math.max(0.5, (n / total) * 100) + "%", title: k + " " + kTokens(n) }))));
    parts.push(h("div", { class: "ctx-legend" },
      h("span", { class: "legend" }, h("i", { class: "seg-tools", "aria-hidden": "true" }), "Tool definitions " + kTokens(d.tools || 0)),
      CTX_STATES.filter(([k]) => counts[k]).map(([k, label]) => h("span", { class: "legend" }, h("i", { class: "seg-" + k, "aria-hidden": "true" }), label + " " + counts[k] + " · " + kTokens(sums[k] || 0)))));
    parts.push(h("div", { class: "activity-note", text: "Checkpoint at " + kTokens(d.trigger) + " · hard limit " + kTokens(d.limit) + " · " + (d.blocks || []).length + " blocks" }));

    const cps = d.checkpoints || [];
    const cpBox = details("ctx:checkpoints", "ctx-checkpoints", false);
    cpBox.append(h("summary", { text: "Checkpoints · " + cps.length }));
    if (!cps.length) cpBox.append(h("div", { class: "empty-note", text: "No checkpoint yet in this session." }));
    cps.slice().reverse().forEach((c, i) => cpBox.append(h("div", { class: "ctx-cp" },
      h("strong", { text: "#" + (cps.length - i) + " " + (c.forced ? "forced" : "by the agent") }),
      " · " + kTokens(c.before) + " → " + kTokens(c.after) + " · at " + c.at,
      h("div", { class: "row-sub", text: [
        (c.kept || []).length ? "kept " + c.kept.join(", ") : "",
        (c.trimmed || []).length ? "trimmed " + c.trimmed.join(", ") : "",
        (c.dropped || []).length ? "dropped " + c.dropped.join(", ") : ""].filter(Boolean).join(" · ") || "nothing changed" }))));
    parts.push(cpBox);

    const search = h("input", { type: "search", class: "search", placeholder: "Search context", "aria-label": "Search context blocks", value: ctx.query,
      oninput: (e) => { ctx.query = e.target.value.toLowerCase(); renderContextList(); } });
    const filters = h("div", { class: "filters", role: "group", "aria-label": "Filter context blocks" }, [["all", "All"], ...CTX_STATES.filter(([k]) => counts[k]).map(([k, label]) => [k, label])].map(([k, label]) =>
      h("button", { class: "filter", text: label, "data-filter": k, "aria-pressed": String(ctx.filter === k), onclick: () => { ctx.filter = k; renderContext(); } })));
    parts.push(h("div", { class: "activity-tools" }, search), filters);
    els.contextList = h("ol", { class: "event-list ctx-list", "aria-label": "Context blocks, in the order the model reads them" });
    parts.push(els.contextList);

    const outside = d.outside || [];
    const outBox = details("ctx:outside", "ctx-checkpoints", false);
    outBox.append(h("summary", { text: "Out of context · " + outside.length + (outside.length ? " · " + kTokens(outside.reduce((n, b) => n + (b.tokens || 0), 0)) + " saved" : "") }));
    if (!outside.length) outBox.append(h("div", { class: "empty-note", text: "Nothing is out of context." }));
    outBox.append(h("ol", { class: "event-list", "aria-label": "Results out of context" }, outside.map((b) => {
      const box = details("ctx:out:" + b.id, "event ctx-block", false);
      const label = OUT_STATES[b.state] || [b.state, ""];
      box.append(h("summary", { "aria-label": b.id + " " + label[0] + " " + (b.tool || "") + " " + b.tokens + " tokens" },
        h("span", { class: "badge badge-" + b.state, text: label[0], title: label[1] }),
        h("span", { class: "event-desc", text: b.note }),
        h("span", { class: "event-time", text: kTokens(b.tokens) })));
      box.append(h("div", { class: "row-sub ctx-why", text: (b.state === "dropped" ? "Taken out by " + (b.reason || "the runtime") : "Stale") + ". The model sees only its index line above; recall " + b.id + " returns this original:" }),
        h("pre", { tabIndex: 0, "aria-label": "Original text of " + b.id, text: b.text }));
      return h("li", null, box);
    })));
    parts.push(outBox);
    const scroll = els.context.scrollTop;
    els.context.replaceChildren(...parts);
    renderContextList();
    els.context.scrollTop = scroll;
  }
  function renderContextList() {
    const d = ctx.data;
    if (!d || !els.contextList) return;
    const labels = Object.fromEntries(CTX_STATES.map(([k, label, help]) => [k, [label, help]]));
    const rows = (d.blocks || []).filter((b) => (ctx.filter === "all" || b.state === ctx.filter) && (!ctx.query || (b.text + " " + (b.note || "") + " " + (b.id || "") + " " + (b.tool || "")).toLowerCase().includes(ctx.query)));
    els.contextList.replaceChildren(...(rows.length ? rows.map((b, i) => {
      const key = "ctx:" + (b.id || b.state + ":" + i);
      const box = details(key, "event ctx-block", false);
      const who = b.role + (b.tool ? " · " + b.tool : "");
      box.append(h("summary", { "aria-label": (b.id || b.role) + " " + (labels[b.state] || [b.state])[0] + " " + who + " " + b.tokens + " tokens" },
        h("span", { class: "badge badge-" + b.state, text: labels[b.state] ? labels[b.state][0] : b.state, title: labels[b.state] ? labels[b.state][1] : "" }),
        h("span", { class: "event-name", text: b.id || "—" }),
        h("span", { class: "event-desc", text: who + " · " + firstText(b.text) }),
        h("span", { class: "event-time", text: kTokens(b.tokens) })));
      box.append(h("pre", { tabIndex: 0, "aria-label": "Text sent for " + (b.id || b.role), text: b.text }));
      return h("li", null, box);
    }) : [h("li", { class: "empty-note", text: "No blocks match." })]));
  }

  // ---------------------------------------------------------------------------
  // Top-level render and messages from the host
  // ---------------------------------------------------------------------------

  function setView(view) {
    ui.view = view;
    persist();
    if (view === "context") loadContext();
    render();
    if (view === "activity") activityParts.search.focus();
    else if (view === "context") els.context.focus();
    else els.prompt.focus();
  }
  function newChat() {
    // A new chat never stops a running turn: the extension opens it in the
    // idle chat, so this view keeps its turn and its draft untouched.
    if (state.busy) { post("newChat"); return; }
    ui.view = "chat";
    els.prompt.value = "";
    pendingAttachments = [];
    forceBottom = true;
    post("newChat");
    onPromptInput();
    render();
    els.prompt.focus();
  }

  function renderInspector() {
    const m = state.meta, u = m.usage || {}, d = ctx.data;
    const isOpen = ui.inspector === "open";
    els.inspector.classList.toggle("force-open", isOpen);
    els.inspector.classList.toggle("force-closed", !isOpen);
    els.inspectorButton.setAttribute("aria-pressed", String(isOpen));
    const hasActiveTool = isOpen || ui.view !== "chat" || Boolean(m.browser);
    els.moreButton.classList.toggle("has-active", hasActiveTool);
    if (!isOpen) return;

    // Focused, minimal right sidebar: only high-signal controls + compact context & cost.
    const envRows = h("div", { class: "ins-section" },
      h("div", { class: "ins-head" },
        h("span", { text: "Controls" }),
        h("button", { class: "ins-link", text: "All ▸", "aria-label": "Inspector: open all controls", onclick: () => openPanel("settings", "inference") })),
      h("button", { class: "ins-env-btn", "aria-label": "Inspector: choose model", onclick: () => openPanel("settings", "model") },
        icon("cpu"),
        h("span", { class: "ins-env-strong", text: shortModel(m.model) || "No model" }),
        h("span", { class: "ins-env-dim", text: " · " + (m.route ? m.route : m.provider || "default") })),
      (() => {
        const currentEffort = m.reasoningEffort || "";
        const sel = h("select", {
          class: "ins-select",
          "aria-label": "Inspector: thinking effort",
          disabled: state.busy,
          title: "OpenRouter reasoning.effort for thinking models",
          onchange: (e) => {
            const v = e.target.value;
            state.meta.reasoningEffort = v;
            post("setReasoningEffort", { effort: v });
          },
        }, [["", "Default"], ["none", "Off"], ["minimal", "Min"], ["low", "Low"], ["medium", "Med"], ["high", "High"], ["xhigh", "XHi"], ["max", "Max"]].map(([k, label]) =>
          h("option", { value: k, text: label, selected: currentEffort === k })));
        sel.value = currentEffort;
        return h("div", { class: "ins-env-row ins-switch-row" },
          icon("spark"),
          h("span", { class: "ins-env-text", text: "Thinking" }),
          sel);
      })(),
      m.openrouter ? h("div", { class: "ins-env-row ins-switch-row" },
        icon("globe"),
        h("span", { class: "ins-env-text", text: "Web search" }),
        h("button", {
          class: "ins-switch" + (m.webSearch ? " on" : ""),
          role: "switch",
          "aria-checked": String(Boolean(m.webSearch)),
          "aria-label": "Inspector: toggle OpenRouter web search",
          disabled: state.busy,
          title: "Enable OpenRouter live web search (:online plugin)",
          onclick: () => {
            const next = !m.webSearch;
            state.meta.webSearch = next;
            renderInspector();
            post("setOpenRouterOpts", { webSearch: next });
          },
        }, h("span", { class: "ins-knob" }))) : null,
      (() => {
        const brotherVal = m.mentor ? (m.mentorSite || "chatgpt") : "off";
        const sel = h("select", {
          class: "ins-select",
          "aria-label": "Inspector: brother LLM",
          disabled: state.busy || m.mentorAvailable === false,
          title: "Choose which frontier LLM acts as Axon's Brother (or Off)",
          onchange: (e) => {
            const v = e.target.value;
            if (v === "off") {
              state.meta.mentor = false;
              post("setMentor", { on: false });
            } else {
              state.meta.mentor = true;
              state.meta.mentorSite = v;
              post("setMentor", { on: true, provider: v });
            }
          },
        }, [["off", "Off"], ["chatgpt", "ChatGPT"], ["claude", "Claude"], ["gemini", "Gemini"]].map(([k, label]) =>
          h("option", { value: k, text: label, selected: brotherVal === k })));
        sel.value = brotherVal;
        return h("div", { class: "ins-env-row ins-switch-row" },
          icon("layers"),
          h("span", { class: "ins-env-text", text: "Brother" }),
          sel);
      })(),
      h("div", { class: "ins-env-row ins-switch-row" },
        icon("bolt"),
        h("span", { class: "ins-env-text", text: "Agile" }),
        h("button", {
          class: "ins-switch" + (m.agile ? " on" : ""),
          role: "switch",
          "aria-checked": String(Boolean(m.agile)),
          "aria-label": "Inspector: toggle agile mode",
          disabled: state.busy,
          title: "Fast actions, short structured thinking. Same as /agile.",
          onclick: () => post("toggleAgile"),
        }, h("span", { class: "ins-knob" }))),
      m.envOffer ? h("div", { class: "ins-env-row", title: "Lets " + m.envOffer.names.join(", ") + " run commands on this machine, in " + m.envOffer.folder },
        icon("desktop"), h("span", { class: "ins-env-dim", text: "axon env on " + m.envOffer.names.join(", ") }),
        h("button", { class: "ins-link", text: "Install", "aria-label": "Inspector: install axon env on this machine", onclick: () => post("envInstall") }),
        h("button", { class: "ins-link", text: "No", "aria-label": "Inspector: never offer axon env here", onclick: () => post("envDecline") })) : null);

    // Compact context gauge (full block breakdown lives in Context view & Controls -> Context)
    const ceiling = (d && d.limit) || (typeof m.contextLimit === "number" && m.contextLimit > 0 ? m.contextLimit : 0) || (d && d.trigger) || m.checkpointTokens || 200000;
    const used = d ? (d.tokens || 0) : (u.lastPrompt || 0);
    const pctUsed = ceiling ? Math.min(100, Math.round((used / ceiling) * 100)) : 0;
    const cachedIn = Math.min(used, u.cached || 0);
    const uncached = Math.max(0, used - cachedIn);
    const barSegs = [
      ["ins-c-blue", "Active", uncached],
      ["ins-c-teal", "Cached", cachedIn],
    ].filter(([, , v]) => v > 0).map(([cls, label, v]) =>
      h("span", { class: "ins-seg " + cls, style: "width:" + Math.min(100, Math.max(1.2, (v / Math.max(1, ceiling)) * 100)) + "%", title: label + ": " + kTokens(v) }));

    const ctxSection = h("div", { class: "ins-section" },
      h("div", { class: "ins-head" },
        h("span", { text: "Context" }),
        h("button", { class: "ins-link", text: ctx.loading ? "…" : "Blocks ▸", "aria-label": "Inspector: sync context blocks",
          disabled: ctx.loading || state.busy, onclick: () => (d ? setView(ui.view === "context" ? "chat" : "context") : loadContext()) })),
      h("div", { class: "ins-ctx-top" },
        h("strong", { text: pctUsed + "% used" }),
        h("span", { class: "ins-ctx-cap", text: kTokens(used) + " / " + kTokens(ceiling) })),
      h("div", { class: "ins-bar", "aria-hidden": "true" }, barSegs));

    // Compact cost & edits summary (turns/requests/checkpoints live in Controls -> Session)
    const hit = u.prompt && u.cached ? Math.round((u.cached / u.prompt) * 100) : 0;
    const edits = m.edits || [];
    const metaRow = (k, v, strong) => h("div", { class: "ins-stat-row" },
      h("span", { class: "ins-k", text: k }),
      h("span", { class: strong ? "ins-v ins-v-strong" : "ins-v", text: v }));

    const costSection = h("div", { class: "ins-section" },
      h("div", { class: "ins-head" },
        h("span", { text: "Session" }),
        edits.length ? h("button", { class: "ins-link", text: "Undo (" + edits.length + ")", disabled: state.busy || Boolean(m.undoing), "aria-label": "Inspector: undo last edit", onclick: () => post("undo") })
          : h("button", { class: "ins-link", text: "Details ▸", "aria-label": "Inspector: session details", onclick: () => openPanel("settings", "session") })),
      h("div", { class: "ins-list" },
        metaRow("Cost", money(u.cost || 0), true),
        metaRow("Tokens", kTokens(u.prompt || 0) + " in · " + kTokens(u.completion || 0) + " out"),
        hit > 0 ? metaRow("Cache", hit + "% hit") : null));

    els.inspector.replaceChildren(envRows, ctxSection, costSection);
  }

  let renderFrame = 0, renderTimer = 0;
  function render() {
    if (renderFrame) return;
    const paint = () => {
      if (!renderFrame) return;
      renderFrame = 0;
      if (renderTimer) { clearTimeout(renderTimer); renderTimer = 0; }
      lastStreamPaint = Date.now();
      try { renderNow(); } catch (e) { report(e); }
    };
    const gap = state.busy && !forceBottom ? cadenceMs(ui.streamCadence) : 0;
    const wait = gap ? Math.max(0, gap - (Date.now() - lastStreamPaint)) : 0;
    if (wait > 0) {
      renderFrame = 1;
      renderTimer = setTimeout(paint, wait);
      return;
    }
    renderFrame = requestAnimationFrame(paint) || 1;
    renderTimer = setTimeout(paint, 100);
  }
  function renderNow() {
    const m = state.meta;
    const busy = state.busy || Boolean(m.undoing);
    if (busy && !ui.busySince) ui.busySince = Date.now();
    if (!busy) ui.busySince = 0;
    els.titleText.textContent = m.sessionTitle || "Axon";
    els.version.textContent = m.axonVersion ? "axon " + m.axonVersion : "";
    els.version.classList.toggle("hidden", !m.axonVersion);
    els.stateDot.className = "state-dot" + (m.error ? " error" : busy ? " busy" : "");
    // New chat stays clickable while a turn runs: it opens in the idle chat.
    els.newButton.disabled = false;
    els.browserButton.disabled = state.busy || m.browserAvailable === false;
    els.browserButton.setAttribute("aria-pressed", String(Boolean(m.browser)));
    els.browserButton.title = m.browser ? "Isolated Chrome browser: ON (click to turn off)" : "Isolated Chrome browser: OFF (click to turn on)";
    els.activityButton.setAttribute("aria-pressed", String(ui.view === "activity"));
    els.contextButton.setAttribute("aria-pressed", String(ui.view === "context"));
    els.activityButton.setAttribute("aria-label", "Activity" + ((state.events || []).length ? " · " + state.events.length + " events" : ""));
    els.bannerText.textContent = m.error || "";
    els.banner.classList.toggle("hidden", !m.error);
    els.banner.querySelector("button").disabled = state.busy;
    renderUpdateBar();
    const chat = ui.view === "chat";
    els.thread.classList.toggle("hidden", !chat);
    els.activity.classList.toggle("hidden", ui.view !== "activity");
    els.context.classList.toggle("hidden", ui.view !== "context");
    els.composerWrap.classList.toggle("hidden", !chat);
    renderDirection(); renderGoal(); renderPlan(); renderStatusLine(); renderComposer(); renderMenu(); renderInspector();
    if (chat) paintThread(); else if (ui.view === "activity") renderActivity(); else renderContext();
    if (ui.panel) renderPanel();
    announce(m.error ? "Unavailable" : m.undoing ? "Undoing edit" : state.busy ? (m.status || "Working") : (m.status || "Ready"));
  }

  const SECTIONS = { model: "model", setup: "model", inference: "inference", route: "inference", pruner: "context", explorer: "context", context: "context", session: "session", workspace: "workspace", commands: "help", help: "help" };
  let hydrated = false;
  function report(e) { try { post("webviewError", { message: String((e && (e.stack || e.message)) || e).slice(0, 2000) }); } catch {} }
  window.addEventListener("error", (e) => report(e.error || e.message));
  window.addEventListener("unhandledrejection", (e) => report(e.reason));
  window.addEventListener("message", ({ data: msg }) => {
    if (!msg || typeof msg !== "object") return;
    switch (msg.type) {
      case "hydrate": {
        hydrated = true;
        const next = Object.assign({ messages: [], busy: false, meta: {}, events: [] }, msg.state || {});
        next.meta = next.meta || {};
        const deduped = withoutDuplicates(next.messages);
        // Ignore a stale poll snapshot that raced ahead of our optimistic send.
        if (optimisticUntil > Date.now() && !next.busy && deduped.length < optimisticCount && next.meta.sessionPath === state.meta.sessionPath) {
          break;
        }
        if (deduped.length >= optimisticCount || next.busy) optimisticUntil = 0;
        if (next.meta.sessionPath !== state.meta.sessionPath || next.meta.cwd !== state.meta.cwd) {
          nodes.clear();
          disclosure.clear();
          expandedSteps.clear();
          clearPictures();
          ctx.data = null;
          ctx.loading = false;
          lastGoalKey = "";
          lastDirKey = "";
          lastPlanKey = "";
          forceBottom = true;
          optimisticUntil = 0;
        }
        state = Object.assign(next, { messages: deduped });
        render();
        break;
      }
      case "switchContext": {
        const s = (msg.savedState && typeof msg.savedState === "object") ? msg.savedState : {};
        els.prompt.value = s.draft || "";
        pendingAttachments = Array.isArray(s.attachments) ? s.attachments : [];
        ui.view = ["activity", "context"].includes(s.view) ? s.view : "chat";
        if (ui.panel) closePanel();
        closeMore();
        autoGrow();
        renderComposer();
        break;
      }
      case "message":
        if (msg.message && msg.message.role) {
          const optPrefix = msg.message.role === "user" ? "opt-user-" : "opt-asst-";
          state.messages = state.messages.filter((x) => !x || !String(x.id || "").startsWith(optPrefix));
        }
        optimisticUntil = 0;
        upsertMessage(msg.message);
        renderThread(msg.message && msg.message.role === "user");
        break;
      case "assistantDelta": {
        const m = state.messages.find((x) => x.id === msg.id);
        if (m) { m.content = (m.content || "") + msg.text; signatures.delete(m); renderThread(); }
        break;
      }
      case "image": pictureLoaded(msg.key, msg.preview); break;
      case "copyResult": {
        const pending = pendingCopies.get(msg.id);
        if (!pending) break;
        pendingCopies.delete(msg.id);
        if (msg.ok) pending.resolve(); else pending.reject(new Error(msg.error || "copy failed"));
        break;
      }
      case "messageUpdate": {
        const i = state.messages.findIndex((x) => x.id === msg.message.id);
        if (i >= 0) state.messages[i] = msg.message; else state.messages.push(msg.message);
        renderThread();
        break;
      }
      case "sessionHistory":
        if (msg.meta) { state.meta = msg.meta; state.busy = Boolean(msg.busy); }
        state.messages = withoutDuplicates(Array.isArray(msg.messages) ? msg.messages : []);
        // Another chat: block ids (m1, m2...) repeat across chats, so nothing
        // keyed by them, and no context snapshot, may carry over.
        nodes.clear();
        disclosure.clear();
        expandedSteps.clear();
        clearPictures();
        ctx.data = null;
        ctx.loading = false;
        ui.view = "chat";
        forceBottom = true;
        render();
        break;
      case "meta": {
        const wasBusy = state.busy;
        state.meta = msg.meta || state.meta;
        state.busy = Boolean(msg.busy);
        if (wasBusy && !state.busy && (ui.view === "context" || ctx.data)) loadContext();
        render();
        break;
      }
      case "contextResults":
        ctx.loading = false;
        ctx.busy = Boolean(msg.busy);
        if (msg.data) ctx.data = msg.data;
        renderInspector();
        if (ui.view === "context") renderContext();
        break;
      case "events":
        state.events = msg.events || [];
        state.journalError = msg.journalError;
        els.activityButton.setAttribute("aria-label", "Activity · " + state.events.length + " events");
        if (ui.view === "activity") renderActivity();
        break;
      case "modelResults":
        models.data = msg.data || {};
        if (ui.panel === "settings") renderPanel();
        break;
      case "endpointResults":
        routes.data = msg.data || null;
        if (ui.panel === "settings") renderPanel();
        break;
      case "showControls":
        openPanel("settings", SECTIONS[msg.section] || "model");
        break;
      case "showChats":
        openPanel("history");
        break;
      case "attachmentsAdded":
        addAttachments(msg.items);
        els.prompt.focus();
        break;
      case "dictationState": setMic(Boolean(msg.recording), msg.disabled, msg.host); break;
      case "dictationPartial": dictWrite(msg.text, false); break;
      case "dictationFinal": dictWrite(msg.text, true); break;
      case "dictationError": setMic(false, false); break;
      case "hostChrome":
        document.body.classList.toggle("host-sidebar-closed", msg.sidebarOpen === false);
        break;
    }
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
})();
