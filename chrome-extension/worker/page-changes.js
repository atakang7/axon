// Compares a page before and after an action, so each result says what changed.

async function ensurePageTelemetry(tabId) {
  try {
    await chrome.scripting.executeScript({
      target: { tabId },
      world: "MAIN",
      func: () => {
        if (window.__axonTelemetry) return;
        const tel = { logs: [], requests: [] };
        window.__axonTelemetry = tel;
        for (const level of ["log", "info", "warn", "error"]) {
          const orig = console[level];
          console[level] = function (...args) {
            try {
              tel.logs.push({
                level,
                time: new Date().toISOString(),
                text: args.map((x) => (typeof x === "string" ? x : JSON.stringify(x))).join(" ").slice(0, 500),
              });
              if (tel.logs.length > 150) tel.logs.shift();
            } catch { /* ignore */ }
            return orig.apply(this, args);
          };
        }
        window.addEventListener("error", (e) => {
          tel.logs.push({ level: "error", time: new Date().toISOString(), text: String(e.message || e.error || "Page error") });
        });
        const origFetch = window.fetch;
        if (typeof origFetch === "function") {
          window.fetch = async function (...args) {
            const url = typeof args[0] === "string" ? args[0] : (args[0] && args[0].url) || "";
            const method = (args[1] && args[1].method) || "GET";
            try {
              const res = await origFetch.apply(this, args);
              tel.requests.push({ method, url: String(url).slice(0, 300), status: res.status });
              if (tel.requests.length > 150) tel.requests.shift();
              return res;
            } catch (err) {
              tel.requests.push({ method, url: String(url).slice(0, 300), status: "ERR", error: String(err) });
              throw err;
            }
          };
        }
      },
    });
  } catch { /* chrome:// or restricted page */ }
}

function __axonObserve() {
  const vis = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 1 && r.height > 1 && cs.visibility !== "hidden" && cs.display !== "none"; };
  const clean = (t) => String(t || "").replace(/[\u200e\u200f\u202a-\u202e]/g, "").replace(/\s+/g, " ").trim();
  const deepAll = (root, sel, out = []) => { for (const e of root.querySelectorAll(sel)) out.push(e); for (const n of root.querySelectorAll("*")) if (n.shadowRoot) deepAll(n.shadowRoot, sel, out); return out; };
  const dlgEls = deepAll(document, '[role="dialog"],[role="alertdialog"],[aria-modal="true"],dialog[open]').filter(vis);
  const dialogs = dlgEls.map((d) => clean(d.getAttribute("aria-label") || d.querySelector("h1,h2,h3,[role=heading]")?.innerText || d.innerText).slice(0, 60));
  const alerts = deepAll(document, '[role="alert"],[role="status"],[aria-live="assertive"],[aria-live="polite"]').filter(vis)
    .map((a) => clean(a.innerText)).filter(Boolean).map((t) => t.slice(0, 140));
  const scope = dlgEls[dlgEls.length - 1] || document.querySelector("main") || document.body;
  // What screen am I on: headings + progress inside the active region.
  const heads = deepAll(scope, "h1,h2,h3,legend,[role=heading]").filter(vis).map((h) => clean(h.innerText).slice(0, 60)).filter(Boolean).slice(0, 3);
  const prog = deepAll(scope, '[role=progressbar],progress').filter(vis).map((p) => p.getAttribute("aria-valuenow") || p.getAttribute("aria-valuetext") || p.value).filter((x) => x != null && x !== "").map(String)[0] || "";
  // Controls in the active region, by their human label.
  const labelOf = (el) => clean(el.getAttribute("aria-label") || (el.labels && el.labels[0] && el.labels[0].innerText) || el.innerText || el.getAttribute("placeholder") || el.getAttribute("name") || "").slice(0, 50);
  const ctrls = [...new Set(deepAll(scope, 'button,input:not([type=hidden]),textarea,select,[role=button],[role=radio],[role=checkbox],[role=combobox],[contenteditable=true]')
    .filter((el) => vis(el) || (el.labels && el.labels[0] && vis(el.labels[0]))).map(labelOf).filter(Boolean))].slice(0, 60);
  // Field-level problems the page shows (validation), wherever they are.
  const invalid = deepAll(scope, '[aria-invalid="true"]').slice(0, 5).map((el) => {
    const ids = (el.getAttribute("aria-errormessage") || el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
    const msg = ids.map((id) => clean(document.getElementById(id)?.innerText)).filter(Boolean).join(" ").slice(0, 100);
    return labelOf(el) + (msg ? ": " + msg : "");
  });
  // Inline validation text the page shows (often not marked up as an alert).
  const errRe = /\b(required|invalid|please (enter|select|choose|provide|fill|make)|must (be|have|contain)|is not valid|not allowed|try again|error)\b/i;
  const errEls = deepAll(scope, "span,div,p,small,li,label")
    .filter((e) => !e.firstElementChild && vis(e)).filter((e) => { const t = clean(e.innerText); return t && t.length <= 120 && errRe.test(t); });
  // Name the field each error belongs to: legend, or the first line of the nearest container with more text.
  const fieldOf = (e) => {
    const lg = e.closest("fieldset")?.querySelector("legend")?.innerText; if (lg) return clean(lg).slice(0, 60);
    const msg = clean(e.innerText);
    for (let n = e.parentElement, i = 0; n && i < 6; n = n.parentElement, i++) {
      const first = clean((n.innerText || "").split("\n").map((x) => x.trim()).find((x) => x && clean(x) !== msg) || "");
      if (first) return first.slice(0, 60);
    }
    return "";
  };
  const errs = [...new Set(errEls.map((e) => { const f = fieldOf(e); return (f ? f + " → " : "") + clean(e.innerText); }))].slice(0, 6);
  const errCount = errEls.length;
  // Open popups (listbox/menu), often portaled outside the active region.
  const pop = deepAll(document, '[role=listbox],[role=menu]').filter(vis).flatMap((l) => deepAll(l, '[role=option],[role=menuitem],[role=menuitemradio],[role=menuitemcheckbox]').filter(vis).map((o) => clean(o.innerText).slice(0, 40))).filter(Boolean).slice(0, 12);
  const lines = [...new Set(((document.body && document.body.innerText) || "").split(String.fromCharCode(10)).map((x) => x.trim()).filter((x) => x.length > 0 && x.length < 200))].slice(0, 2000);
  return { url: location.href, title: document.title, dialogs, alerts: [...new Set(alerts)].slice(0, 4), heads, prog, ctrls, invalid, errs, errCount, pop, lines };
}

