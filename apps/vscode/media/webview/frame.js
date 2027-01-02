// The page: top bar, thread, dock, composer and inspector, built once.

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
