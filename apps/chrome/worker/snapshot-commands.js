// take_snapshot and take_screenshot.

// Runs inside the page.
function snapshotPage(customSelector, full) {
  // Auto-scroll virtualized chat containers so latest messages hydrate!
  for (const sc of document.querySelectorAll(".thread-scroll-container, [class*='scrollContainer-'], chat-window")) {
    try { if (sc.scrollHeight > sc.clientHeight) sc.scrollTop = sc.scrollHeight; } catch { /* ignore */ }
  }
  const vis0 = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 1 && r.height > 1 && cs.visibility !== "hidden" && cs.display !== "none"; };
  const openDialogs = full ? [] : [...document.querySelectorAll('[role="dialog"],[role="alertdialog"],[aria-modal="true"],dialog[open]')].filter(vis0).filter((d) => d.querySelector("a[href],button,input,textarea,select,[role=button],[role=link],[tabindex]")); // an empty overlay must not hide the page
  const scopeEl = (customSelector && document.querySelector(customSelector)) || openDialogs[openDialogs.length - 1] || null;
  const maxEls = full ? 300 : 120;
  let skippedRows = 0;
  let seq = 1;
  const lines = [`PageId: ${0}`, `Title: ${document.title}`, `URL: ${location.href}`, (scopeEl ? "Scope: " + (customSelector || "open dialog") + " " + JSON.stringify((scopeEl.getAttribute("aria-label") || "").slice(0, 60)) + " (only this region listed; full:true for whole page)" : ""), "Interactive Elements:"];
  const selector = 'a[href], button, input, textarea, select, summary, [role="button"], [role="link"], [role="tab"], [role="menuitem"], [role="option"], [role="checkbox"], [role="radio"], [role="combobox"], [role="switch"], [role="textbox"], [contenteditable="true"]';

  const collectElements = (root, out = []) => {
    if (!root) return out;
    for (const el of root.querySelectorAll ? root.querySelectorAll(selector) : []) out.push(el);
    const all = root.querySelectorAll ? root.querySelectorAll("*") : [];
    for (const node of all) {
      if (node.shadowRoot) collectElements(node.shadowRoot, out);
    }
    return out;
  };

  const clearOldUids = (root) => {
    if (!root || !root.querySelectorAll) return;
    for (const old of root.querySelectorAll("[data-axon-uid]")) old.removeAttribute("data-axon-uid");
    for (const node of root.querySelectorAll("*")) if (node.shadowRoot) clearOldUids(node.shadowRoot);
  };
  clearOldUids(document);
  const els = collectElements(scopeEl || document);
  for (const el of els) {
    const lbl0 = el.labels && el.labels[0];
    const rect = el.getBoundingClientRect();
    const choice = /^(radio|checkbox)$/.test(el.type || "");
    // Styled radios/checkboxes hide the input behind their label: judge by the label.
    const box = (rect.width < 2 || rect.height < 2) && choice && lbl0 ? lbl0.getBoundingClientRect() : rect;
    if (box.width < 2 || box.height < 2) continue;
    const style = getComputedStyle(choice && lbl0 ? lbl0 : el);
    if (style.visibility === "hidden" || style.display === "none") continue;
    if (!full && !scopeEl && seq > 30 && (el.tagName === "A" || el.getAttribute("role") === "link") && (el.innerText || "").length > 60) { skippedRows++; continue; }
    const uid = "e" + (seq++);
    try { el.setAttribute("data-axon-uid", uid); } catch { /* ignore */ }
    const tag = el.getAttribute("role") || el.tagName.toLowerCase();
    // Option text: the nearest short text around the input (label, wrapper, or sibling).
    let optText = "";
    if (choice) {
      for (let n = lbl0 || el, i = 0; n && i < 4 && !optText; n = n.parentElement, i++) {
        const t = (n.innerText || "").trim();
        if (t && t.length <= 90) optText = t;
      }
    }
    const ariaQ = el.getAttribute("aria-label") || "";
    // Dropdowns: name the question they answer (labelledby, label[for], or the nearest wrapper's leading text).
    let ddQ = "";
    const isDDx = !choice && el.matches("button[aria-haspopup],[role=combobox],input[aria-autocomplete]");
    // Unlabelled text fields (only a placeholder or nothing): name the question from the nearest wrapper's leading text too.
    const noName = !choice && /^(INPUT|TEXTAREA)$/.test(el.tagName) && !ariaQ && !(el.labels && el.labels.length) && !el.getAttribute("aria-labelledby");
    if (isDDx || noName) {
      const lb = (el.getAttribute("aria-labelledby") || "").split(/\s+/).map((id) => id && document.getElementById(id)?.innerText || "").join(" ").trim();
      const own = (el.innerText || el.value || "").trim();
      ddQ = lb && lb !== own ? lb : (el.id && document.querySelector('label[for="' + CSS.escape(el.id) + '"]')?.innerText) || "";
      for (let n = el.parentElement, i = 0; n && i < 8 && !ddQ; n = n.parentElement, i++) {
        const first = (n.innerText || "").split("\n").map((s) => s.trim()).find((s) => s && s !== own);
        if (first && n.querySelectorAll("button[aria-haspopup],[role=combobox],input:not([type=hidden])").length <= 2) ddQ = first;
      }
      ddQ = (own && ddQ.endsWith(own) ? ddQ.slice(0, -own.length) : ddQ).trim().replace(/\s*\*$/, "").slice(0, 120);
    }
    const choiceQ = () => {
      const g = el.closest("[role=radiogroup],[role=group]");
      const byIds = (ids) => (ids || "").split(/\s+/).map((id) => id && document.getElementById(id)?.innerText || "").join(" ").trim();
      const q = el.closest("fieldset")?.querySelector("legend")?.innerText || g?.getAttribute("aria-label") || byIds(g?.getAttribute("aria-labelledby")) || (optText && ariaQ && !optText.toLowerCase().includes(ariaQ.toLowerCase()) && !ariaQ.toLowerCase().includes(optText.toLowerCase()) ? ariaQ : "");
      if (q || !/^(radio|checkbox)$/.test(el.type)) return q;
      // No labelled group: the question is the first non-option text line of the smallest ancestor holding the sibling options
      // (same-name radios; for checkboxes, the first ancestor with more than one checkbox).
      const named = el.type === "radio" && el.name ? document.querySelectorAll('input[type=radio][name="' + CSS.escape(el.name) + '"]') : null;
      const sib = named && named.length > 1 ? named : null;
      const kindSel = el.type === "radio" ? "input[type=radio]" : "input[type=checkbox]";
      for (let n = el.parentElement, i = 0; n && i < 6; n = n.parentElement, i++) {
        const opts0 = sib ? [...sib] : [...n.querySelectorAll(kindSel)];
        if (sib ? opts0.every((x) => n.contains(x)) && opts0.length > 1 : opts0.length > 1) {
          const sibs = opts0;
          const optTxt = sibs.map((x) => (x.labels?.[0]?.innerText || x.closest("label")?.innerText || x.getAttribute("aria-label") || "").trim()).join("\n");
          const line = (n.innerText || "").split("\n").map((t) => t.trim()).find((t) => t && !optTxt.includes(t));
          if (line) return line;
        }
      }
      return "";
    };
    const grp = choice ? choiceQ().replace(/\s*\*$/, "") : ddQ;
    const label = (
      optText ||
      el.getAttribute("aria-label") ||
      (lbl0 && lbl0.innerText) ||
      el.innerText ||
      el.getAttribute("placeholder") ||
      el.getAttribute("title") ||
      el.getAttribute("name") ||
      ""
    ).replace(/[‎‏‪-‮]/g, "").replace(/\s+/g, " ").trim().slice(0, 70);
    const rawVal = typeof el.value === "string" ? el.value : (el.isContentEditable ? el.innerText : "");
    const val = rawVal ? " value=" + JSON.stringify(rawVal.slice(0, 50)) : "";
    const href = el.tagName === "A" && el.getAttribute("href") ? ` -> ${el.getAttribute("href").slice(0, 80)}` : "";
    const tagX = choice ? el.type + (el.checked ? " (checked)" : "") : ddQ && isDDx ? "dropdown" : tag;
    const grpX = grp ? ` in ${JSON.stringify(grp.replace(/\s+/g, " ").trim().slice(0, 60))}` : "";
    lines.push(`  [${uid}] ${tagX}${label ? ` "${label}"` : ""}${choice ? "" : val}${grpX}${href}`);
    if (seq > maxEls) { lines.push("  ... (truncated at " + maxEls + "; use selector or full:true)"); break; }
  }
  if (skippedRows) lines.push("  ... +" + skippedRows + " long list-row links hidden (read them in Visible Content; full:true lists all)");

  // Direct text-node walker (immune to Chrome content-visibility:auto in background/virtualized tabs!)
  const deepText = (node) => {
    if (!node) return "";
    if (node.nodeType === Node.TEXT_NODE) return node.nodeValue || "";
    if (node.nodeType !== Node.ELEMENT_NODE && node.nodeType !== Node.DOCUMENT_FRAGMENT_NODE) return "";
    if (node.nodeType === Node.ELEMENT_NODE) {
      const tag = node.tagName;
      if (/^(SCRIPT|STYLE|NOSCRIPT|SVG|NAV|ASIDE)$/.test(tag)) return "";
      if (node.hidden || node.getAttribute("aria-hidden") === "true") return "";
      if (node.style && (node.style.display === "none" || node.style.visibility === "hidden")) return "";
      const cs = getComputedStyle(node);
      if (cs.display === "none" || cs.visibility === "hidden") return "";
    }
    let acc = "";
    if (node.shadowRoot) acc += deepText(node.shadowRoot) + "\n";
    for (const child of node.childNodes) acc += deepText(child);
    if (node.nodeType === Node.ELEMENT_NODE && /^(DIV|P|LI|H[1-6]|ARTICLE|SECTION|TR|BLOCKQUOTE|PRE|MESSAGE-CONTENT|MODEL-RESPONSE)$/.test(node.tagName)) {
      acc += "\n";
    }
    return acc;
  };

  const targetRoot = scopeEl ||
    document.querySelector("main, [role='main'], chat-window, .chat-history") ||
    document.body;
  const h1 = document.querySelector("h1");
  const h1Out = h1 && targetRoot !== document.body && !targetRoot.contains(h1) ? "# " + (h1.innerText || "").trim() + "\n" : "";
  const rawText = (h1Out + deepText(targetRoot)).replace(/[ \t]+/g, " ").replace(/\n{3,}/g, "\n\n").trim();
  let excerpt = rawText;
  const budget = full ? 6000 : 1800;
  if (rawText.length > budget) {
    excerpt = rawText.slice(0, Math.floor(budget * 0.7)) + "\n...[" + (rawText.length - budget) + " chars omitted; narrow with selector or full:true]...\n" + rawText.slice(-Math.floor(budget * 0.3));
  }
  if (excerpt) lines.push("", "Visible Content (Main):", excerpt);
  return lines.join("\n");
}