async function observeTab(tabId) {
  try { const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: __axonObserve }); return r?.result || null; } catch { return null; }
}

async function observeAndQuietTab(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({
      target: { tabId },
      func: () => {
        if (!window.__cxMo) { window.__cxLast = Date.now(); window.__cxMo = new MutationObserver(() => { window.__cxLast = Date.now(); }); window.__cxMo.observe(document, { childList: true, subtree: true }); }
        const live = document.querySelectorAll("input:not([type=hidden]),textarea,[contenteditable=true],button,[role=button],a[href]").length;
        const a = document.activeElement;
        const vis = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 1 && r.height > 1 && cs.visibility !== "hidden" && cs.display !== "none"; };
        const vis0 = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
        const c = window.__cxClicked;
        const off = (e) => e && e.isConnected && (e.disabled || e.getAttribute("aria-disabled") === "true" || e.getAttribute("aria-busy") === "true");
        const busy = off(c) || !!(a && (a.disabled || a.getAttribute("aria-disabled") === "true" || a.getAttribute("aria-busy") === "true")) ||
          [...document.querySelectorAll('[aria-busy=true],[role=progressbar]:not([aria-valuenow]),[class*=spinner i],[class*=loading i],[id*=spinner i],[id*=loading i]')].some(vis0);
        const idle = Date.now() - window.__cxLast;
        const rendered = live >= 3 || (idle >= 250 && (live >= 1 || !!document.querySelector("frame,iframe") || ((document.body && document.body.innerText) || "").trim().length > 40)) ||
          (document.readyState === "complete" && idle >= 1500);
        const q = { ready: document.readyState !== "loading" && rendered, idle, busy };
        const clean = (t) => String(t || "").replace(/[\u200e\u200f\u202a-\u202e]/g, "").replace(/\s+/g, " ").trim();
        const deepAll = (root, sel, out = []) => { for (const e of root.querySelectorAll(sel)) out.push(e); for (const n of root.querySelectorAll("*")) if (n.shadowRoot) deepAll(n.shadowRoot, sel, out); return out; };
        const dlgEls = deepAll(document, '[role="dialog"],[role="alertdialog"],[aria-modal="true"],dialog[open]').filter(vis);
        const dialogs = dlgEls.map((d) => clean(d.getAttribute("aria-label") || d.querySelector("h1,h2,h3,[role=heading]")?.innerText || d.innerText).slice(0, 60));
        const alerts = deepAll(document, '[role="alert"],[role="status"],[aria-live="assertive"],[aria-live="polite"]').filter(vis)
          .map((a) => clean(a.innerText)).filter(Boolean).map((t) => t.slice(0, 140));
        const scope = dlgEls[dlgEls.length - 1] || document.querySelector("main") || document.body;
        const heads = deepAll(scope, "h1,h2,h3,legend,[role=heading]").filter(vis).map((h) => clean(h.innerText).slice(0, 60)).filter(Boolean).slice(0, 3);
        const prog = deepAll(scope, '[role=progressbar],progress').filter(vis).map((p) => p.getAttribute("aria-valuenow") || p.getAttribute("aria-valuetext") || p.value).filter((x) => x != null && x !== "").map(String)[0] || "";
        const labelOf = (el) => clean(el.getAttribute("aria-label") || (el.labels && el.labels[0] && el.labels[0].innerText) || el.innerText || el.getAttribute("placeholder") || el.getAttribute("name") || "").slice(0, 50);
        const ctrls = [...new Set(deepAll(scope, 'button,input:not([type=hidden]),textarea,select,[role=button],[role=radio],[role=checkbox],[role=combobox],[contenteditable=true]')
          .filter((el) => vis(el) || (el.labels && el.labels[0] && vis(el.labels[0]))).map(labelOf).filter(Boolean))].slice(0, 60);
        const invalid = deepAll(scope, '[aria-invalid="true"]').slice(0, 5).map((el) => {
          const ids = (el.getAttribute("aria-errormessage") || el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
          const msg = ids.map((id) => clean(document.getElementById(id)?.innerText)).filter(Boolean).join(" ").slice(0, 100);
          return labelOf(el) + (msg ? ": " + msg : "");
        });
        const errRe = /\b(required|invalid|please (enter|select|choose|provide|fill|make)|must (be|have|contain)|is not valid|not allowed|try again|error)\b/i;
        const errEls = deepAll(scope, "span,div,p,small,li,label")
          .filter((e) => !e.firstElementChild && vis(e)).filter((e) => { const t = clean(e.innerText); return t && t.length <= 120 && errRe.test(t); });
        const fieldOf = (e) => {
          const lg = e.closest("fieldset")?.querySelector("legend")?.innerText; if (lg) return clean(lg).slice(0, 60);
          const msg = clean(e.innerText);
          for (let n = e.parentElement, i = 0; n && i < 6; n = n.parentElement, i++) {
            const first = clean((n.innerText || "").split("\n").map((x) => x.trim()).find((x) => x && clean(x) !== msg) || "");
            if (first) return first.slice(0, 60);
          }
          return "";
        };
        const errs = [...new Set(errEls.map((e) => { const f = fieldOf(e); return (f ? f + " → " : "") + clean(e.innerText); }))].slice(0, 6);
        const errCount = errEls.length;
        const pop = deepAll(document, '[role=listbox],[role=menu]').filter(vis).flatMap((l) => deepAll(l, '[role=option],[role=menuitem],[role=menuitemradio],[role=menuitemcheckbox]').filter(vis).map((o) => clean(o.innerText).slice(0, 40))).filter(Boolean).slice(0, 12);
        const lines = [...new Set(((document.body && document.body.innerText) || "").split(String.fromCharCode(10)).map((x) => x.trim()).filter((x) => x.length > 0 && x.length < 200))].slice(0, 2000);
        return { q, obs: { url: location.href, title: document.title, dialogs, alerts: [...new Set(alerts)].slice(0, 4), heads, prog, ctrls, invalid, errs, errCount, pop, lines } };
      },
    });
    return r?.result || null;
  } catch { return null; }
}

