// Dialogs and trusted clicks.

async function armDialogs(tabId, mode) {
  try {
    await chrome.scripting.executeScript({ target: { tabId }, world: "MAIN", args: [mode || "accept"], func: (mode) => {
      window.__cxDlgMode = mode;
      if (window.__cxDlgArmed) return;
      window.__cxDlgArmed = true;
      const log = (kind, msg, ans) => { const a = JSON.parse(document.documentElement.getAttribute("data-cx-dialogs") || "[]"); a.push(kind + " " + JSON.stringify(String(msg ?? "").slice(0, 120)) + " -> " + ans); document.documentElement.setAttribute("data-cx-dialogs", JSON.stringify(a.slice(-5))); };
      window.alert = (m) => { log("alert", m, "OK"); };
      window.confirm = (m) => { const ok = window.__cxDlgMode !== "dismiss"; log("confirm", m, ok ? "accepted (OK)" : "dismissed (Cancel)"); return ok; };
      window.prompt = (m, d) => { const v = window.__cxDlgMode === "dismiss" ? null : (window.__cxDlgText ?? d ?? ""); log("prompt", m, v === null ? "dismissed" : "answered " + JSON.stringify(v)); return v; };
    } });
  } catch { /* restricted page */ }
}

async function takeDialogs(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => { const v = document.documentElement.getAttribute("data-cx-dialogs"); document.documentElement.removeAttribute("data-cx-dialogs"); return v ? JSON.parse(v) : []; } });
    return r && r.result && r.result.length ? " -> native dialog: " + r.result.join("; ") : "";
  } catch { return ""; }
}

// Trusted left click at the element's centre, sent through CDP like a real mouse (works
// in a background tab, gives user activation). Returns "trusted" only when the click
// event actually reached the element; otherwise "" so the caller falls back.
async function trustedClick(tabId, pt, dbl = false) {
  try {
    try { await keepRendering(tabId); } catch { /* render anyway */ }
    const ev = (type, clickCount) => cdp(tabId, "Input.dispatchMouseEvent", { type, x: pt.x, y: pt.y, button: type === "mouseMoved" ? "none" : "left", buttons: type === "mousePressed" ? 1 : 0, clickCount });
    await ev("mouseMoved", 0); await ev("mousePressed", 1); await ev("mouseReleased", 1);
    if (dbl) { await ev("mousePressed", 2); await ev("mouseReleased", 2); }
  } catch { /* debugger unavailable */ }
  const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => !!window.__cxGot }).catch(() => [null]);
  return r?.result ? "trusted" : "";
}

async function clickedState(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => {
      const e = window.__cxClickEl; if (!e || !e.isConnected) return null;
      const now = ["aria-label", "aria-pressed", "aria-checked", "aria-expanded", "aria-selected", "title"].map((a) => e.getAttribute(a) || "").join("|") + "|" + String(e.value ?? "") + String(e.checked ?? "") + "|" + (e.innerText || "").trim().slice(0, 40);
      const label = (e.getAttribute("aria-label") || e.innerText || e.value || "").trim().slice(0, 60);
      return { changed: now !== window.__cxClickState, now: label + (e.getAttribute("aria-pressed") ? ` (pressed=${e.getAttribute("aria-pressed")})` : "") + (e.getAttribute("aria-expanded") ? ` (expanded=${e.getAttribute("aria-expanded")})` : "") + (e.getAttribute("aria-checked") ? ` (checked=${e.getAttribute("aria-checked")})` : "") };
    } });
    return r?.result || null;
  } catch { return null; }
}
