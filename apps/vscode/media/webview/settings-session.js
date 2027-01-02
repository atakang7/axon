// Settings tabs for context, session, workspace and help.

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
