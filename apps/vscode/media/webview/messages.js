// One conversation turn: the answer and its steps.

function details(key, className, defaultOpen) {
  const el = h("details", { class: className });
  el.dataset.key = key;
  el.open = disclosure.has(key) ? disclosure.get(key) : Boolean(defaultOpen);
  return el;
}

function messageNode(m) {
  if (m.role === "user") {
    const content = m.content || "";
    const atts = Array.isArray(m.attachments) ? m.attachments : [];
    const attNodes = atts.length ? h("div", { class: "msg-attachments" }, atts.map((a) =>
      a.kind === "image" && a.preview
        ? h("button", { class: "msg-img-card", title: a.path || a.name, "aria-label": "Open attached image " + (a.name || ""), onclick: () => a.path && post("openAttachment", { path: a.path }) },
            h("img", { src: a.preview, alt: a.name || "Attached image" }),
            h("span", { class: "msg-img-name", text: a.name || fileName(a.path) }))
        : h("button", { class: "msg-file-pill", title: a.path || a.name, "aria-label": "Open attached file " + (a.name || ""), onclick: () => a.path && post("openAttachment", { path: a.path }) },
            icon("file"), h("span", { text: a.name || fileName(a.path) })))) : null;
    const copy = wireCopy(h("button", { class: "ghost", text: "Copy", "aria-label": "Copy prompt" }), content);
    const reuse = h("button", { class: "ghost", text: "Reuse", "aria-label": "Edit in composer", onclick: () => {
      els.prompt.value = content;
      if (atts.length) pendingAttachments = atts.map((x) => Object.assign({}, x));
      onPromptInput(); els.prompt.focus();
    } });
    const boxKids = [attNodes, content ? h("div", { class: "user-text", text: content }) : null].filter(Boolean);
    return h("article", { class: "turn user", "data-message-id": m.id || "", "aria-label": "You" },
      h("div", { class: "user-wrap" }, h("div", { class: "user-box" }, boxKids), (content || atts.length) ? h("div", { class: "user-actions" }, copy, reuse) : null));
  }
  const art = h("article", { class: "turn assistant", "data-message-id": m.id || "", "aria-label": "Axon" });
  const events = m.reasoning ? [{ id: "reasoning", kind: "thinking", text: m.reasoning }, ...(m.events || [])] : m.events || [];
  if (events.length) {
    // A long turn draws only its latest steps: hundreds at once froze the chat for seconds on open.
    const from = expandedSteps.has(m.id) ? 0 : Math.max(0, events.length - STEP_CAP);
    let start = from;
    while (start > 0 && events[start].kind === "tool" && events[start].reply != null && events[start - 1].reply === events[start].reply) start--;
    const more = start ? h("button", { class: "ghost earlier-steps", text: "Show " + start + " earlier steps", onclick: () => { expandedSteps.add(m.id); nodes.delete(m.id); renderThread(); } }) : null;
    art.append(h("div", { class: "steps" }, more, flowNodes(m, events.slice(start))));
  }
  const changes = events.filter((e) => e.kind === "tool" && WRITE_TOOLS.has(e.name) && e.change);
  if (changes.length) art.append(changesCard(changes));
  const text = h("div", { class: "text" });
  if (m.content) markdown(text, m.content);
  art.append(text);
  const files = fileVersions(events.flatMap((e) => e.files || []));
  if (files.length) art.append(fileStrip(files, m.id));
  if (m.notice) art.append(h("div", { class: "notice" + (m.status === "failed" ? " failed" : ""), text: m.notice }));
  if (m.content && m.status !== "running") {
    const copy = wireCopy(h("button", { class: "ghost", text: "Copy", "aria-label": "Copy response" }), m.content);
    const toolCount = events.filter((e) => e.kind === "tool").length;
    const editCount = changes.length;
    const metaBits = [toolCount ? toolCount + (toolCount === 1 ? " step" : " steps") : "", editCount ? editCount + (editCount === 1 ? " file edited" : " files edited") : ""].filter(Boolean).join(" · ");
    art.append(h("div", { class: "message-actions" }, copy, metaBits ? h("span", { class: "turn-meta", text: metaBits }) : null));
  }
  return art;
}

// flowNodes lays out a turn in the order it happened: each model reply's
// thinking, what it said, then its calls. Calls made in one reply ran
// together and are grouped as such; a lone call is a single step.
function flowNodes(m, events) {
  const nodes = [];
  const lastThought = events.map((e) => e.kind).lastIndexOf("thinking");
  for (let i = 0; i < events.length; i++) {
    const ev = events[i];
    const first = nodes.length;
    if (ev.kind === "thinking") {
      // A thought is one line where it happened; click for all of it.
      // The one being written stays open.
      const live = m.status === "running" && i === lastThought && i === events.length - 1;
      const d = details("thinking:" + m.id + ":" + (ev.id || i), "thinking" + (live ? " live" : ""), live);
      d.append(h("summary", { "aria-label": live ? "Thinking" : "Thought" },
        h("span", { class: "step-icon" }, icon("thought")), h("span", { class: "think-name", text: live ? "Thinking" : "Thought" }),
        h("span", { class: "thinking-body", text: (ev.text || "").replace(/\*\*/g, "").trim() }), h("span", { class: "step-chevron" }, icon("chevron"))));
      nodes.push(d);
    } else if (ev.kind === "text") {
      const t = h("div", { class: "text interim" });
      markdown(t, ev.text || "");
      nodes.push(t);
    } else if (ev.kind === "tool" && ev.reply != null) {
      let j = i;
      while (j + 1 < events.length && events[j + 1].kind === "tool" && events[j + 1].reply === ev.reply) j++;
      const calls = events.slice(i, j + 1);
      const batch = calls.map((e, k) => stepNode(m, e, i + k));
      const label = (calls.some((e) => e.status === "running") ? "Running " : "Ran ") + batch.length + " at once";
      nodes.push(batch.length > 1 ? h("div", { class: "batch", role: "group", "aria-label": label }, h("div", { class: "batch-head", text: label }), batch) : batch[0]);
      i = j;
    } else nodes.push(stepNode(m, ev, i));
    // A new model reply starts a little apart from the one before.
    if (first && ev.reply != null && ev.reply !== events[i - 1].reply && nodes[first]) nodes[first].classList.add("reply-start");
  }
  return nodes;
}

