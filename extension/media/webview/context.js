// The context view: the next request as the model will see it.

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
