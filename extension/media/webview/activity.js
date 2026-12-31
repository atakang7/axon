// The runtime activity view.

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
