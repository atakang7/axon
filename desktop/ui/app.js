// Axon Desktop UI — T3 Code-grade quiet UI, strict HTML escaping, zero inline handlers.
(() => {
  const api = () => window.go && window.go.main && window.go.main.App;
  const rt = () => window.runtime;

  const state = {
    view: "chat",
    fleet: { machines: [], hub: {}, updated_at: "", error: "" },
    sessions: [],
    selectedMachineAddr: "",
    draftCwd: "",
    draftAgentYAML: "",
    chat: null,
  };

  function esc(val) {
    return String(val ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function baseName(p) {
    if (!p) return "folder";
    const parts = String(p).replace(/[\\/]+$/, "").split(/[\\/]/);
    return parts[parts.length - 1] || p;
  }

  function $(id) { return document.getElementById(id); }

  function initTheme() {
    const saved = localStorage.getItem("axon-desktop-theme");
    if (saved === "dark" || saved === "light") {
      document.documentElement.setAttribute("data-theme", saved);
    }
    $("btn-theme").addEventListener("click", () => {
      const cur = document.documentElement.getAttribute("data-theme");
      const prefersLight = window.matchMedia("(prefers-color-scheme: light)").matches;
      const next = cur ? (cur === "dark" ? "light" : "dark") : (prefersLight ? "dark" : "light");
      document.documentElement.setAttribute("data-theme", next);
      localStorage.setItem("axon-desktop-theme", next);
    });
  }

  function setView(name) {
    state.view = name;
    document.querySelectorAll(".view").forEach((el) => {
      el.classList.toggle("active", el.id === "view-" + name);
    });
    $("nav-approvals").classList.toggle("active", name === "approvals");
    $("nav-rules").classList.toggle("active", name === "rules");
    renderTopbar();
    renderApprovalDock();
  }

  function allQuestions() {
    const out = [];
    for (const m of state.fleet.machines || []) {
      for (const q of m.questions || []) out.push(q);
    }
    return out;
  }

  function renderTopbar() {
    const title = $("topbar-title");
    const sep = $("topbar-sep");
    const sub = $("topbar-sub");
    const usage = $("chat-usage");
    const chip = $("chat-state-pill");
    const chipText = $("chat-state-text");
    const closeBtn = $("btn-chat-close");

    if (state.view === "approvals") {
      title.textContent = "Approvals";
      sep.classList.add("hidden");
      sub.textContent = "";
      usage.textContent = "";
      chip.classList.add("hidden");
      closeBtn.classList.add("hidden");
      return;
    }
    if (state.view === "rules") {
      title.textContent = "Rules & Trust";
      sep.classList.add("hidden");
      sub.textContent = "";
      usage.textContent = "";
      chip.classList.add("hidden");
      closeBtn.classList.add("hidden");
      return;
    }

    const c = state.chat;
    if (!c) {
      title.textContent = "New thread";
      sep.classList.toggle("hidden", !state.draftCwd);
      sub.textContent = state.draftCwd ? baseName(state.draftCwd) : "";
      usage.textContent = "";
      chip.classList.add("hidden");
      closeBtn.classList.add("hidden");
      return;
    }

    title.textContent = c.agent_name || "Axon Coder";
    sep.classList.remove("hidden");
    sub.textContent = baseName(c.cwd) + (c.session_id ? " · " + c.session_id.slice(0, 8) : "");

    const parts = [];
    if (c.tokens > 0) parts.push(`${c.tokens.toLocaleString()} tok`);
    if (c.cost_usd > 0) parts.push(`$${c.cost_usd.toFixed(4)}`);
    usage.textContent = parts.join(" · ");

    chip.classList.remove("hidden");
    if (c.closed) {
      chip.className = "state-chip";
      chipText.textContent = "Closed";
    } else if (c.busy) {
      chip.className = "state-chip working";
      chipText.textContent = "Working";
    } else {
      chip.className = "state-chip online";
      chipText.textContent = "Idle";
    }
    closeBtn.classList.remove("hidden");
  }

  function renderFleet() {
    const machines = state.fleet.machines || [];
    $("fleet-updated").textContent = state.fleet.updated_at || "";

    const dot = $("status-indicator").querySelector(".dot");
    const label = $("status-label");
    if (machines.length > 0) {
      dot.className = "dot dot-ok";
      label.textContent = machines.length === 1 ? "1 machine online" : `${machines.length} machines`;
    } else {
      dot.className = "dot dot-muted";
      label.textContent = state.fleet.error ? "Key error" : "Offline";
    }

    const qs = allQuestions();
    const badge = $("badge-approvals");
    if (qs.length > 0) {
      badge.textContent = String(qs.length);
      badge.classList.remove("hidden");
    } else {
      badge.classList.add("hidden");
    }

    const tree = $("fleet-tree");
    if (state.fleet.error) {
      tree.innerHTML = `<div class="error-line">${esc(state.fleet.error)}</div>`;
    } else if (machines.length === 0) {
      tree.innerHTML = `<div class="tree-empty">No daemon reachable</div>`;
    } else {
      tree.innerHTML = machines.map((m) => {
        const mDot = m.waiting ? "dot-warn" : (m.trusted ? "dot-ok" : "dot-bad");
        const agents = m.agents || [];
        const rows = agents.length === 0
          ? `<div class="tree-empty" style="padding-left:18px">No live agents</div>`
          : agents.map((ag) => {
              const st = (ag.state || (ag.busy ? "working" : "idle")).toLowerCase();
              const agDot = ag.pending_gate || st === "blocked" ? "dot-warn"
                : (st === "working" || ag.busy ? "dot-working"
                : (st === "error" ? "dot-bad" : "dot-muted"));
              const sub = ag.pending_gate
                ? `Waiting: ${ag.pending_gate}`
                : (ag.current_step || ag.current_tool || ag.topic || st);
              const active = state.view === "chat" && state.chat && state.chat.session_id && state.chat.session_id === ag.session_id;
              return `
                <button class="tree-row ${active ? "active" : ""}"
                  data-action="open-agent"
                  data-pid="${esc(ag.pid || 0)}"
                  data-session="${esc(ag.session_id || "")}"
                  data-cwd="${esc(ag.cwd || m.folder || "")}">
                  <span class="tree-row-main">
                    <span class="dot ${agDot}"></span>
                    <span class="tree-row-text">
                      <span class="tree-row-title">${esc(ag.name || ag.project || ag.id)}</span>
                      <span class="tree-row-sub">${esc(sub)}</span>
                    </span>
                  </span>
                </button>`;
            }).join("");

        return `
          <div class="tree-group">
            <div class="tree-machine">
              <span class="tree-machine-left">
                <span class="dot ${mDot}"></span>
                <span class="tree-machine-name">${esc(m.name)}</span>
              </span>
              <span class="tree-machine-os mono">${esc(m.os || "")}</span>
            </div>
            ${rows}
          </div>`;
      }).join("");
    }

    renderApprovalDock();
    renderApprovalsView();
    renderRulesView();
  }

  function renderSessionsTree() {
    const el = $("sessions-tree");
    const list = state.sessions || [];
    if (list.length === 0) {
      el.innerHTML = `<div class="tree-empty">No saved sessions</div>`;
      return;
    }
    el.innerHTML = list.slice(0, 15).map((s) => {
      const active = state.view === "chat" && state.chat && state.chat.session_id === s.sessionId;
      return `
        <button class="tree-row tree-row-flat ${active ? "active" : ""}"
          data-action="reopen-session"
          data-session="${esc(s.sessionId)}"
          data-cwd="${esc(s.cwd || "")}">
          <span class="tree-row-main">
            <span class="tree-row-text">
              <span class="tree-row-title">${esc(s.title || baseName(s.cwd) || s.sessionId)}</span>
              <span class="tree-row-sub mono">${esc(baseName(s.cwd))} · ${esc(s.sessionId.slice(0, 8))}</span>
            </span>
          </span>
        </button>`;
    }).join("");
  }

  function approvalCardHTML(q) {
    return `
      <div class="approval-card">
        <div class="approval-head">
          <span class="approval-tag">Approval needed</span>
          <span class="approval-meta mono">${esc(q.where || q.machine)}</span>
        </div>
        <div class="approval-who">${esc(q.who || q.agent || "Agent")}</div>
        <div class="code-block">${esc(q.what || q.title)}</div>
        <div class="approval-actions">
          <button class="btn btn-primary" data-action="answer" data-addr="${esc(q.addr)}" data-qid="${esc(q.question_id)}" data-opt="allow_once">Once</button>
          <button class="btn btn-secondary" data-action="answer" data-addr="${esc(q.addr)}" data-qid="${esc(q.question_id)}" data-opt="allow_always">Always</button>
          <button class="btn btn-danger" data-action="answer" data-addr="${esc(q.addr)}" data-qid="${esc(q.question_id)}" data-opt="reject_once">No</button>
        </div>
      </div>`;
  }

  function renderApprovalDock() {
    const dock = $("approval-dock");
    const qs = allQuestions();
    const acpPending = (state.chat && state.chat.pending) || [];
    if (state.view !== "chat" || (qs.length === 0 && acpPending.length === 0)) {
      dock.classList.add("hidden");
      dock.innerHTML = "";
      return;
    }
    const cards = [
      ...qs.map(approvalCardHTML),
      ...acpPending.map((q) => `
        <div class="approval-card">
          <div class="approval-head">
            <span class="approval-tag">Agent approval</span>
            <span class="approval-meta mono">${esc((state.chat && state.chat.agent_name) || "ACP")}</span>
          </div>
          <div class="approval-who">${esc(q.title)}</div>
          ${q.input ? `<div class="code-block">${esc(q.input)}</div>` : ""}
          <div class="approval-actions">
            ${(q.options || []).map((o) => {
              const cls = o.kind === "allow_once" ? "btn-primary" : (o.kind && o.kind.startsWith("reject") ? "btn-danger" : "btn-secondary");
              return `<button class="btn ${cls}" data-action="answer-acp" data-conn="${esc(q.conn_id)}" data-qid="${esc(q.question_id)}" data-opt="${esc(o.optionId)}">${esc(o.name || o.optionId)}</button>`;
            }).join("")}
          </div>
        </div>`),
    ];
    dock.classList.remove("hidden");
    dock.innerHTML = `<div class="approval-dock-inner">${cards.join("")}</div>`;
  }

  function renderApprovalsView() {
    const el = $("approvals-list");
    const qs = allQuestions();
    if (qs.length === 0) {
      el.innerHTML = `<div class="quiet-empty">All clear. No agents are waiting for permission.</div>`;
      return;
    }
    el.innerHTML = qs.map(approvalCardHTML).join("");
  }

  function renderRulesView() {
    const machines = (state.fleet.machines || []).filter((m) => m.trusted && !m.waiting);
    const select = $("rules-machine-select");
    const content = $("rules-content");

    if (machines.length === 0) {
      select.innerHTML = "";
      content.innerHTML = `<div class="quiet-empty">No trusted machine online. Start <span class="mono">axon env</span> to manage rules.</div>`;
      return;
    }

    if (!state.selectedMachineAddr || !machines.some((m) => m.addr === state.selectedMachineAddr)) {
      state.selectedMachineAddr = machines[0].addr;
    }
    select.innerHTML = machines.map((m) =>
      `<option value="${esc(m.addr)}" ${m.addr === state.selectedMachineAddr ? "selected" : ""}>${esc(m.name)}</option>`
    ).join("");

    const m = machines.find((x) => x.addr === state.selectedMachineAddr) || machines[0];
    const hub = state.fleet.hub || {};

    let html = "";
    if (m.join_required || (hub.has_hub && !hub.member)) {
      html += `
        <div class="notice-row">
          <span>Desktop (<span class="mono">app:desktop</span>) is not yet approved in the Hub.</span>
          <button class="btn btn-primary" data-action="hub-join">Request Join</button>
        </div>`;
    }

    const baseDoors = [
      { key: "internet", label: "Internet", desc: "Outbound network access for agents on this machine" },
      { key: "devices", label: "Devices", desc: "Talking to agents and devices on this machine" },
      { key: "outside", label: "Outside", desc: "Files and shell commands outside an agent's sandbox" },
      { key: "downloads", label: "Downloads", desc: "Fetching and running external tools or adapters" },
    ];
    const rules = m.rules || {};
    const extraKeys = Object.keys(rules).filter((k) => !baseDoors.some((d) => d.key === k)).sort();

    const row = (door, label, desc) => {
      const cur = (rules[door] || "ask").toLowerCase();
      return `
        <div class="rule-row">
          <div>
            <div class="rule-name">${esc(label)}</div>
            <div class="rule-desc">${esc(desc)}</div>
          </div>
          <div class="seg" role="group" aria-label="${esc(label)}">
            <button class="seg-btn ${cur === "free" ? "active-free" : ""}" data-action="set-rule" data-addr="${esc(m.addr)}" data-door="${esc(door)}" data-rule="free">Free</button>
            <button class="seg-btn ${cur === "ask" ? "active-ask" : ""}" data-action="set-rule" data-addr="${esc(m.addr)}" data-door="${esc(door)}" data-rule="ask">Ask</button>
            <button class="seg-btn ${cur === "never" ? "active-never" : ""}" data-action="set-rule" data-addr="${esc(m.addr)}" data-door="${esc(door)}" data-rule="never">Never</button>
          </div>
        </div>`;
    };

    html += `
      <div class="rules-table">
        ${baseDoors.map((d) => row(d.key, d.label, d.desc)).join("")}
        ${extraKeys.map((k) => row(k, k, "Per-caller rule")).join("")}
      </div>`;

    if (m.error) {
      html += `<div class="error-line">${esc(m.error)}</div>`;
    }
    content.innerHTML = html;
  }

  function renderComposer() {
    const c = state.chat;
    const cwd = (c && c.cwd) || state.draftCwd;
    const yaml = (c && c.agent_yaml) || state.draftAgentYAML;
    $("chip-folder-label").textContent = baseName(cwd);
    $("chip-agent-label").textContent = yaml ? baseName(yaml) : "Coder";
    $("chip-agent-clear").classList.toggle("hidden", !yaml || Boolean(c));

    const busy = Boolean(c && c.busy);
    const closed = Boolean(c && c.closed);
    $("chat-input").disabled = closed;
    $("btn-send").classList.toggle("hidden", busy);
    $("btn-stop").classList.toggle("hidden", !busy);
    $("btn-send").disabled = closed;
  }

  function renderChat() {
    renderTopbar();
    renderComposer();
    renderApprovalDock();

    const feed = $("chat-feed");
    const c = state.chat;

    if (!c) {
      feed.innerHTML = `
        <div class="hero">
          <svg class="hero-mark" width="32" height="32" viewBox="0 0 128 128" fill="none" aria-hidden="true">
            <path fill="currentColor" fill-rule="evenodd" clip-rule="evenodd" d="M81 36 64 0 47 36l-1 2-9-10a6 6 0 0 0-9 9l10 10h-2L0 64l36 17h2L28 91a6 6 0 1 0 9 9l9-10 1 2 17 36 17-36v-2l9 10a6 6 0 1 0 9-9l-9-9 2-1 36-17-36-17-2-1 9-9a6 6 0 1 0-9-9l-9 10v-2Zm-17 2-2 5c-4 8-11 15-19 19l-5 2 5 2c8 4 15 11 19 19l2 5 2-5c4-8 11-15 19-19l5-2-5-2c-8-4-15-11-19-19l-2-5Z"/>
            <path fill="currentColor" d="M118 19a6 6 0 0 0-9-9l-3 3a6 6 0 1 0 9 9l3-3Zm-96 4c-2 2-6 2-9 0l-3-3a6 6 0 1 1 9-9l3 3c3 2 3 6 0 9Zm0 82c-2-2-6-2-9 0l-3 3a6 6 0 1 0 9 9l3-3c3-2 3-6 0-9Zm96 4a6 6 0 0 1-9 9l-3-3a6 6 0 1 1 9-9l3 3Z"/>
          </svg>
          <h1>What should Axon work on?</h1>
          <p>Pick a folder below and type a prompt, or click any live agent or saved session on the left.</p>
        </div>`;
      return;
    }

    const msgs = c.messages || [];
    if (msgs.length === 0) {
      feed.innerHTML = `<div class="quiet-empty">Connected to ${esc(c.agent_name || "Axon")}. Send a message below.</div>`;
      return;
    }

    feed.innerHTML = msgs.map((m) => {
      if (m.role === "user") {
        return `<div class="msg-user-wrap"><div class="msg-user-bubble">${esc(m.text || "")}</div></div>`;
      }
      if (m.role === "thought") {
        return `
          <details class="disclosure">
            <summary>Thought</summary>
            <div class="disclosure-body">${esc(m.text || "")}</div>
          </details>`;
      }
      if (m.role === "tool" && m.tool) {
        const t = m.tool;
        const icon = t.status === "completed" ? `<span class="tool-icon ok">✓</span>`
          : (t.status === "failed" ? `<span class="tool-icon bad">✕</span>` : `<span class="tool-icon run">●</span>`);
        const hasDetail = Boolean(t.input || t.output);
        return `
          <details class="tool-rail">
            <summary>
              <span class="tool-rail-left">
                ${icon}
                <span class="tool-name mono">${esc(t.title || "tool")}</span>
              </span>
              <span class="tool-loc mono">${esc(t.location || t.status || "")}</span>
            </summary>
            ${hasDetail ? `
              <div class="tool-detail">
                ${t.input ? `<div class="code-block">${esc(t.input)}</div>` : ""}
                ${t.output ? `<div class="code-block">${esc(t.output)}</div>` : ""}
              </div>` : ""}
          </details>`;
      }
      return `<div class="msg-agent-prose">${esc(m.text || "")}</div>`;
    }).join("");

    if (c.error) {
      feed.innerHTML += `<div class="error-line">${esc(c.error)}</div>`;
    }

    const sc = $("chat-scroll");
    sc.scrollTop = sc.scrollHeight;
  }

  async function refreshSessions() {
    if (!api()) return;
    try {
      const list = await api().ListSessions("");
      state.sessions = list || [];
      renderSessionsTree();
    } catch (_) {
      $("sessions-tree").innerHTML = `<div class="tree-empty">Unavailable</div>`;
    }
  }

  async function openSession(req) {
    setView("chat");
    try {
      const snap = await api().OpenChat(req);
      state.chat = snap;
      if (snap.cwd) state.draftCwd = snap.cwd;
      renderChat();
      renderFleet();
      renderSessionsTree();
      $("chat-input").focus();
    } catch (err) {
      alert("Failed to open agent: " + String(err));
    }
  }

  // Delegated click handler.
  document.addEventListener("click", async (e) => {
    const viewBtn = e.target.closest("[data-view]");
    if (viewBtn) {
      setView(viewBtn.dataset.view);
      return;
    }

    const btn = e.target.closest("[data-action]");
    if (!btn) return;
    const action = btn.dataset.action;

    if (action === "open-agent") {
      await openSession({
        pid: parseInt(btn.dataset.pid || "0", 10),
        session_id: btn.dataset.session || "",
        cwd: btn.dataset.cwd || state.draftCwd,
      });
    } else if (action === "reopen-session") {
      await openSession({
        session_id: btn.dataset.session || "",
        cwd: btn.dataset.cwd || state.draftCwd,
      });
    } else if (action === "answer") {
      btn.disabled = true;
      try {
        await api().AnswerQuestion(btn.dataset.addr, btn.dataset.qid, btn.dataset.opt);
      } catch (err) {
        alert("Failed to answer: " + String(err));
        btn.disabled = false;
      }
    } else if (action === "answer-acp") {
      btn.disabled = true;
      try {
        await api().AnswerACPQuestion(btn.dataset.conn, btn.dataset.qid, btn.dataset.opt);
      } catch (err) {
        alert("Failed to answer agent: " + String(err));
        btn.disabled = false;
      }
    } else if (action === "set-rule") {
      try {
        await api().SetRule(btn.dataset.addr, btn.dataset.door, "", btn.dataset.rule);
      } catch (err) {
        alert("Failed to update rule: " + String(err));
      }
    } else if (action === "hub-join") {
      try {
        const req = await api().RequestHubJoin();
        alert(req && req.id ? `Join request ${req.id} submitted.` : "Already a Hub member.");
      } catch (err) {
        alert("Hub join failed: " + String(err));
      }
    }
  });

  function autoResize(el) {
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 180) + "px";
  }

  function bindStatic() {
    $("btn-new-thread").addEventListener("click", () => {
      state.chat = null;
      setView("chat");
      renderChat();
      renderFleet();
      renderSessionsTree();
      $("chat-input").focus();
    });

    $("btn-refresh").addEventListener("click", async () => {
      if (api()) {
        state.fleet = await api().RefreshFleet();
        renderFleet();
        refreshSessions();
      }
    });

    $("btn-reload-sessions").addEventListener("click", refreshSessions);

    $("chip-folder").addEventListener("click", async () => {
      const dir = await api().PickFolder();
      if (dir) {
        state.draftCwd = dir;
        renderComposer();
        renderTopbar();
      }
    });

    $("chip-agent").addEventListener("click", async () => {
      const file = await api().PickAgentYAML();
      if (file) {
        state.draftAgentYAML = file;
        renderComposer();
      }
    });

    $("chip-agent-clear").addEventListener("click", () => {
      state.draftAgentYAML = "";
      renderComposer();
    });

    $("rules-machine-select").addEventListener("change", (e) => {
      state.selectedMachineAddr = e.target.value;
      renderRulesView();
    });

    $("btn-chat-close").addEventListener("click", async () => {
      if (!state.chat) return;
      const id = state.chat.conn_id;
      state.chat = null;
      renderChat();
      renderFleet();
      renderSessionsTree();
      try { await api().CloseChat(id); } catch (_) {}
    });

    $("btn-stop").addEventListener("click", async () => {
      if (!state.chat) return;
      try { await api().StopChat(state.chat.conn_id); } catch (_) {}
    });

    const input = $("chat-input");
    input.addEventListener("input", () => autoResize(input));
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        $("chat-form").requestSubmit();
      }
    });

    $("chat-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const text = input.value.trim();
      if (!text) return;
      if (state.chat && state.chat.busy) return;

      input.value = "";
      autoResize(input);

      // If no session is open yet, start a new agent right away using the composer's folder & agent chips!
      if (!state.chat) {
        try {
          const snap = await api().OpenChat({
            cwd: state.draftCwd,
            agent_yaml: state.draftAgentYAML,
          });
          state.chat = snap;
          renderChat();
          renderSessionsTree();
        } catch (err) {
          alert("Failed to start agent: " + String(err));
          input.value = text;
          return;
        }
      }

      try {
        await api().SendPrompt(state.chat.conn_id, text);
      } catch (err) {
        alert("Failed to send prompt: " + String(err));
      }
    });
  }

  async function boot() {
    initTheme();
    bindStatic();
    renderChat();

    if (rt()) {
      rt().EventsOn("fleet:update", (snap) => {
        state.fleet = snap || { machines: [] };
        renderFleet();
      });
      rt().EventsOn("chat:event", (ev) => {
        if (!ev || !state.chat || ev.conn_id !== state.chat.conn_id) return;
        if (ev.state) {
          state.chat = ev.state;
          renderChat();
        }
      });
    }

    if (api()) {
      try {
        state.draftCwd = await api().DefaultFolder();
        renderComposer();
        renderTopbar();
      } catch (_) {}
      try {
        state.fleet = await api().RefreshFleet();
        renderFleet();
      } catch (_) {}
      refreshSessions();
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
