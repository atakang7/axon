// Talks to a tab through chrome.debugger: trusted input, screenshots, and keeping a
// background tab drawing without activating it.

const cdpAttached = new Set();
chrome.debugger?.onDetach?.addListener((src) => cdpAttached.delete(src.tabId));

chrome.debugger.onDetach.addListener((src) => { if (src.tabId) { cdpAttached.delete(src.tabId); screencasts.delete(src.tabId); } });

// Same trick as Claude in Chrome: a tiny screencast makes Chrome really render a
// background tab (like a tab you are looking at). Focus emulation alone is not
// enough; Gemini rejects sends from an unrendered tab ("something went wrong").
const screencasts = new Map();
chrome.debugger.onEvent.addListener((src, method, params) => {
  if (method === "Page.screencastFrame" && src.tabId) chrome.debugger.sendCommand({ tabId: src.tabId }, "Page.screencastFrameAck", { sessionId: params.sessionId }).catch(() => {});
});

async function keepRendering(tabId, ms = 15000) {
  const cur = screencasts.get(tabId);
  if (cur) clearTimeout(cur);
  else await cdp(tabId, "Page.startScreencast", { format: "jpeg", quality: 1, maxWidth: 16, maxHeight: 16, everyNthFrame: 30 });
  screencasts.set(tabId, setTimeout(() => { screencasts.delete(tabId); chrome.debugger.sendCommand({ tabId }, "Page.stopScreencast", {}).catch(() => {}); }, ms));
}

async function cdp(tabId, method, params = {}) {
  if (!cdpAttached.has(tabId)) {
    try { await chrome.debugger.attach({ tabId }, "1.3"); } catch (e) { if (!/already attached/i.test(String(e?.message))) throw e; }
    cdpAttached.add(tabId);
    try { await chrome.debugger.sendCommand({ tabId }, "Emulation.setFocusEmulationEnabled", { enabled: true }); } catch { /* ignore */ }
  }
  return chrome.debugger.sendCommand({ tabId }, method, params);
}

// Lightweight background wake pulse (NO requestAnimationFrame override — rAF timers can spin-lock Angular spinners!):
// Spoofs visibilityState='visible'/hidden=false and pulses scroll/focus events so virtualized streams flush cleanly.
async function wakeBackgroundPage(tabId) {
  // CDP focus emulation keeps the tab visible/focused/unthrottled without touching page JS.
  // Monkey-patching page globals (old path) trips site integrity checks (Gemini "encountered an error").
  try { await keepRendering(tabId); } catch { /* ignore */ }
  try { await cdp(tabId, "Page.setWebLifecycleState", { state: "active" }); return; } catch { /* fall back */ }
  try {
    await chrome.scripting.executeScript({
      target: { tabId },
      world: "MAIN",
      func: () => {
        if (!window.__axonWakeInstalled) {
          window.__axonWakeInstalled = true;
          try {
            Object.defineProperty(document, "hidden", { get: () => false, configurable: true });
            Object.defineProperty(document, "visibilityState", { get: () => "visible", configurable: true });
            Document.prototype.hasFocus = () => true;
          } catch { /* ignore */ }
        }
        if (!window.__axonRafInstalled) {
          window.__axonRafInstalled = true;
          try {
            const realHidden = () => { try { return Object.getOwnPropertyDescriptor(Document.prototype, "hidden").get.call(document); } catch { return false; } };
            const nativeRaf = window.requestAnimationFrame.bind(window);
            const nativeCaf = window.cancelAnimationFrame.bind(window);
            let seq = 1; const pending = new Map();
            const ch = new MessageChannel();
            let due = 0;
            ch.port1.onmessage = () => {
              if (!pending.size) { due = 0; return; }
              if (Date.now() < due) { ch.port2.postMessage(0); return; }
              const now = performance.now(); const cbs = [...pending.values()]; pending.clear(); due = 0;
              for (const cb of cbs) { try { cb(now); } catch (e) { setTimeout(() => { throw e; }); } }
            };
            window.requestAnimationFrame = (cb) => {
              if (!realHidden()) return nativeRaf(cb);
              const id = -(seq++); pending.set(id, cb);
              if (!due) { due = Date.now() + 16; ch.port2.postMessage(0); }
              return id;
            };
            window.cancelAnimationFrame = (id) => { if (id < 0) pending.delete(id); else nativeCaf(id); };
          } catch { /* ignore */ }
        }
        try {
          for (const sc of document.querySelectorAll("infinite-scroller, chat-window, .thread-scroll-container, [class*='scrollContainer-'], main")) {
            if (sc.scrollHeight > sc.clientHeight) sc.scrollTop = sc.scrollHeight;
            sc.dispatchEvent(new Event("scroll", { bubbles: true }));
          }
        } catch { /* ignore */ }
      },
    });
  } catch { /* ignore restricted pages */ }
}

// A tab Axon opens must behave as if a person opened it, without taking focus:
// rendered (screencast: visible, not throttled, media not deferred), focused
// (focus emulation, set on CDP attach) and user-activated (a CDP user gesture gives
// the document sticky activation, so autoplay is allowed). Activation is per
// document: prime again after each navigation commits.
async function primeTab(tabId) {
  try { await keepRendering(tabId, 30000); } catch { /* no debugger: nothing to do */ }
  try { await cdp(tabId, "Runtime.evaluate", { expression: "void 0", userGesture: true }); } catch { /* restricted page */ }
}
