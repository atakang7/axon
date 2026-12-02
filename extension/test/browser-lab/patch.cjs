// Applies the "sharp execution" browser patch to a service-worker.js. Asserts each anchor matches exactly once.
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
function rep(a, b) {
  const n = s.split(a).length - 1;
  if (n !== 1) throw new Error(`anchor x${n}: ${a.slice(0, 80)}`);
  s = s.replace(a, () => b);
}
if (s.includes("__cortexObserve")) { console.log("already patched"); process.exit(0); }

// 1) observer helpers: every action reports what it changed, so the agent never re-snapshots to "verify".
rep("async function handleCommand(cmd, params = {}) {", String.raw`function __cortexObserve() {
  const vis = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 1 && r.height > 1 && cs.visibility !== "hidden" && cs.display !== "none"; };
  const clean = (t) => String(t || "").replace(/[‎‏‪-‮]/g, "").replace(/\s+/g, " ").trim();
  const dialogs = [...document.querySelectorAll('[role="dialog"],[role="alertdialog"],[aria-modal="true"],dialog[open]')].filter(vis)
    .map((d) => clean(d.getAttribute("aria-label") || d.querySelector("h1,h2,h3,[role=heading]")?.innerText || d.innerText).slice(0, 60));
  const alerts = [...document.querySelectorAll('[role="alert"],[role="status"],[aria-live="assertive"],[aria-live="polite"]')].filter(vis)
    .map((a) => clean(a.innerText)).filter(Boolean).map((t) => t.slice(0, 140));
  return { url: location.href, title: document.title, dialogs, alerts: [...new Set(alerts)].slice(0, 4) };
}
async function observeTab(tabId) {
  try { const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: __cortexObserve }); return r?.result || null; } catch { return null; }
}
function describeChange(before, after) {
  if (!after) return "";
  const out = [];
  if (before && after.url !== before.url) out.push("URL -> " + after.url.slice(0, 120));
  const opened = after.dialogs.filter((d) => !(before?.dialogs || []).includes(d));
  const closed = (before?.dialogs || []).filter((d) => !after.dialogs.includes(d));
  if (opened.length) out.push("dialog opened: " + opened.map((d) => JSON.stringify(d)).join(", "));
  if (closed.length) out.push("dialog closed: " + closed.map((d) => JSON.stringify(d)).join(", "));
  const newAlerts = after.alerts.filter((a) => !(before?.alerts || []).includes(a));
  if (newAlerts.length) out.push("page says: " + newAlerts.map((a) => JSON.stringify(a)).join(" | "));
  if (!out.length) out.push("no visible change (no new dialog/alert/URL)");
  return " -> " + out.join("; ");
}

async function handleCommand(cmd, params = {}) {`);

// 2) snapshot: scope to top open dialog, skip long list-row links, small text budget, strip bidi marks.
rep(`      args: [String(params.selector || "")],
      func: (customSelector) => {`, `      args: [String(params.selector || ""), Boolean(params.full)],
      func: (customSelector, full) => {`);
rep(`        let seq = 1;
        const lines = [`, String.raw`        const vis0 = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 1 && r.height > 1 && cs.visibility !== "hidden" && cs.display !== "none"; };
        const openDialogs = full ? [] : [...document.querySelectorAll('[role="dialog"],[role="alertdialog"],[aria-modal="true"],dialog[open]')].filter(vis0);
        const scopeEl = (customSelector && document.querySelector(customSelector)) || openDialogs[openDialogs.length - 1] || null;
        const maxEls = full ? 300 : 120;
        let skippedRows = 0;
        let seq = 1;
        const lines = [`);
rep(`"", "Interactive Elements:"];`, String.raw`(scopeEl ? "Scope: " + (customSelector || "open dialog") + " " + JSON.stringify((scopeEl.getAttribute("aria-label") || "").slice(0, 60)) + " (only this region listed; full:true for whole page)" : ""), "Interactive Elements:"];`);
rep(`        const els = collectElements(document);`, `        const els = collectElements(scopeEl || document);
        for (const old of document.querySelectorAll("[data-cortex-uid]")) { if (!els.includes(old)) old.removeAttribute("data-cortex-uid"); }`);
rep(`          const uid = "e" + (seq++);`, `          if (!full && !scopeEl && seq > 30 && (el.tagName === "A" || el.getAttribute("role") === "link") && (el.innerText || "").length > 60) { skippedRows++; continue; }
          const uid = "e" + (seq++);`);
rep(String.raw`          ).replace(/\s+/g, " ").trim().slice(0, 90);
          const val = typeof el.value === "string" && el.value ? ` + "` value=${JSON.stringify(el.value.slice(0, 50))}` : \"\";",
String.raw`          ).replace(/[‎‏‪-‮]/g, "").replace(/\s+/g, " ").trim().slice(0, 70);
          const rawVal = typeof el.value === "string" ? el.value : (el.isContentEditable ? el.innerText : "");
          const val = rawVal ? " value=" + JSON.stringify(rawVal.slice(0, 50)) : "";`);
