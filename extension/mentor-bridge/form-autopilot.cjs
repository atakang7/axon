// form_autopilot: the model gives the answers once, the bridge drives every screen.

"use strict";

// ---- form_autopilot: one model decision, the bridge drives every screen ----
const AP_STOP = new Set("a an the of to in for your you are is do does will what how did we us our please enter select choose this that at on with or and be any if have has who which".split(" "));
const apNorm = (x) => String(x || "").toLowerCase().normalize("NFKD").replace(/[̀-ͯ]/g, "").replace(/[’']/g, "").replace(/[^a-z0-9+]+/g, " ").trim();
const apTok = (x) => apNorm(x).split(" ").filter((t) => t && !AP_STOP.has(t));
const apTm = (a, b) => a === b || (a.length >= 4 && b.length >= 4 && (a.startsWith(b.slice(0, 5)) || b.startsWith(a.slice(0, 5))));

function apScore(key, q) {
  const kt = apTok(key), qt = apTok(q);
  if (!kt.length || !qt.length) return 0;
  const hits = kt.filter((k) => qt.some((t) => apTm(k, t))).length;
  const cov = qt.filter((t) => kt.some((k) => apTm(k, t))).length / qt.length;
  return hits / kt.length + 0.2 * cov;
}

function apBestS(answers, q) {
  let best = null, bs = 0;
  for (const k of Object.keys(answers)) { const sc = apScore(k, q); if (sc > bs) { bs = sc; best = k; } }
  return bs >= 0.75 ? { k: best, s: bs } : { k: null, s: 0 };
}
const apBest = (answers, q) => apBestS(answers, q).k;

// A field may be named by its label, its placeholder, or the question text around it: use whichever matches an answer best.
function apBestOf(answers, ...qs) {
  let r = { k: null, s: 0, q: "" };
  for (const q of qs) { if (!q) continue; const m = apBestS(answers, q); if (m.s > r.s) r = { ...m, q }; }
  return r;
}

function apFormHint(name, text) {
  if (!/^(click|navigate_page|new_page|batch|take_snapshot|press_key)$/.test(name)) return text;
  const t = String(text);
  if (/FORM SCREEN/.test(t)) return t;
  const { els } = apParse(t);
  const fields = els.filter((e) => AP_FIELD.test(e.kind) || e.kind === "radio" || e.kind === "checkbox").length;
  const btn = els.some((e) => e.kind === "button" && AP_SUBMIT.some((re) => re.test(e.label)));
  if (fields < 1 || !btn) return t;
  return t + "\n\nFORM SCREEN: hand the whole form to form_autopilot now: ONE call with an answer for every question this kind of form is likely to ask (drafted from the user facts) + files + submit:true. It fills and advances every screen itself.";
}

function apParse(text) {
  const els = [];
  const re = /^\s*\[(e\d+)\]\s+(\S+)(?:\s+\((checked)\))?(?:\s+"((?:[^"\\]|\\.)*)")?(?:\s+value="((?:[^"\\]|\\.)*)")?(?:\s+in\s+"((?:[^"\\]|\\.)*)")?/gm;
  for (const m of String(text).matchAll(re))
    els.push({ uid: m[1], kind: m[2].toLowerCase(), checked: !!m[3], label: m[4] || "", value: m[5] || "", group: m[6] || "" });
  const screen = (String(text).match(/Visible Content[^\n]*\n+([^\n]+)/) || [])[1] || "";
  return { els, screen: screen.trim().slice(0, 80) };
}
const AP_SUBMIT = [/^(next|continue|save (and|&) continue|next step|proceed)\b/i, /^(review|review application)\b/i, /^(submit|submit application|apply|apply now|send|send application|finish|complete)\b/i];
const AP_CONSENT = /\b(agree|confirm|accept|acknowledge|certify|consent|attest|accurate|true and correct|read and understood)\b/i;
const AP_NOCONSENT = /\b(marketing|newsletter|promot|sms|text messages?|offers|updates by)\b/i;
const AP_DONE = /\b(thank you|thanks for (submitting|your|registering|signing)|thanks for applying|application (was )?(submitted|received|sent|complete)|successfully (submitted|applied)|we have received|you('ve| have) applied)\b/i;
const AP_FIELD = /^(input|textarea|select|dropdown|combobox|textbox|searchbox)$/;

async function formAutopilot(args, callTool) {
  const answers = { ...(args.answers || {}) };
  const files = { ...(args.files || {}) };
  const allowSubmit = args.submit !== false;
  const pg = args.pageId != null ? { pageId: args.pageId } : {};
  const log = [];
  const uploaded = new Set();
  const out = (tail) => log.join("\n") + (tail ? "\n\n" + tail : "");
  let text = String(await callTool("take_snapshot", pg));
  let lastSig = "", same = 0, refills = 0, retried = false;
  for (let n = 1; n <= 15; n++) {
    const { els, screen } = apParse(text);
    if (AP_DONE.test(text) && !els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind))) { log.push("DONE: " + screen); return out(text.slice(0, 1500)); }
    const sig = screen + "|" + els.map((e) => e.kind + e.label + e.group).join(",");
    same = sig === lastSig ? same + 1 : 0; lastSig = sig;
    if (same >= 2) { log.push("STUCK on the same screen; act on it yourself."); return out(text); }
    const fill = [], unknown = [], doneQ = new Set();
    for (const e of els) {
      if (/^(radio|checkbox)$/.test(e.kind) && e.group) {
        if (doneQ.has(e.group)) continue; doneQ.add(e.group);
        const opts = els.filter((o) => o.group === e.group && o.kind === e.kind);
        if (opts.some((o) => o.checked)) continue;
        const k = apBest(answers, e.group);
        const list = " [" + opts.map((o) => o.label).join(" | ") + "]";
        if (!k) { unknown.push(e.group + list); continue; }
        const want = String(answers[k]).split(/\s*[,;]\s*/).map(apNorm).filter(Boolean);
        const exact = opts.filter((o) => want.includes(apNorm(o.label)));
        const loose = opts.filter((o) => want.some((w) => apNorm(o.label).startsWith(w) || w.startsWith(apNorm(o.label))));
        const pick = exact.length ? exact : loose;
        const chosen = e.kind === "radio" ? pick.slice(0, 1) : pick;
        if (!chosen.length) { unknown.push(e.group + list + " (answer " + JSON.stringify(answers[k]) + " matches no option)"); continue; }
        for (const o of chosen) fill.push({ uid: o.uid, value: "true" });
      } else if (e.kind === "checkbox") {
        if (e.checked) continue;
        const k = apBest(answers, e.label);
        const yes = k ? /^(y|yes|true|1|agree|accept|checked)$/i.test(String(answers[k]).trim()) : AP_CONSENT.test(e.label) && !AP_NOCONSENT.test(e.label);
        if (yes) fill.push({ uid: e.uid, value: "true" });
      } else if (AP_FIELD.test(e.kind)) {
        const dd = e.kind === "dropdown" || e.kind === "combobox" || e.kind === "select";
        const q0 = dd ? (e.group || e.label) : (e.label || e.group);
        if (!q0 && !e.group) continue;
        const m = apBestOf(answers, e.group, e.label);
        const k = m.k, q = m.q || q0 || e.group;
        const shown = e.kind === "select" ? e.value : dd ? e.label : e.value;
        const filled = dd ? !!shown && !/^(select|choose|please|--|none selected|search)/i.test(shown) && apNorm(shown) !== apNorm(e.group) : !!shown;
        if (!k) { if (!filled && /\*|required/i.test(q)) unknown.push(q.replace(/\s*\*\s*$/, "")); continue; }
        if (filled && (dd || apNorm(shown) === apNorm(answers[k]))) continue;
        fill.push({ uid: e.uid, value: String(answers[k]) });
      }
    }
    const parts = [];
    if (fill.length) {
      let r; try { r = String(await callTool("fill_form", { ...pg, elements: fill })); } catch (e) { r = "fill failed: " + (e instanceof Error ? e.message : String(e)); }
      parts.push("filled " + fill.length);
      // Filling revealed dependent fields (e.g. City after State): fill those too before moving on.
      if (/new controls:/.test(r.split("\n")[0]) && refills < 3) { refills++; log.push(screen + ": filled " + fill.length + " (more fields appeared)"); text = String(await callTool("take_snapshot", pg)); n--; lastSig = ""; continue; }
      if (/MISMATCH|fill failed/.test(r)) log.push(screen + ": " + r.split("\n")[0].slice(0, 300));
    }
    for (const [k, p] of Object.entries(files)) {
      if (uploaded.has(k)) continue;
      if (!/type=file|Select file|Upload|Resume|CV|Cover Letter|Attach/i.test(text)) continue;
      try { await callTool("upload_file", { ...pg, uid: k, path: p }); uploaded.add(k); parts.push("uploaded " + k); continue; } catch { /* try generic */ }
      if (Object.keys(files).length === 1) { try { await callTool("upload_file", { ...pg, path: p }); uploaded.add(k); parts.push("uploaded " + k); } catch { /* no file input here */ } }
    }
    if (unknown.length) {
      log.push(screen + ": " + (parts.join(", ") || "nothing filled"));
      log.push("NEED ANSWERS for: " + unknown.map((u) => JSON.stringify(u)).join("; ") + ". Call form_autopilot again with only these answers.");
      return out();
    }
    const formy = els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind)) || /type=file|Select file|Upload/i.test(text);
    if (n === 1 && !formy) { log.push("No form is open on this page (no fields). Open the form first (e.g. click its Apply/Start button), then call form_autopilot."); return out(); }
    const buttons = els.filter((e) => /^(button|link|a|input)$/.test(e.kind));
    let btn = null;
    for (const re of AP_SUBMIT) { btn = buttons.find((b) => re.test(b.label)); if (btn) break; }
    if (!btn && !parts.length && !retried) { retried = true; await new Promise((r) => setTimeout(r, 1200)); text = String(await callTool("take_snapshot", pg)); n--; lastSig = ""; continue; }
    if (!btn) { log.push(screen + ": " + (parts.join(", ") || "nothing to fill") + "; no Next/Submit button found."); return out(text); }
    if (!allowSubmit && AP_SUBMIT[2].test(btn.label)) { log.push(screen + ": ready to submit (not clicked)."); return out(); }
    refills = 0; retried = false;
    const c = String(await callTool("click", { ...pg, uid: btn.uid }));
    const head = c.split("\n")[0];
    parts.push("clicked " + JSON.stringify(btn.label));
    log.push(screen + ": " + parts.join(", ") + " -> " + head.replace(/^Clicked \[[^\]]*\] \([^)]*\)\s*->\s*/, "").slice(0, 200));
    if (/PAGE SHOWS ERRORS/i.test(c)) { if (same >= 1) { log.push("Errors persist: fix those fields (call form_autopilot again with corrected answers)."); return out(c); } text = String(await callTool("take_snapshot", pg)); continue; }
    text = /Interactive Elements:/.test(c) ? c : String(await callTool("take_snapshot", pg));
    const gone = !apParse(text).els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind));
    if (gone && AP_SUBMIT[2].test(btn.label) && !/PAGE SHOWS ERRORS/i.test(c)) { log.push("DONE: submitted (\"" + btn.label + "\" closed the form)"); return out(text.slice(0, 800)); }
    if (AP_DONE.test(text) && gone) { log.push("DONE: " + (apParse(text).screen || "confirmation shown")); return out(text.slice(0, 1500)); }
  }
  log.push("Stopped after 15 screens.");
  return out(text);
}

module.exports = { apFormHint, formAutopilot };
