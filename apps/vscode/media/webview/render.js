// Draws everything from state, at most once a frame.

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
