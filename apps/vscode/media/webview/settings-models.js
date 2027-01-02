// Settings tabs that choose a model, its route and its inference options.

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
  const controls = Array.isArray(m.modelControls) ? m.modelControls : [];
  const opts = m.modelOptions && typeof m.modelOptions === "object" ? m.modelOptions : {};
  const REASONING_EFFORTS = [["", "Default"], ["none", "Off"], ["minimal", "Min"], ["low", "Low"], ["medium", "Med"], ["high", "High"], ["xhigh", "XHi"], ["max", "Max"]];
  const currentEffort = m.reasoningEffort || "";
  const setModelPatch = (patch) => {
    if ("clearTemperature" in patch) state.meta.temperature = null;
    if ("temperature" in patch) state.meta.temperature = patch.temperature;
    if (patch.options) {
      state.meta.modelOptions = Object.assign({}, state.meta.modelOptions || {}, patch.options);
    }
    renderPanel();
    renderInspector();
    post("setModelOpts", patch);
  };
  const setOpt = (key, value) => setModelPatch({ options: { [key]: value } });

  const tempInput = h("input", {
    type: "number", step: "0.1", min: "0", max: "2", placeholder: "default",
    value: typeof m.temperature === "number" ? String(m.temperature) : "",
    "aria-label": "Sampling temperature",
    disabled: state.busy,
    onchange: () => {
      const raw = tempInput.value.trim();
      if (!raw) setModelPatch({ clearTemperature: true });
      else { const v = Number(raw); if (Number.isFinite(v)) setModelPatch({ temperature: v }); }
    },
  });

  const boolControls = controls.filter((c) => c.kind === "bool");
  const choiceControls = controls.filter((c) => c.kind === "choice");
  const inputControls = controls.filter((c) => c.kind === "number" || c.kind === "string");

  const renderInputControl = (ctrl) => {
    const val = opts[ctrl.key];
    const attrs = {
      type: ctrl.kind === "number" ? "number" : "text",
      placeholder: ctrl.placeholder || "default",
      value: val !== undefined && val !== null ? String(val) : "",
      "aria-label": ctrl.label,
      title: ctrl.help || ctrl.label,
      disabled: state.busy,
    };
    if (ctrl.kind === "number") {
      if (typeof ctrl.min === "number") attrs.min = String(ctrl.min);
      if (typeof ctrl.max === "number") attrs.max = String(ctrl.max);
      if (typeof ctrl.step === "number") attrs.step = String(ctrl.step);
    }
    const input = h("input", attrs);
    input.onchange = () => {
      const raw = input.value.trim();
      if (!raw) setOpt(ctrl.key, null);
      else if (ctrl.kind === "number") { const v = Number(raw); if (Number.isFinite(v)) setOpt(ctrl.key, v); }
      else setOpt(ctrl.key, raw);
    };
    return h("label", { class: "field", style: "max-width:180px" }, h("span", { class: "field-label", text: ctrl.label }), input);
  };

  return h("div", null,
    h("div", { class: "section-title", style: "margin-top:0", text: "Thinking effort" }),
    h("div", { class: "segments wrap", role: "group", "aria-label": "Thinking effort" }, REASONING_EFFORTS.map(([k, label]) =>
      h("button", { text: label, "aria-pressed": String(currentEffort === k), disabled: state.busy, onclick: () => { state.meta.reasoningEffort = k; renderPanel(); renderInspector(); post("setReasoningEffort", { effort: k }); } }))),
    h("div", { class: "section" },
      h("label", { class: "field", style: "max-width:180px" }, h("span", { class: "field-label", text: "Temperature (0–2)" }), tempInput)),
    controls.length ? h("div", { class: "section" },
      h("div", { class: "section-title", text: "Provider controls" }),
      boolControls.length ? h("div", { class: "opt-grid" }, boolControls.map((ctrl) => {
        const on = Boolean(opts[ctrl.key]);
        return h("button", {
          class: "btn" + (on ? " primary" : ""),
          "aria-pressed": String(on),
          title: ctrl.help || ctrl.label,
          disabled: state.busy,
          onclick: () => setOpt(ctrl.key, !on),
          text: ctrl.label + (on ? ": ON" : ": OFF"),
        });
      })) : null,
      choiceControls.length ? h("div", { class: "opt-grid" }, choiceControls.map((ctrl) => {
        const cur = String(opts[ctrl.key] || "");
        return h("div", null,
          h("div", { class: "section-title", style: "margin-top:2px", text: ctrl.label }),
          h("div", { class: "segments", role: "group", "aria-label": ctrl.label }, (ctrl.choices || []).map((ch) =>
            h("button", { text: ch.label, "aria-pressed": String(cur === ch.value), disabled: state.busy, onclick: () => setOpt(ctrl.key, ch.value) }))));
      })) : null,
      inputControls.length ? h("div", { class: "opt-grid" }, inputControls.map(renderInputControl)) : null) : null,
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