rep(`          if (seq > 200) { lines.push("  ... (truncated)"); break; }
        }`, `          if (seq > maxEls) { lines.push("  ... (truncated at " + maxEls + "; use selector or full:true)"); break; }
        }
        if (skippedRows) lines.push("  ... +" + skippedRows + " long list-row links hidden (read them in Visible Content; full:true lists all)");`);
rep(`        const targetRoot = (customSelector && document.querySelector(customSelector)) ||`, `        const targetRoot = scopeEl ||`);
rep(String.raw`        if (rawText.length > 6000) {
          excerpt = rawText.slice(0, 1500) + "\n\n...[middle omitted]...\n\n" + rawText.slice(-4500);
        }`, String.raw`        const budget = full ? 6000 : 1800;
        if (rawText.length > budget) {
          excerpt = rawText.slice(0, Math.floor(budget * 0.7)) + "\n...[" + (rawText.length - budget) + " chars omitted; narrow with selector or full:true]...\n" + rawText.slice(-Math.floor(budget * 0.3));
        }`);

// 3) click: report effect
rep(`  if (cmd === "click" || cmd === "hover") {
    const tab = await resolveTargetTab(params, groupKey);`, `  if (cmd === "click" || cmd === "hover") {
    const tab = await resolveTargetTab(params, groupKey);
    const before = await observeTab(tab.id);`);
rep("    await new Promise((r) => setTimeout(r, 250));\n    return { text: `${cmd === \"click\" ? \"Clicked\" : \"Hovered\"} [${params.uid}] (${res.result.tag}${res.result.text ? `: \"${res.result.text}\"` : \"\"}).` };",
"    await new Promise((r) => setTimeout(r, cmd === \"click\" ? 700 : 250));\n    const after = await observeTab(tab.id);\n    return { text: `${cmd === \"click\" ? \"Clicked\" : \"Hovered\"} [${params.uid}] (${res.result.tag}${res.result.text ? `: \"${res.result.text}\"` : \"\"})${cmd === \"click\" ? describeChange(before, after) : \"\"}` };");

// 4) fill: read back real values
rep(`          if (setVal(el, String(item.value ?? ""), Boolean(item.append))) {
            count++;
            lastEl = el;
          }`, String.raw`          if (setVal(el, String(item.value ?? ""), Boolean(item.append))) {
            count++;
            lastEl = el;
            const got = typeof el.value === "string" ? el.value : (el.innerText || "");
            const nm = (el.getAttribute("aria-label") || el.getAttribute("name") || item.uid || el.tagName).replace(/\s+/g, " ").slice(0, 30);
            filled.push(nm + "=" + JSON.stringify(got.slice(0, 40)) + (got.includes(String(item.value ?? "").slice(0, 20)) ? "" : " (MISMATCH: field did not take the value)"));
          }`);
rep(`        let count = 0;
        let lastEl = null;`, `        let count = 0;
        let lastEl = null;
        const filled = [];`);
rep(`        return { ok: true, count };`, `        return { ok: true, count, filled };`);
rep("    return { text: `Filled ${res.result.count} element(s).` };", "    return { text: `Filled ${res.result.count}: ${(res.result.filled || []).join(\", \")}` };");

// 5) press_key: modifier combos (Control+Enter) + effect report
rep(`    const key = String(params.key || "Enter");
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [key],
      func: (k) => {
        const target = document.activeElement || document.body;`, `    const combo = String(params.key || "Enter");
    const before = await observeTab(tab.id);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [combo],
      func: (combo) => {
        const parts = combo.split("+");
        const k = parts.pop();
        const mods = parts.map((m) => m.toLowerCase());
        const target = document.activeElement || document.body;
        if (mods.length) {
          const init = { key: k, code: k.length === 1 ? "Key" + k.toUpperCase() : k, keyCode: k === "Enter" ? 13 : 0, which: k === "Enter" ? 13 : 0, bubbles: true, cancelable: true,
            ctrlKey: mods.includes("control") || mods.includes("ctrl"), shiftKey: mods.includes("shift"), altKey: mods.includes("alt"), metaKey: mods.includes("meta") };
          target.dispatchEvent(new KeyboardEvent("keydown", init));
          target.dispatchEvent(new KeyboardEvent("keyup", init));
          return "combo";
        }`);
rep("    return { text: `Pressed key ${key} (${res?.result || \"ok\"}).` };", "    await new Promise((r) => setTimeout(r, 600));\n    const after = await observeTab(tab.id);\n    return { text: `Pressed ${combo} (${res?.result || \"ok\"})${describeChange(before, after)}` };");

// 6) evaluate_script: never return fake data
rep(`          // Default on Trusted-Types sites: return structured page text so the agent never gets stuck!
          const mainEl = document.querySelector("main, [role='main']") || document.body;
          return { ok: true, value: JSON.stringify({ title: document.title, url: location.href, mainText: (mainEl?.innerText || "").slice(-4000) }, null, 2) };`,
`          return { ok: false, error: "evaluate_script is BLOCKED on this site (CSP/Trusted Types). Do not retry. Read with take_snapshot (selector to narrow); act with click/fill/press_key by uid or CSS selector - each reports the dialog/alert/URL change it caused." };`);

fs.writeFileSync(f, s);
console.log("patched", f);