async function observeUntilChange(tabId, before, maxMs = 1500, minNoChangeMs = 120) {
  const t0 = Date.now();
  let snap = await observeAndQuietTab(tabId);
  let after = snap?.obs || null;
  let q = snap?.q || null;
  while (Date.now() - t0 < maxMs) {
    const changed = after && !describeChange(before, after).includes("no visible change");
    let loading = false;
    try { loading = (await chrome.tabs.get(tabId)).status === "loading"; } catch { /* gone */ }
    if (loading) { await waitForTabComplete(tabId, 15000, true); after = (await observeTab(tabId)) || after; break; }
    if (q && q.ready && !q.busy && q.idle >= (changed ? 40 : 100) && (changed || Date.now() - t0 >= minNoChangeMs)) break;
    if (q && q.busy && Date.now() - t0 >= maxMs - 100) maxMs = Math.min(maxMs + 500, 6000);
    await new Promise((r) => setTimeout(r, 25));
    snap = await observeAndQuietTab(tabId);
    if (snap) { after = snap.obs; q = snap.q; }
  }
  if (!after) after = await observeTab(tabId);
  // Transient states ("Sending...", "Saving", "Loading") are not results: wait for the final message.
  const t1 = Date.now();
  while (Date.now() - t1 < 5000 && after && (after.alerts || []).some((x) => /(\.\.\.|…)\s*$|^(sending|saving|loading|processing)\b/i.test(x))) {
    await new Promise((r) => setTimeout(r, 80));
    after = (await observeTab(tabId)) || after;
  }
  return after;
}