function stepNode(m, ev, index) {
  if (ev.kind !== "tool") {
    // Context work, notices and errors: one quiet line each.
    const glyph = ev.kind === "prune" ? "fold" : ev.kind === "error" || ev.status === "error" ? "alert" : "info";
    const row = h("div", { class: "note-row " + (ev.kind === "error" || ev.status === "error" ? "error " : "") + (ev.status === "running" ? "running" : "") },
      h("span", { class: "step-icon" }, icon(glyph)),
      h("span", { class: "note-text" }, h("strong", { text: ev.name || ev.title || ev.kind }), ev.detail ? " · " + ev.detail : "", ev.status === "skipped" ? " · skipped" : ""));
    return row;
  }
  const key = "step:" + m.id + ":" + (ev.id || index);
  const status = ev.status || "running";
  const d = details(key, "step " + status, false);
  const meta = [];
  if (WRITE_TOOLS.has(ev.name) && ev.change) meta.push(h("span", { class: "delta" }, h("span", { class: "add", text: "+" + (ev.change.added || 0) }), h("span", { class: "del", text: "-" + (ev.change.removed || 0) })));
  if (status === "reverted") meta.push("reverted");
  const result = outcome(ev);
  if (result) meta.push(h("span", { class: result.bad ? "bad" : "", text: result.text }));
  if (status !== "running" && duration(ev.ms)) meta.push(h("span", { text: duration(ev.ms) }));
  d.append(h("summary", { "aria-label": toolTitle(ev) + " " + summarize(ev) + " " + status },
    h("span", { class: "step-icon" }, icon(toolIcon(ev.name))),
    h("span", { class: "step-name", text: toolTitle(ev) }),
    argNode(ev),
    meta.length ? h("span", { class: "step-meta" }, meta) : null,
    h("span", { class: "step-chevron" }, icon("chevron"))));
  const body = h("div", { class: "step-body" });
  // Steps inside the call (an explorer's reads and searches). While it runs
  // the newest few show under the row and the chat goes on below; once done
  // one line counts them, and the row opens to the whole list.
  const steps = ev.steps || [];
  let live = null;
  if (steps.length) {
    const running = status === "running";
    const recent = running ? steps.slice(-3) : [];
    live = h("div", { class: "substeps", role: running ? "status" : null },
      running && steps.length > recent.length ? h("div", { class: "substep more", text: "+" + (steps.length - recent.length) + " earlier" }) : null,
      recent.map((s, i) => h("div", { class: "substep" + (i === recent.length - 1 ? " current" : ""), text: s })),
      running ? null : h("button", { class: "substep more", text: steps.length + " step" + (steps.length === 1 ? "" : "s") + " · show", "aria-label": "Show the " + steps.length + " steps", onclick: () => { d.open = true; } }));
    body.append(h("ol", { class: "substep-list", "aria-label": "Steps" }, steps.map((s) => h("li", { text: s }))));
  }
  if (ev.args) body.append(h("div", { class: "io" }, h("span", { class: "io-label", text: parseJSON(ev.args).command ? "Command" : "Input" }), h("pre", { tabIndex: 0, text: inputText(ev) })));
  const out = ev.result || ev.detail || "";
  body.append(h("div", { class: "io" + (status === "error" ? " err" : "") }, h("span", { class: "io-label", text: status === "error" ? "Error" : "Output" }),
    h("pre", { tabIndex: 0, text: outputText(out) ? outputText(out) : status === "running" ? "Running…" : "No output." })));
  const a = parseJSON(ev.args), filePath = a.path || a.file;
  if (filePath) {
    const actions = h("div", { class: "step-actions" }, h("button", { class: "btn", text: "Open file", onclick: () => post("openToolPath", { tool: ev }) }));
    if (WRITE_TOOLS.has(ev.name)) {
      if (ev.change && ev.change.path) actions.append(h("button", { class: "btn", text: "Open diff", onclick: () => post("openDiff", { path: ev.change.path }) }));
      actions.append(h("button", {
        class: "btn", text: status === "reverted" ? "Reverted" : "Undo " + fileName(filePath),
        disabled: state.busy || state.meta.undoing || status === "reverted" || !(ev.change && ev.change.undoable),
        title: status === "reverted" ? "This write was reverted" : ev.change && ev.change.undoable ? "Restore this write byte for byte" : "Undo newer writes before this one",
        onclick: () => post("undo", { path: (ev.change && ev.change.path) || filePath }),
      }));
    }
    body.append(actions);
  }
  d.append(body);
  const shots = (ev.images || []).length ? h("div", { class: "shots" }, ev.images.map(shotCard)) : null;
  return (live || shots) ? h("div", { class: "step-wrap" }, d, live, shots) : d;
}
