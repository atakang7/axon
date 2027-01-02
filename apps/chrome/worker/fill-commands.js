// fill, fill_form and type_text: text fields, choices, dropdowns and autocompletes.

// Runs inside the page.
async function fillOnPage(items, submitKey) {
  // ---- Custom dropdowns / comboboxes / autocompletes: open, (type), pick matching option, verify. One call, no model round trips.
  const dqA = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; };
  const nzA = (t) => String(t || "").replace(/[‘’`]/g, "'").replace(/\s+/g, " ").trim().toLowerCase();
  const visA = (o) => { const r = o.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
  // Background tabs clamp setTimeout to ~1s; MessageChannel ticks are not clamped, so waits stay real-time.
  const sleep = (ms) => new Promise((r) => { const end = Date.now() + ms, ch = new MessageChannel(); ch.port1.onmessage = () => (Date.now() >= end ? r() : ch.port2.postMessage(0)); ch.port2.postMessage(0); });
  const realClick = (t) => {
    t.scrollIntoView({ block: "center" });
    const r = t.getBoundingClientRect();
    const o = { bubbles: true, cancelable: true, composed: true, view: window, clientX: r.x + r.width / 2, clientY: r.y + r.height / 2, button: 0 };
    t.dispatchEvent(new PointerEvent("pointerdown", { ...o, buttons: 1 })); t.dispatchEvent(new MouseEvent("mousedown", { ...o, buttons: 1, detail: 1 }));
    t.focus?.();
    t.dispatchEvent(new PointerEvent("pointerup", o)); t.dispatchEvent(new MouseEvent("mouseup", { ...o, detail: 1 })); t.dispatchEvent(new MouseEvent("click", { ...o, detail: 1 }));
  };
  const OPT_SEL = "[role=option],[role=menuitemradio],[role=menuitemcheckbox],[role=menuitem],[role=treeitem]";
  const isDropdown = (x) => x && !/^(SELECT|TEXTAREA)$/.test(x.tagName) && x.type !== "search" && !x.closest?.("[role=search],form[action*=search]") && x.matches?.("button[aria-haspopup],[role=combobox],[aria-haspopup=listbox],[aria-haspopup=true]:not(a),input[aria-autocomplete],input[list]");
  const findDropdownNear = (x) => { for (let p = x, i = 0; p && i < 5; p = p.parentElement, i++) { const d = [...(p.querySelectorAll?.("button[aria-haspopup],[role=combobox],input[aria-autocomplete]") || [])].filter(visA); if (dqA(p, "input:not([type=hidden]):not([type=radio]):not([type=checkbox]):not([aria-autocomplete]):not([role=combobox]),textarea").some(visA)) return null; if (d.length === 1 || (d.length && i < 2)) return d[0]; if (d.length > 1) return null; } return null; };
  const pickOption = async (el, val, setValFn) => {
    const want = nzA(val);
    const before = new Set(dqA(document, OPT_SEL));
    const L = (o) => nzA(o.innerText || o.getAttribute("aria-label") || o.textContent);
    const match = (pool) => pool.find((o) => L(o) === want) || pool.find((o) => L(o).startsWith(want)) || pool.find((o) => L(o).includes(want)) || pool.find((o) => want.includes(L(o)) && L(o).length > 2) || null;
    const pool = () => { const all = dqA(document, OPT_SEL).filter(visA); const fresh = all.filter((o) => !before.has(o)); return fresh.length ? fresh : all; };
    const typable = el.tagName === "INPUT" || el.isContentEditable;
    if (typable) { realClick(el); setValFn(el, val, false); } else realClick(el);
    let hit = null, typedInPopup = typable;
    for (const t0 = Date.now(); !hit && Date.now() - t0 < 2500; ) {
      await sleep(20);
      hit = match(pool());
      // Typed fields (dates, free text with suggestions) keep the typed value: stop waiting once the popup clearly holds no such option.
      if (!hit && typable && nzA(el.value || "").includes(want.slice(0, 18))) { const p = pool(); const dt = Date.now() - t0; if ((p.length && dt >= 300 && !p.some((o) => L(o).includes(want.slice(0, 3)))) || (!p.length && dt >= 800)) break; }
      if (!hit && !typedInPopup && Date.now() - t0 >= 250) {
        const a = document.activeElement;
        if (a && a !== el && a.tagName === "INPUT") { setValFn(a, val, false); typedInPopup = true; }
      }
    }
    if (hit) { realClick(hit); await sleep(40); }
    else if (typable || typedInPopup) {
      const a = document.activeElement || el;
      for (const ty of ["keydown", "keyup"]) a.dispatchEvent(new KeyboardEvent(ty, { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true }));
      await sleep(60);
    }
    // Verify: the control, or its field container (chips/pills), now shows the value.
    let box = el; for (let i = 0; i < 3 && box.parentElement; i++) box = box.parentElement;
    const shown = nzA((el.value || "") + " " + (el.innerText || "") + " " + (box.innerText || ""));
    const ok = shown.includes(want.slice(0, 18)) || (hit && shown.includes(L(hit).slice(0, 18)));
    if (el.getAttribute("aria-expanded") === "true") { (document.activeElement || el).dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", keyCode: 27, bubbles: true })); }
    const nm = nzA(el.getAttribute("aria-label") || el.name || el.id || "dropdown").slice(0, 30);
    return nm + "=" + JSON.stringify(hit ? L(hit).slice(0, 40) : val) + (ok ? "" : hit ? " (MISMATCH: option clicked but field does not show it)" : " (MISMATCH: no option matched; options: " + pool().slice(0, 8).map(L).map((s) => s.slice(0, 25)).join(" | ") + ")");
  };
  const setVal = (el, val, append) => {
    el.scrollIntoView({ block: "center" });
    el.focus();
    if (el.tagName === "SELECT") {
      const lv = val.trim().toLowerCase();
      const opt = [...el.options].find((o) => o.value === val) || [...el.options].find((o) => o.text.trim().toLowerCase() === lv) || [...el.options].find((o) => o.text.trim().toLowerCase().includes(lv));
      if (!opt) return false;
      el.value = opt.value;
      el.dispatchEvent(new Event("change", { bubbles: true }));
      return true;
    }
    if (el.tagName === "INPUT" || el.tagName === "TEXTAREA") {
      const proto = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
      const next = append ? (el.value || "") + val : val;
      // Type like a person (insertText fires beforeinput/input the way frameworks expect), then commit with blur.
      let typed = false;
      try {
        if (!append) el.select?.(); else { const n = (el.value || "").length; el.setSelectionRange?.(n, n); }
        typed = document.execCommand("insertText", false, append ? val : next) && el.value === next;
      } catch { typed = false; }
      if (!typed) {
        if (setter) setter.call(el, next);
        else el.value = next;
        el.dispatchEvent(new InputEvent("input", { bubbles: true, data: val, inputType: "insertText" }));
      }
      el.dispatchEvent(new Event("change", { bubbles: true }));
      if (el.getAttribute("role") !== "combobox" && !el.getAttribute("aria-autocomplete")) {
        el.dispatchEvent(new FocusEvent("blur", { bubbles: false })); el.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
      }
      return true;
    }
    if (el.isContentEditable) {
      if (!append) {
        const sel = window.getSelection();
        const range = document.createRange();
        range.selectNodeContents(el);
        sel.removeAllRanges();
        sel.addRange(range);
        document.execCommand("delete", false);
      }
      if (!document.execCommand("insertText", false, val)) {
        el.textContent = append ? (el.textContent || "") + val : val;
      }
      el.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: val }));
      return true;
    }
    return false;
  };
  let count = 0;
  let lastEl = null;
  const filled = [];
  for (const item of items) {
    let el = item.uid
      ? globalThis.__axonFind(item.uid)
      : document.activeElement;
    if (!el && item.uid) {
      // Choice questions: uid = question text, value = option text (radio/checkbox groups, incl. shadow DOM).
      const __dq2 = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; };
      const nz = (t) => String(t || "").replace(/\s+/g, " ").trim().toLowerCase();
      const q = nz(item.uid), want = nz(item.value);
      const groups = __dq2(document, "fieldset,[role=radiogroup],[role=group]").filter((g) => g.getBoundingClientRect().width > 0 && nz(g.querySelector("legend,[id$=title],span,label")?.innerText || g.getAttribute("aria-label") || g.innerText).includes(q.slice(0, 40)));
      for (const g of groups.sort((x, y) => x.innerText.length - y.innerText.length)) {
        const opts = [...g.querySelectorAll("input[type=radio],input[type=checkbox]")];
        const labOf = (i) => nz((i.id && g.querySelector('label[for="' + CSS.escape(i.id) + '"]')?.innerText) || i.closest("label")?.innerText || i.getAttribute("aria-label") || i.value);
        const hit = opts.find((i) => labOf(i) === want) || opts.find((i) => labOf(i).startsWith(want)) || opts.find((i) => labOf(i).includes(want));
        if (hit) { if (!hit.checked) { (hit.id && g.querySelector('label[for="' + CSS.escape(hit.id) + '"]') || hit).click(); } count++; lastEl = hit; filled.push(item.uid.slice(0, 30) + "=" + JSON.stringify(labOf(hit)) + (hit.checked ? "" : " (MISMATCH: not checked)")); el = "done"; break; }
      }
      if (el === "done") continue;
    }
    if (!el) { filled.push(`${String(item.uid || "(activeElement)").slice(0, 40)}: NOT FOUND`); continue; }
    // An option uid (radio/checkbox): value true/yes/option text = checked, false/no = unchecked.
    const opt = el.matches?.("input[type=radio],input[type=checkbox],[role=radio],[role=checkbox]") ? el : null;
    if (opt) {
      const on = !/^(false|no|0|off|unchecked)$/i.test(String(item.value ?? "true").trim());
      const isOn = () => opt.checked ?? opt.getAttribute("aria-checked") === "true";
      if (isOn() !== on) ((opt.labels && opt.labels[0]) || opt).click();
      if (isOn() !== on) opt.click();
      count++; lastEl = opt;
      const ot = ((opt.labels && opt.labels[0] && opt.labels[0].innerText) || opt.getAttribute("aria-label") || item.uid).replace(/\s+/g, " ").trim().slice(0, 30);
      filled.push(ot + (isOn() === on ? (on ? " checked" : " unchecked") : " (MISMATCH: did not toggle)"));
      continue;
    }
    {
      const dd = isDropdown(el) ? el : (!/^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) && !el.isContentEditable ? findDropdownNear(el) : null);
      if (dd && item.value != null && String(item.value).trim() && !item.append) {
        dd.setAttribute("data-cxf", String(filled.length));
        filled.push(await pickOption(dd, String(item.value), setVal)); count++; lastEl = dd; continue;
      }
    }
    const fillable = (x) => x && (/^(INPUT|TEXTAREA|SELECT)$/.test(x.tagName) || x.isContentEditable);
    let el2 = el;
    if (el2 && !fillable(el2)) {
      // A label/link matched; the target is the field it names (label[for], aria-labelledby, or a field whose label starts with the same text).
      const t = String(item.uid || "").replace(/\\"/g, '"').trim().toLowerCase();
      el2 = el2.control || el2.querySelector?.("input,textarea,select,[contenteditable=true]") ||
        [...document.querySelectorAll("input:not([type=hidden]),textarea,select,[contenteditable=true]")].filter((x) => x.getBoundingClientRect().width > 0)
          .find((x) => (x.getAttribute("aria-label") || x.placeholder || x.name || "").toLowerCase().startsWith(t)) || null;
    }
    if (!el2) {
      const fields = [...document.querySelectorAll("input:not([type=hidden]),textarea,select,[contenteditable=true]")].filter((x) => x.getBoundingClientRect().width > 0)
        .map((x) => JSON.stringify(x.getAttribute("aria-label") || x.placeholder || x.name || x.tagName.toLowerCase())).slice(0, 12).join(", ");
      filled.push(`${JSON.stringify(String(item.uid).slice(0, 40))}: NOT FOUND (visible fields: ${fields})`); continue;
    }
    if (setVal(el2, String(item.value ?? ""), Boolean(item.append))) {
      count++;
      lastEl = el2;
      const got = typeof el2.value === "string" ? el2.value : (el2.innerText || "");
      const optLabel = el2.tagName === "SELECT" && el2.selectedOptions && el2.selectedOptions[0] ? (el2.selectedOptions[0].text || "") : "";
      const wantLow = String(item.value ?? "").slice(0, 20).toLowerCase();
      const matchedVal = got.toLowerCase().includes(wantLow) || (optLabel && optLabel.toLowerCase().includes(wantLow));
      el2.setAttribute("data-cxf", String(filled.length));
      const nm = (el2.getAttribute("aria-label") || el2.getAttribute("name") || item.uid || el2.tagName).replace(/\s+/g, " ").slice(0, 30);
      const shownVal = optLabel && !got.toLowerCase().includes(wantLow) ? optLabel : got;
      filled.push(nm + "=" + JSON.stringify(shownVal.slice(0, 40)) + (matchedVal ? "" : " (MISMATCH: field did not take the value)"));
    }
  }
  if (submitKey && lastEl) {
    lastEl.dispatchEvent(new KeyboardEvent("keydown", { key: submitKey, code: submitKey, bubbles: true }));
    lastEl.dispatchEvent(new KeyboardEvent("keyup", { key: submitKey, code: submitKey, bubbles: true }));
    if (submitKey === "Enter" && lastEl.form) lastEl.form.requestSubmit?.();
  }
  if (!count) return { ok: false, error: "Nothing was filled." };
  const hasCombobox = !!document.querySelector("[data-cxf][role=combobox],[data-cxf][aria-autocomplete],[data-cxf][list]");
  if (!hasCombobox) {
    for (const e of document.querySelectorAll("[data-cxf]")) e.removeAttribute("data-cxf");
  }
  return { ok: true, count, filled, hasCombobox };
}

async function fillFields(params, { cmd, groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const fillBefore = await observeTab(tab.id);
  const fields = cmd === "fill_form" && Array.isArray(params.elements)
    ? params.elements
    : [{ uid: params.uid || "", value: cmd === "type_text" ? params.text : params.value, append: cmd === "type_text" }];
  await installFinder(tab.id);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    args: [fields, String(params.submitKey || "")],
    func: fillOnPage,
  });
  if (!res?.result?.ok) throw new Error(res?.result?.error || "Input failed");
  const fillAfter = await observeUntilChange(tab.id, fillBefore, 600, 60);
  const fchg = describeChange(fillBefore, fillAfter).replace(/ -> no visible change.*$/, "");
  const filled = res.result.filled || [];
  if (res.result.hasCombobox) {
    try {
      await new Promise((r) => setTimeout(r, 80));
      const [fin] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: () => [...document.querySelectorAll("[data-cxf]")].map((e) => { const i = +e.getAttribute("data-cxf"); e.removeAttribute("data-cxf"); return [i, typeof e.value === "string" ? e.value : (e.innerText || "")]; }) });
      for (const [i, v] of (fin && fin.result) || []) if (filled[i] && !filled[i].includes("=" + JSON.stringify(String(v).slice(0, 40)))) filled[i] = filled[i].replace(/ (MISMATCH[^)]*)$/, "") + " -> now " + JSON.stringify(String(v).slice(0, 40));
    } catch { /* page navigated */ }
  }
  return { text: `Filled ${res.result.count}: ${filled.join(", ")}${fchg}` };
}

Object.assign(commands, {
  fill: fillFields,
  fill_form: fillFields,
  type_text: fillFields,
});
