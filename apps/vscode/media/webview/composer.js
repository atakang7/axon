// The prompt box: commands, attachments, send.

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
