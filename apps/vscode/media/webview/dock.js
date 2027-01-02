// Direction checkpoints, goal, plan and the status line above the composer.

let lastDirKey = "";
function renderDirection() {
  const d = state.meta.direction;
  if (!d || (!d.intent && !(d.checkpoints || []).length) || ui.view !== "chat") {
    if (lastDirKey !== "") {
      lastDirKey = "";
      els.direction.classList.add("hidden");
      els.direction.replaceChildren();
    }
    return;
  }
  const key = JSON.stringify(d);
  if (key === lastDirKey) return;
  lastDirKey = key;
  const laneLabel = d.lane === "maximizer" ? "✦ 3-Judge Maximizer" : (d.reviewerTier || (d.lane === "fast" ? "Fast Lane" : "Frontier Gate"));
  const head = h("div", { class: "dir-head" },
    h("span", { class: "dir-glyph", "aria-hidden": "true", text: "✦" }),
    h("span", { class: "dir-intent", text: d.intent || "Direction", title: d.intent || "" }),
    h("span", { class: "dir-badges" },
      h("span", { class: "dir-tier" + (d.lane === "maximizer" ? " max" : ""), text: laneLabel }),
      typeof d.confidence === "number" ? h("span", { class: "dir-conf", text: d.confidence + "%", title: "Confidence: " + d.confidence + "%" }) : null));
  const glyphFor = { done: "✓", active: "●", redirected: "↺", pending: "○" };
  const steps = (d.checkpoints || []).length
    ? h("div", { class: "dir-steps" }, d.checkpoints.map((c) =>
        h("span", {
          class: "dir-step " + (c.status || "pending"),
          title: c.title + (c.note ? " — " + c.note : ""),
          "aria-label": c.title + " (" + (c.status || "pending") + ")",
        }, h("span", { class: "dir-step-mark", "aria-hidden": "true", text: glyphFor[c.status] || "○" }), h("span", { text: c.title }))))
    : null;
  let cmp = null;
  if (d.comparison && Array.isArray(d.comparison.options) && d.comparison.options.length) {
    cmp = h("div", { class: "dir-compare" },
      h("div", { class: "dir-compare-q", text: d.comparison.question || "Tradeoff comparison" }),
      h("div", { class: "dir-compare-opts" }, d.comparison.options.map((opt) =>
        h("button", {
          class: "dir-opt" + (opt.recommended ? " rec" : ""),
          "aria-label": "Steer direction: " + opt.label,
          title: "Steer toward " + opt.label,
          onclick: () => {
            const steerText = "Direction choice: " + opt.label + (opt.summary ? " — " + opt.summary : "");
            if (!state.busy) post("ask", { prompt: steerText, images: [], files: [] });
            else { els.prompt.value = steerText; onPromptInput(); els.prompt.focus(); }
          }
        },
          h("span", { class: "dir-opt-top" },
            h("strong", { text: opt.label }),
            opt.recommended ? h("span", { class: "dir-rec-tag", text: "Recommended" }) : null),
          opt.summary ? h("span", { class: "dir-opt-sub", text: opt.summary }) : null))));
  }
  els.direction.replaceChildren(head, steps, cmp);
  els.direction.classList.remove("hidden");
}