function describeChange(before, after) {
  if (!after) return "";
  const out = [];
  const b = before || {};
  if (before && after.url !== before.url) out.push("URL -> " + after.url.slice(0, 120));
  const opened = after.dialogs.filter((d) => !(b.dialogs || []).includes(d));
  const closed = (b.dialogs || []).filter((d) => !after.dialogs.includes(d));
  if (opened.length) out.push("dialog opened: " + opened.map((d) => JSON.stringify(d)).join(", "));
  if (closed.length) out.push("dialog closed: " + closed.map((d) => JSON.stringify(d)).join(", "));
  const heads = after.heads || [];
  if (heads.join("|") !== (b.heads || []).join("|") && heads.length) out.push("screen now: " + heads.map((h) => JSON.stringify(h)).join(" / "));
  if ((after.prog || "") !== (b.prog || "") && after.prog) out.push("progress " + (b.prog || "?") + " -> " + after.prog);
  const bc = new Set(b.ctrls || []);
  const added = (after.ctrls || []).filter((c) => !bc.has(c));
  const removed = (b.ctrls || []).filter((c) => !(after.ctrls || []).includes(c));
  if (added.length) out.push("new controls: " + added.slice(0, 10).map((c) => JSON.stringify(c)).join(", ") + (added.length > 10 ? ` +${added.length - 10}` : ""));
  if (removed.length && !closed.length) out.push(removed.length + " controls gone");
  const newInv = (after.invalid || []).filter((x) => !(b.invalid || []).includes(x));
  if (newInv.length) out.push("FIELD ERRORS: " + newInv.map((x) => JSON.stringify(x)).join(" | "));
  else if ((after.invalid || []).length) out.push("still invalid: " + after.invalid.map((x) => JSON.stringify(x)).join(" | "));
  const newAlerts = after.alerts.filter((a) => !(b.alerts || []).includes(a));
  if (newAlerts.length) out.push("page says: " + newAlerts.map((a) => JSON.stringify(a)).join(" | "));
  if ((after.errs || []).length && (after.errCount || 0) >= (b.errCount || 0)) out.push("PAGE SHOWS ERRORS (" + after.errCount + "): " + after.errs.map((x) => JSON.stringify(x)).join(" | ") + " — fix these fields, then retry");
  if ((after.pop || []).length && (after.pop || []).join("|") !== (b.pop || []).join("|")) out.push("options open: " + after.pop.map((x) => JSON.stringify(x)).join(" | ") + " (next time pick in fill_form: {uid: field, value: option})");
  if (b.lines && after.lines) {
    const bl = new Set(b.lines); const said = out.join(" ");
    const nl = after.lines.filter((x) => !bl.has(x) && !said.includes(x.slice(0, 40))).slice(0, 3);
    if (nl.length) out.push("new text: " + nl.map((x) => JSON.stringify(x.slice(0, 100))).join(" | "));
    else if (b.lines.join("") !== after.lines.join("") && b.lines.length === after.lines.length) {
      const moved = after.lines.filter((x, i) => b.lines[i] !== x).slice(0, 6);
      if (moved.length) out.push("reordered, now: " + moved.map((x) => JSON.stringify(x.slice(0, 40))).join(", "));
    }
  }
  if (!out.length) out.push("no visible change (same screen, no new controls/alerts/errors)");
  return " -> " + out.join("; ");
}

const NO_CONTROLS_HINT = "\n(no controls on this page yet: if you expected some, it may be blank, blocked or still loading: wait_for one, else reload once, else go another way)";

async function withAutoSnapshot(text, change, params) {
  if (!/URL ->|dialog opened|dialog closed|screen now|new controls:/.test(change)) return { text };
  try {
    const unsettled = /PAGE NOT SETTLED/.test(text);
    const shoot = () => within(handleCommand("take_snapshot", { pageId: params.pageId, _skipPrep: true, _noRetry: true }), unsettled ? 1500 : 6000);
    let snap = await shoot();
    // A cold load can settle before the page has a title or any control: look once more (not on a page already known stuck).
    if (snap && !unsettled && !/\[e\d+\]/.test(String(snap.text || ""))) {
      await new Promise((r) => setTimeout(r, 1500)); snap = (await shoot()) || snap;
    }
    if (snap && !/\[e\d+\]/.test(String(snap.text || ""))) snap.text = String(snap.text || "") + NO_CONTROLS_HINT;
    if (!snap) return { text: text + "\n(page is heavy; auto-snapshot skipped — take_snapshot with selector if you need UIDs)" };
    if (String(snap.text || "").length > 7000) snap.text = String(snap.text).slice(0, 6000) + "\n...(truncated; take_snapshot with selector for more)";
    const body = String(snap?.text || "").split("\n").filter((l) => !/^PageId:/.test(l)).join("\n");
    return { text: text + "\n\nNow on page (fresh UIDs, no need to snapshot):\n" + body };
  } catch { return { text }; }
}
