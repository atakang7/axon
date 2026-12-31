// Commands that act on page elements: click, hover, drag, upload and keys.

// Puts the element finder in the page: a snapshot ref, a CSS selector, "text=…",
// ":has-text(…)" or plain visible text. click, drag and fill all resolve targets with it.
async function installFinder(tabId) {
  await chrome.scripting.executeScript({ target: { tabId }, func: defineFinder });
}

// Runs inside the page.
function defineFinder() {
  globalThis.__axonFind = (q) => {
    const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; }; q = String(q || "").replace(/\\"/g, '"').replace(/\\'/g, "'").trim();
    const byUid = __dq(document, '[data-axon-uid="' + q.replace(/"/g, "") + '"]')[0]; if (byUid) return byUid;
    const visible = (el) => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
    const norm = (t) => String(t || "").replace(/\s+/g, " ").trim().toLowerCase();
    const byText = (root, txt) => { txt = norm(txt); const c = [...__dq(root, 'button,a,[role=button],[role=link],[role=menuitem],[role=tab],input,select,textarea,label,[contenteditable=true],summary,option')].filter(visible);
      const strip = (t) => norm(t).replace(/\s*\*$|\s*\(?required\)?$/g, "").trim();
      const names = (el) => [el.getAttribute("aria-label"), el.innerText, el.value, el.placeholder, el.labels && el.labels[0] && el.labels[0].innerText, el.getAttribute("title"), el.getAttribute("name")].filter((t) => t && typeof t === "string").map(strip);
      const hit = c.find((el) => names(el).some((t) => t === txt)) || c.find((el) => names(el).some((t) => t.startsWith(txt))) || c.find((el) => names(el).some((t) => t.includes(txt)));
      if (hit || txt.length > 80) return hit || null;
      return [...__dq(root, "div,span,p,li,td")].filter((el) => visible(el) && !el.children.length && norm(el.textContent) === txt)[0] || null; };
    let m = q.match(/^(.*?):has-text\((["']?)(.*?)\2\)\s*$/);
    if (m) { const base = m[1].trim() || "*"; let roots; try { roots = [...__dq(document, base)]; } catch { roots = []; }
      const hit = roots.filter(visible).filter((el) => norm(el.innerText || el.value).includes(norm(m[3])));
      return hit.sort((a, b) => (a.innerText || "").length - (b.innerText || "").length)[0] || null; }
    m = q.match(/^text=(["']?)(.*)\1$/); if (m) return byText(document, m[2]);
    try { const el = __dq(document, q)[0]; if (el) return el; } catch {}
    const dlg = [...__dq(document, '[role=dialog],[aria-modal=true],dialog[open]')].filter(visible).pop();
    if (!/[\[\]#.>=:]/.test(q)) return (dlg && byText(dlg, q)) || byText(document, q);
    return null;
  };
}

// Runs inside the page.
function clickOnPage(uid, action, dbl, right, planTrusted) {
  const el = globalThis.__axonFind(uid);
  if (!el) return { ok: false, error: `Element ${uid} not found. Run take_snapshot first.` };
  el.scrollIntoView({ block: "center", inline: "center" });
  const rect = el.getBoundingClientRect();
  const cx = rect.left + rect.width / 2;
  const cy = rect.top + rect.height / 2;
  // Real clicks land on the innermost element under the pointer, with full pointer fields.
  // Only an element INSIDE el may stand in for it: events bubble up, so firing on an
  // ancestor (or an overlay) never reaches el's own handlers.
  const hitEl = document.elementFromPoint(cx, cy);
  const inside = !!hitEl && el.contains(hitEl);
  const tgt = inside ? hitEl : el;
  // The element's own state, so the result can tell "Play" -> "Pause" even outside <main>.
  const stateOf = (e) => ["aria-label", "aria-pressed", "aria-checked", "aria-expanded", "aria-selected", "title"].map((a) => e.getAttribute(a) || "").join("|") + "|" + String(e.value ?? "") + String(e.checked ?? "") + "|" + (e.innerText || "").trim().slice(0, 40);
  window.__cxClickEl = el; window.__cxClickState = stateOf(el); window.__cxGot = null;
  if (planTrusted && action === "click" && inside) {
    // A real (trusted) click comes from the browser via CDP: synthetic events from this
    // isolated world are ignored by press-handling widgets (Spotify's Play button).
    if (!window.__cxGotArmed) { window.__cxGotArmed = true; document.addEventListener("click", (e) => { const c = window.__cxClickEl; if (c && e.isTrusted && c.contains(e.target)) window.__cxGot = true; }, true); }
    window.__cxClicked = tgt.closest?.("button,[role=button],input,a") || el;
    const a = tgt.closest?.("a[href]") || el.closest?.("a[href]");
    const tw = a && (a.getAttribute("target") || "").toLowerCase();
    if (a && tw && !["_self", "_top", "_parent"].includes(tw) && /^https?:/.test(a.href)) { /* popup links keep the synthetic path below */ }
    else return { ok: true, tag: el.tagName.toLowerCase(), text: (el.innerText || "").trim().slice(0, 60), plan: { x: cx, y: cy } };
  }
  const base = { bubbles: true, cancelable: true, composed: true, view: window, clientX: cx, clientY: cy, screenX: cx, screenY: cy, button: 0 };
  const pe = (type, extra) => tgt.dispatchEvent(new PointerEvent(type, { ...base, pointerId: 1, pointerType: "mouse", isPrimary: true, ...extra }));
  const me = (type, extra) => tgt.dispatchEvent(new MouseEvent(type, { ...base, ...extra }));
  pe("pointerover"); me("mouseover"); pe("pointerenter", { bubbles: false }); me("mouseenter", { bubbles: false }); pe("pointermove"); me("mousemove");
  if (action === "hover") {
    const chain = []; for (let n = tgt; n && n.nodeType === 1; n = n.parentElement) chain.push(n);
    const shown = new Set(); const walk = (rules) => { for (const r of rules || []) { if (r.cssRules && !r.selectorText) { walk(r.cssRules); continue; } const st = r.selectorText; if (!st || !st.includes(":hover")) continue;
      for (const sel of st.split(",")) { const i = sel.indexOf(":hover"); if (i < 0) continue; const host = sel.slice(0, i).trim() || "*"; const rest = sel.slice(i + 6).trim();
        let h; try { h = chain.find((n) => n.matches(host)); } catch { continue; } if (!h) continue;
        let els = [h]; if (rest) { try { els = [...h.querySelectorAll(":scope " + rest)]; if (/^[+~]/.test(rest)) els = [...(h.parentElement || h).querySelectorAll(":scope > " + rest.replace(/^[+~]\s*/, ""))]; } catch { continue; } }
        for (const e of els.slice(0, 6)) { const cs = getComputedStyle(e); const hidden = cs.display === "none" || cs.visibility === "hidden" || +cs.opacity === 0 || e.getBoundingClientRect().height === 0; if (hidden) { const tx = (e.textContent || "").replace(/\s+/g, " ").trim(); if (tx) shown.add(tx.slice(0, 120)); } } } } };
    for (const sh of document.styleSheets) { try { walk(sh.cssRules); } catch { /* cross-origin sheet */ } }
    if (shown.size) return { ok: true, tag: el.tagName.toLowerCase(), text: (el.innerText || "").trim().slice(0, 60), reveals: [...shown].slice(0, 4) };
  }
  if (action === "click" && right) {
    pe("pointerdown", { button: 2, buttons: 2 }); me("mousedown", { button: 2, buttons: 2 });
    pe("pointerup", { button: 2, buttons: 0 }); me("mouseup", { button: 2, buttons: 0 });
    me("contextmenu", { button: 2, buttons: 0 });
    return { ok: true, tag: el.tagName.toLowerCase(), text: (el.innerText || "").trim().slice(0, 60) };
  }
  if (action === "click") {
    pe("pointerdown", { buttons: 1, detail: 1 });
    me("mousedown", { buttons: 1, detail: 1 });
    (tgt.closest?.("input,textarea,select,button,a,[tabindex]") || el).focus?.();
    window.__cxClicked = tgt.closest?.("button,[role=button],input,a") || el;
    pe("pointerup", { buttons: 0, detail: 1 });
    me("mouseup", { buttons: 0, detail: 1 });
    const live = me("click", { buttons: 0, detail: 1 });
    if (dbl) me("dblclick", { detail: 2 });
    const a = tgt.closest?.("a[href]") || el.closest?.("a[href]");
    const tw = a && (a.getAttribute("target") || "").toLowerCase();
    if (live && a && tw && !["_self", "_top", "_parent"].includes(tw) && /^https?:/.test(a.href)) return { ok: true, tag: el.tagName.toLowerCase(), text: (el.innerText || "").trim().slice(0, 60), popup: a.href };
  }
  const ctx = !right && !!(tgt.closest?.("[oncontextmenu]") || el.closest?.("[oncontextmenu]"));
  return { ok: true, tag: el.tagName.toLowerCase(), text: (el.innerText || "").trim().slice(0, 60), ctx };
}

async function clickOrHover(params, { cmd, groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const before = await observeTab(tab.id);
  if (cmd === "click") await armDialogs(tab.id, params.dialog);
  await installFinder(tab.id);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [String(params.uid || ""), cmd, Boolean(params.dblClick), params.button === "right", cmd === "click" && params.button !== "right" && params.trusted !== false],
    func: clickOnPage,
  });
  if (!res?.result?.ok) throw new Error(res?.result?.error || `${cmd} failed`);
  let how = "";
  if (res.result.plan) how = await trustedClick(tab.id, res.result.plan, Boolean(params.dblClick));
  if (res.result.popup) {
    await new Promise((r) => setTimeout(r, 200));
    let nt = (await chrome.tabs.query({})).find((t) => t.openerTabId === tab.id && [t.url, t.pendingUrl].includes(res.result.popup));
    if (!nt) nt = await chrome.tabs.create({ url: res.result.popup, openerTabId: tab.id, active: false, windowId: tab.windowId, index: tab.index + 1 });
    await adoptTab(await chrome.tabs.get(nt.id));
    await waitForTabComplete(nt.id, params.timeout || 15000, true);
    const t2 = await chrome.tabs.get(nt.id);
    const ob = await observeTab(nt.id);
    const hs = ob && ob.heads && ob.heads.length ? ` Page shows: ${ob.heads.map((h) => JSON.stringify(h)).join(" / ")}.` : "";
    return `Clicked [${params.uid}] (${res.result.tag}${res.result.text ? `: "${res.result.text}"` : ""}) -> opened NEW TAB pageId=${nt.id} "${t2.title || ""}" (${t2.url}); it is now the selected page.${hs} take_snapshot for more; select_page pageId=${tab.id} to go back.`;
  }
  if (cmd === "hover" && res.result.reveals) {
    const chg = " -> hover shows: " + res.result.reveals.map((x) => JSON.stringify(x)).join(" | ");
    return { text: `Hovered [${params.uid}] (${res.result.tag}${res.result.text ? `: "${res.result.text}"` : ""})${chg}` };
  }
  const after = await observeUntilChange(tab.id, before, cmd === "click" ? 1500 : 500, cmd === "click" ? 120 : 80);
  const dlg = cmd === "click" ? await takeDialogs(tab.id) : "";
  let chg = describeChange(before, after);
  if (cmd === "click") {
    // Verify on the element itself too: the page-level view only watches <main>.
    let el = await clickedState(tab.id);
    if (/no visible change/.test(chg) && el && !el.changed && how !== "trusted") {
      // The trusted click never reached the element, or synthetic events were ignored:
      // fall back once to the element's own activation (HTMLElement.click()).
      await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: () => { const e = window.__cxClickEl; if (e && e.isConnected) e.click(); } }).catch(() => {});
      const again = await observeUntilChange(tab.id, before, 1500, 120);
      chg = describeChange(before, again);
      el = (await clickedState(tab.id)) || el;
      how = "element.click()";
    }
    if (el && el.changed) chg = chg.replace(/ -> no visible change.*/, "") + ` -> element now: ${JSON.stringify(el.now)}`;
  }
  if (dlg) chg = dlg + chg.replace(/ -> no visible change.*/, "");
  if (res.result.ctx && /no visible change/.test(chg)) chg += " (this element has a right-click handler: click with button:\"right\")";
  if (res.result.reveals) chg = chg.replace(/ -> no visible change.*/, "") + " -> hover shows: " + res.result.reveals.map((x) => JSON.stringify(x)).join(" | ");
  const done = await withAutoSnapshot(`${cmd === "click" ? "Clicked" : "Hovered"} [${params.uid}] (${res.result.tag}${res.result.text ? `: "${res.result.text}"` : ""})${chg}`, chg, params);
  return cmd === "click" ? withMedia(done, tab.id) : done;
}

// Runs inside the page.
function dragOnPage(from, to) {
  const find = globalThis.__axonFind;
  const a = find(from), b = find(to);
  if (!a) return { ok: false, error: `Element ${from} not found. Run take_snapshot first.` };
  if (!b) return { ok: false, error: `Element ${to} not found. Run take_snapshot first.` };
  a.scrollIntoView({ block: "center" });
  const mid = (el) => { const r = el.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; };
  const o = (x, y, e) => ({ bubbles: true, cancelable: true, composed: true, view: window, clientX: x, clientY: y, screenX: x, screenY: y, ...e });
  const at = (x, y, fb) => { const h = document.elementFromPoint(x, y); return h || fb; };
  const pe = (el, t, x, y, e) => el.dispatchEvent(new PointerEvent(t, { ...o(x, y, e), pointerId: 1, pointerType: "mouse", isPrimary: true }));
  const me = (el, t, x, y, e) => el.dispatchEvent(new MouseEvent(t, o(x, y, e)));
  const src = a.closest("[draggable=true]") || a;
  const html5 = src.draggable === true || src.getAttribute("draggable") === "true";
  const dt = new DataTransfer();
  const de = (el, t, x, y) => el.dispatchEvent(new DragEvent(t, { ...o(x, y), dataTransfer: dt }));
  const [ax, ay] = mid(a);
  pe(a, "pointerover", ax, ay); me(a, "mouseover", ax, ay);
  pe(a, "pointerdown", ax, ay, { button: 0, buttons: 1 }); me(a, "mousedown", ax, ay, { button: 0, buttons: 1 });
  if (html5) de(src, "dragstart", ax, ay);
  const [bx, by] = mid(b);
  let last = null;
  for (let i = 1; i <= 10; i++) {
    const x = ax + (bx - ax) * i / 10, y = ay + (by - ay) * i / 10;
    const t = at(x, y, b);
    pe(t, "pointermove", x, y, { buttons: 1 }); me(t, "mousemove", x, y, { buttons: 1 });
    if (html5) { if (t !== last) de(t, "dragenter", x, y); de(t, "dragover", x, y); }
    last = t;
  }
  const t = at(bx, by, b); const drop = b.contains(t) ? t : b;
  if (html5) { de(drop, "drop", bx, by); de(src, "dragend", bx, by); }
  pe(drop, "pointerup", bx, by, { button: 0, buttons: 0 }); me(drop, "mouseup", bx, by, { button: 0, buttons: 0 });
  const name = (el) => (el.innerText || el.getAttribute("aria-label") || el.tagName).trim().slice(0, 40);
  return { ok: true, a: name(a), b: name(b) };
}

async function dragElement(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const before = await observeTab(tab.id);
  await armDialogs(tab.id, params.dialog);
  await installFinder(tab.id);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [String(params.from || ""), String(params.to || "")],
    func: dragOnPage,
  });
  if (!res?.result?.ok) throw new Error(res?.result?.error || "drag failed");
  const after = await observeUntilChange(tab.id, before);
  const dlg = await takeDialogs(tab.id);
  let chg = describeChange(before, after);
  if (dlg) chg = dlg + chg.replace(/ -> no visible change.*/, "");
  return withAutoSnapshot(`Dragged [${params.from}] (${JSON.stringify(res.result.a)}) onto [${params.to}] (${JSON.stringify(res.result.b)})${chg}`, chg, params);
}

// Runs inside the page.
function attachFileOnPage(uid, fileName, mime, b64) {
  const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; };
  const vis = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
  const dlg = __dq(document, '[role=dialog],[aria-modal=true],dialog[open]').filter(vis).pop();
  const root = dlg || document;
  let input = null;
  if (uid) {
    try { input = document.querySelector(uid); } catch {}
    if (!input) input = document.querySelector('[data-axon-uid="' + uid.replace(/"/g, "") + '"]');
    if (!input) {
      const t = uid.toLowerCase();
      const hit = [...root.querySelectorAll("button,label,a,[role=button],span,div")].filter(vis).find((e) => (e.getAttribute("aria-label") || e.innerText || "").trim().toLowerCase().startsWith(t));
      if (hit) input = hit.control || hit.querySelector("input[type=file]") || hit.closest("form,section,div")?.querySelector("input[type=file]");
    }
    if (input && input.type !== "file") input = input.querySelector?.("input[type=file]") || input.closest("form,section,div")?.querySelector("input[type=file]") || null;
  }
  if (!input) input = __dq(root, "input[type=file]")[0] || __dq(document, "input[type=file]")[0];
  if (!input) return { ok: false, error: "No file input found on the page." };
  const bin = atob(b64); const arr = new Uint8Array(bin.length); for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
  const dt = new DataTransfer(); dt.items.add(new File([arr], fileName, { type: mime }));
  input.files = dt.files;
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new Event("change", { bubbles: true }));
  return { ok: true, n: input.files.length, label: input.getAttribute("aria-label") || input.name || input.id || "file input" };
}

async function uploadFile(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const before = await observeTab(tab.id);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [String(params.uid || ""), params.fileName, params.mime, params.b64],
    func: attachFileOnPage,
  });
  if (!res?.result?.ok) throw new Error(res?.result?.error || ("Upload failed: " + (res?.error?.message || "page script error")));
  const after = await observeUntilChange(tab.id, before);
  return { text: `Attached ${params.fileName} to [${res.result.label}]${describeChange(before, after)}` };
}

// Runs inside the page.
function pressKeyOnPage(combo) {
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
  }
  const named = { Enter: 13, Tab: 9, Escape: 27, Backspace: 8, Delete: 46, Space: 32, " ": 32, ArrowLeft: 37, ArrowUp: 38, ArrowRight: 39, ArrowDown: 40, Home: 36, End: 35, PageUp: 33, PageDown: 34, Shift: 16, Control: 17, Alt: 18 };
  const kc = named[k] || (k.length === 1 ? k.toUpperCase().charCodeAt(0) : /^F\d+$/.test(k) ? 111 + Number(k.slice(1)) : 0);
  const code = k.length === 1 ? (/[a-z]/i.test(k) ? "Key" + k.toUpperCase() : /\d/.test(k) ? "Digit" + k : k === " " ? "Space" : k) : k;
  const evInit = { key: k === "Space" ? " " : k, code, keyCode: kc, which: kc, bubbles: true, cancelable: true };
  const txt0 = (document.body && document.body.innerText) || "";
  let notCancelled = target.dispatchEvent(new KeyboardEvent("keydown", evInit));
  if (notCancelled && (k.length === 1 || k === "Enter")) notCancelled = target.dispatchEvent(new KeyboardEvent("keypress", { ...evInit, charCode: k === "Enter" ? 13 : kc, keyCode: k === "Enter" ? 13 : k.charCodeAt(0), which: k === "Enter" ? 13 : k.charCodeAt(0) }));
  target.dispatchEvent(new KeyboardEvent("keyup", evInit));
  const seen0 = new Set(txt0.split("\n").map((l) => l.trim()));
  const shown = ((document.body && document.body.innerText) || "").split("\n").map((l) => l.trim()).filter((l) => l && !seen0.has(l)).slice(0, 3).join(" | ").slice(0, 200);
  const tag = (r) => shown ? r + "; page now shows: " + JSON.stringify(shown) : r;
  if (k === "Enter") {
    if (target.form && notCancelled) { target.form.requestSubmit?.(); return tag("form-submit"); }
    if (shown) return tag("dispatched");
    // Rich-text editors (Quill on Gemini, ProseMirror on Claude, Lexical) often require clicking Send
    if (target.isContentEditable || target.tagName === "TEXTAREA") {
      const sendBtn = document.querySelector("button.send-button:not([disabled]), button[data-testid='send-button']:not([disabled]), button[aria-label*='Send' i]:not([disabled])");
      if (sendBtn && notCancelled) { sendBtn.click(); return "clicked-send"; }
    }
  }
  return tag("dispatched");
}

async function pressKey(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const combo = String(params.key || "Enter");
  const before = await observeTab(tab.id);
  await armDialogs(tab.id, params.dialog);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [combo],
    func: pressKeyOnPage,
  });
  const after = await observeUntilChange(tab.id, before);
  let chg = describeChange(before, after);
  const dlg = await takeDialogs(tab.id);
  if (dlg) chg = dlg + chg.replace(/ -> no visible change.*/, "");
  // The key handlers already changed the page text: "no visible change" would contradict that.
  if (/page now shows/.test(res?.result || "")) chg = chg.replace(/ -> no visible change.*/, "");
  return withAutoSnapshot(`Pressed ${combo} (${res?.result || "ok"})${chg}`, chg, params);
}

Object.assign(commands, {
  click: clickOrHover,
  hover: clickOrHover,
  drag: dragElement,
  upload_file: uploadFile,
  press_key: pressKey,
});