let lastGoalKey = "";
function renderGoal() {
  const g = state.meta.goal;
  if (!g || ui.view !== "chat") {
    if (lastGoalKey !== "") {
      lastGoalKey = "";
      els.goal.classList.add("hidden");
      els.goal.replaceChildren();
    }
    return;
  }
  const key = JSON.stringify(g);
  if (key === lastGoalKey) return;
  lastGoalKey = key;
  const label = { met: "✓", failed: "✗", stale: "↻", open: "·", unverifiable: "?" };
  const crits = g.criteria || [];
  const metCount = crits.filter((k) => k.state === "met").length;
  const anyFailed = crits.some((k) => k.state === "failed") || Boolean(g.unchecked);
  const badgeText = g.unchecked ? "unchecked" : crits.length ? `${metCount}/${crits.length} ${metCount === crits.length ? "✓" : "·"}` : "";
  const badgeClass = anyFailed ? "goal-badge err" : (crits.length && metCount === crits.length) ? "goal-badge ok" : "goal-badge";
  const box = details("goal", "goal-pill", false);
  const summary = h("summary", { class: "goal-summary" },
    h("span", { class: "goal-intent", text: "Goal: " + g.intent, title: g.intent }),
    badgeText ? h("span", { class: badgeClass, text: badgeText }) : null);
  const bodyItems = [];
  if (g.unchecked) bodyItems.push(h("span", { class: "goal-crit unchecked", text: "no check recorded", title: "Files changed but no criteria were recorded" }));
  for (const k of crits) {
    bodyItems.push(h("span", {
      class: "goal-crit " + k.state, text: k.id + " " + (label[k.state] || k.state), "aria-label": k.id + " " + k.state + ": " + k.text,
      title: k.text + " — " + k.state + (k.evidence ? " (#" + k.evidence + ")" : "") + (k.oracle ? " · oracle: " + k.oracle : "") + (k.note ? " · " + k.note : ""),
    }));
  }
  box.replaceChildren(summary, h("div", { class: "goal-body" }, h("div", { class: "goal-full", text: g.intent }), bodyItems.length ? h("div", { class: "goal-crits" }, ...bodyItems) : null));
  els.goal.replaceChildren(box);
  els.goal.classList.remove("hidden");
}

let lastPlanKey = "";
function renderPlan() {
  const t = state.meta.task;
  if (!t || !(t.steps || []).length || ui.view !== "chat") {
    if (lastPlanKey !== "") { lastPlanKey = ""; els.plan.classList.add("hidden"); }
    return;
  }
  const key = JSON.stringify(t);
  if (key === lastPlanKey) return;
  lastPlanKey = key;
  const done = t.steps.filter((s) => s.done).length;
  els.plan.open = disclosure.has("plan") ? disclosure.get("plan") : false;
  els.plan.replaceChildren(h("summary", { text: "☰ Plan · " + done + "/" + t.steps.length + (t.goal ? " · " + t.goal : "") }),
    ...t.steps.map((s, i) => h("div", { class: "plan-step" + (s.done ? " done" : i === t.current_step ? " current" : ""), text: (s.done ? "✓ " : i === t.current_step ? "› " : "  ") + (s.description || "") })));
  els.plan.classList.remove("hidden");
}

function statusVerb() {
  const s = String(state.meta.status || "");
  const tool = s.match(/^Running (\w+)/);
  if (tool) return ({ read: "Reading", write: "Editing", exec: "Running", search: "Searching", explore: "Exploring", checkpoint: "Checkpointing", recall: "Recalling", goal: "Recording the goal", task: "Planning", council: "Consulting 3-Judge Council", mentor_consult: "Consulting Frontier Council", ideal_maximizer: "Consulting 3-Judge Council", direction_checkpoint: "Updating direction", chatgpt_chat: "Chatting with ChatGPT", claude_chat: "Chatting with Claude", gemini_chat: "Chatting with Gemini" })[tool[1]] || "Working";
  if (/checkpoint/i.test(s)) return "Checkpointing";
  if (/compact|fold/i.test(s)) return "Compacting";
  if (/undo/i.test(s)) return "Undoing";
  return "Thinking";
}
const statusVerbEl = h("span", { class: "status-verb" });
const statusSecsEl = h("span");
els.statusLine.append(
  h("span", { class: "spinner", text: "■" }),
  statusVerbEl,
  statusSecsEl,
  h("span", { class: "status-hint", text: "esc to interrupt" }),
);
function renderStatusLine() {
  const busy = state.busy || state.meta.undoing;
  els.statusLine.classList.toggle("hidden", !busy || ui.view !== "chat");
  if (!busy) return;
  const secs = Math.max(0, Math.round((Date.now() - ui.busySince) / 1000));
  const verb = statusVerb() + "…";
  if (statusVerbEl.textContent !== verb) statusVerbEl.textContent = verb;
  const secText = "(" + secs + "s)";
  if (statusSecsEl.textContent !== secText) statusSecsEl.textContent = secText;
}
setInterval(() => { if (state.busy || state.meta.undoing) renderStatusLine(); }, 1000);
