// The history and settings dialogs, and the update bar.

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