async function readSnapshot(params, { groupKey }) {
  const tab = params._skipPrep && params.pageId ? { id: Number(params.pageId), url: "" } : await resolveTargetTab(params, groupKey);
  if (!params._skipPrep) await within(ensurePageTelemetry(tab.id), 2000);
  const execRes = await within(chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [String(params.selector || ""), Boolean(params.full)],
    func: snapshotPage,
  }), 8000);
  if (!execRes) {
    return { text: `PageId: ${tab.id}\nURL: ${tab.url}\n(Tab renderer did not respond within 8s — if this is an audio/video stream or media page, call play_media(pageId=${tab.id}) to start playback with a user gesture, or switch to another tab.)` };
  }
  const res = execRes[0];
  return { text: (res?.result || `Page: ${tab.url}`).replace("PageId: 0", `PageId: ${tab.id}`) };
}

async function takeSnapshot(params, call) {
  if (params._noRetry) return readSnapshot(params, call);
  // Same rule as the auto-snapshot: an empty page gets one more look, then a recovery hint.
  let snap = await readSnapshot(params, call);
  if (snap && !/\[e\d+\]/.test(String(snap.text || ""))) {
    await new Promise((r) => setTimeout(r, 1500));
    snap = (await readSnapshot(params, call)) || snap;
    if (snap && !/\[e\d+\]/.test(String(snap.text || ""))) snap.text = String(snap.text || "") + NO_CONTROLS_HINT;
  }
  return snap;
}

