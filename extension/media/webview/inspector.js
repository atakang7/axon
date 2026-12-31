// The environment and context side panel.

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
    ...((Array.isArray(m.modelControls) ? m.modelControls : []).filter((ctrl) => ctrl.quick && ctrl.kind === "bool").map((ctrl) => {
      const opts = m.modelOptions && typeof m.modelOptions === "object" ? m.modelOptions : {};
      const on = Boolean(opts[ctrl.key]);
      return h("div", { class: "ins-env-row ins-switch-row" },
        icon("globe"),
        h("span", { class: "ins-env-text", text: ctrl.label }),
        h("button", {
          class: "ins-switch" + (on ? " on" : ""),
          role: "switch",
          "aria-checked": String(on),
          "aria-label": "Inspector: toggle " + ctrl.label,
          disabled: state.busy,
          title: ctrl.help || ctrl.label,
          onclick: () => {
            const next = !on;
            state.meta.modelOptions = Object.assign({}, opts, { [ctrl.key]: next });
            renderInspector();
            post("setModelOpts", { options: { [ctrl.key]: next } });
          },
        }, h("span", { class: "ins-knob" })));
    })),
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