async function takeScreenshot(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  // A background tab draws no frames, so a capture waits forever; the tiny screencast keeps it
  // drawing. Never use captureBeyondViewport here: it hangs on long pages and leaves the tab stuck.
  let lastErr = null;
  try {
    keepRendering(tab.id).catch(() => {}); // not awaited: on a busy page it answers late
    const shot = await Promise.race([
      cdp(tab.id, "Page.captureScreenshot", { format: "png" }),
      new Promise((_, rej) => setTimeout(() => rej(new Error("capture timed out after 8s")), 8000)),
    ]);
    if (shot?.data) return { dataUrl: "data:image/png;base64," + shot.data, url: tab.url, title: tab.title || "" };
  } catch (err) { lastErr = err; }
  // captureVisibleTab takes the tab in front: for any other tab it would send the user's own page.
  const now = await chrome.tabs.get(tab.id);
  if (now.active) {
    const dataUrl = await within(chrome.tabs.captureVisibleTab(tab.windowId, { format: "png" }), 3500);
    if (dataUrl) return { dataUrl, url: tab.url, title: tab.title || "" };
  }
  throw new Error(`Screenshot failed: ${lastErr?.message || "no image"}. Use take_snapshot instead.`);
}

Object.assign(commands, {
  take_snapshot: takeSnapshot,
  take_screenshot: takeScreenshot,
});
