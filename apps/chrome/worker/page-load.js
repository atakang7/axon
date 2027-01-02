// Knows when a page has loaded and gone quiet.

// Requests in flight per tab, seen by the browser itself (every resource type, no page patching).
// Only the top document's own requests count: ads and widgets in iframes, images and fonts never block reading.
// A request open longer than 4s is a stream, long-poll or beacon: it never means "still loading".
const inflight = new Map();
const mainErrAt = new Map(); // tab -> when its last top-document request failed
const within = (p, ms, fb = null) => Promise.race([p, new Promise((r) => setTimeout(() => r(fb), ms))]);
const NET_IGNORE = new Set(["websocket", "ping", "csp_report", "media", "image", "font", "sub_frame"]);

try {
  const all = { urls: ["<all_urls>"] };
  chrome.webRequest.onBeforeRequest.addListener((d) => {
    if (d.tabId < 0 || (d.frameId !== 0 && d.type !== "main_frame") || NET_IGNORE.has(d.type)) return;
    let m = inflight.get(d.tabId); if (!m) inflight.set(d.tabId, (m = new Map()));
    m.set(d.requestId, d.type === "main_frame" ? -Date.now() : Date.now()); // negative = the document itself
  }, all);
  const end = (d) => { inflight.get(d.tabId)?.delete(d.requestId); };
  chrome.webRequest.onCompleted.addListener(end, all);
  chrome.webRequest.onErrorOccurred.addListener((d) => { end(d); if (d.type === "main_frame" && d.tabId >= 0) mainErrAt.set(d.tabId, Date.now()); }, all);
} catch { /* no webRequest permission: DOM signals only */ }

chrome.tabs.onRemoved.addListener((id) => inflight.delete(id));

// The main document request still open = the new page has not even arrived (no age limit).
function documentPending(tabId) {
  const m = inflight.get(tabId); if (!m) return false;
  for (const [id, t] of m) { if (t < 0) { if (Date.now() + t > 120000) m.delete(id); else return true; } }
  return false;
}

function loadingRequests(tabId) {
  const m = inflight.get(tabId); if (!m) return 0;
  const now = Date.now(); let n = 0;
  for (const [id, t] of m) { if (t < 0) continue; if (now - t > 60000) m.delete(id); else if (now - t < 4000) n++; }
  return n;
}

// The one wait every navigation uses. Hard gates first, then a settle on real signals:
//  1. the NEW document is the one loaded (created after the navigation started, not the old or blank page)
//  2. its HTML is parsed (readyState is not "loading")
//  3. settled: at most one request in flight (sites keep a tracker or poll going) and no DOM change
//     for 250ms, no visible spinner, something rendered
// At the cap it returns what was still busy, so the caller can wait_for the element it needs.
// Chrome's back/forward skips entries made without a user click (all of ours), so step the real history list.
async function stepHistory(tabId, dir) {
  try {
    const h = await cdp(tabId, "Page.getNavigationHistory", {});
    const e = h.entries[h.currentIndex + dir];
    if (!e) throw new Error(dir < 0 ? "No previous page in this tab's history." : "No next page in this tab's history.");
    await cdp(tabId, "Page.navigateToHistoryEntry", { entryId: e.id });
  } catch (err) {
    if (/history./.test(String(err.message))) throw err;
    await (dir < 0 ? chrome.tabs.goBack(tabId) : chrome.tabs.goForward(tabId));
  }
}

function stillLoadingNote(s) {
  if (!s || s.settled !== false) return "";
  // Tell the agent which stuck state this is and how to get out of it.
  const secs = Math.round(s.waitedMs / 1000);
  const state = s.documentPending ? "the server has not sent the page yet"
    : !s.href || /^about:blank/.test(s.href) ? "the page never started loading"
    : !s.ready ? "nothing has rendered yet"
    : s.busy ? "a loading spinner is still showing"
    : s.stillLoading ? `${s.stillLoading} requests still open` : "the page keeps changing";
  return `\nPAGE NOT SETTLED after ${secs}s: ${state}. It may still finish, or it may never load. Recover: ` +
    `wait_for the element you need (short timeout); if it does not come, navigate_page type=reload once; ` +
    `if it is still blank or spinning after that, the site is down or blocking you: stop and go another way.`;
}

async function settlePage(tabId, { since = 0, capMs = 12000, blankOk = false } = {}) {
  const t0 = Date.now(); let netQuiet = 0; let q = null; let net = 0;
  while (Date.now() - t0 < capMs) {
    q = await within(quietTab(tabId), Math.max(200, Math.min(1000, capMs - (Date.now() - t0))));
    net = loadingRequests(tabId);
    const now = Date.now();
    // An error page left from the previous navigation is not this one's result.
    if (q && q.errorPage && !documentPending(tabId) && ((mainErrAt.get(tabId) || 0) >= since || now - t0 > 3000)) return { ...q, settled: true, waitedMs: now - t0 };
    netQuiet = net > 1 ? 0 : (netQuiet || now);
    // A same-document or bfcache navigation keeps the old timeOrigin: after 2s, trust the URL instead.
    const pending = documentPending(tabId);
    const fresh = !pending && q && q.href && (blankOk || !/^about:blank/.test(q.href)) && (q.born >= since || now - t0 > 2000);
    const spinner = q && q.busy && now - t0 < 4000; // a "loading" class that never goes away must not block
    if (fresh && q.ready && !spinner && q.idle >= 250 && netQuiet && now - netQuiet >= 250) return { ...q, settled: true, waitedMs: now - t0 };
    await new Promise((r) => setTimeout(r, 50));
  }
  return { ...(q || {}), settled: false, waitedMs: Date.now() - t0, stillLoading: net, documentPending: documentPending(tabId) };
}

function waitForTabComplete(tabId, timeoutMs = 15000, navigated = false) {
  // Navigations settle on real signals; an untouched tab only needs its current load to finish.
  if (navigated) return settlePage(tabId, { since: Date.now() - 500, capMs: Math.min(timeoutMs, 12000) });
  return waitForLoadEvent(tabId, timeoutMs, navigated);
}

function waitForLoadEvent(tabId, timeoutMs = 15000, navigated = false) {
  return new Promise((resolve) => {
    let done = false;
    let sawLoading = !navigated;
    let poll = null;
    const finish = () => {
      if (done) return;
      done = true;
      chrome.tabs.onUpdated.removeListener(listener);
      clearTimeout(timer);
      clearTimeout(fallbackComplete);
      if (poll) clearInterval(poll);
      resolve();
    };
    const listener = (id, info) => {
      if (id !== tabId) return;
      if (info.status === "loading") sawLoading = true;
      if (info.status === "complete" && sawLoading) finish();
    };
    const timer = setTimeout(finish, timeoutMs);
    // If Chrome served an instant cached/same-origin navigation without emitting 'loading', check after 250ms
    const fallbackComplete = navigated ? setTimeout(() => {
      chrome.tabs.get(tabId).then((t) => { if (t && t.status === "complete") finish(); }).catch(finish);
    }, 250) : null;
    chrome.tabs.onUpdated.addListener(listener);
    poll = setInterval(async () => {
      if (done) return clearInterval(poll);
      if (navigated && !sawLoading) return;
      try {
        const t = await chrome.tabs.get(tabId);
        if (!t || !t.url || /^(about:blank|chrome:)/.test(t.url)) return;
        const q = await quietTab(tabId);
        if (q && (q.errorPage || (q.ready && q.idle >= 80 && !q.busy))) finish();
      } catch { /* not injectable yet */ }
    }, 50);
    if (!navigated) {
      chrome.tabs.get(tabId).then((t) => { if (t && t.status === "complete") finish(); }).catch(finish);
    }
  });
}

function __axonQuiet() {
  if (!window.__cxMo) { window.__cxLast = Date.now(); window.__cxMo = new MutationObserver(() => { window.__cxLast = Date.now(); }); window.__cxMo.observe(document, { childList: true, subtree: true }); }
  const live = document.querySelectorAll("input:not([type=hidden]),textarea,[contenteditable=true],button,[role=button],a[href]").length;
  const a = document.activeElement;
  const vis = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
  const c = window.__cxClicked;
  const off = (e) => e && e.isConnected && (e.disabled || e.getAttribute("aria-disabled") === "true" || e.getAttribute("aria-busy") === "true");
  const busy = off(c) || !!(a && (a.disabled || a.getAttribute("aria-disabled") === "true" || a.getAttribute("aria-busy") === "true")) ||
    [...document.querySelectorAll('[aria-busy=true],[role=progressbar]:not([aria-valuenow]),[class*=spinner i],[class*=loading i],[id*=spinner i],[id*=loading i]')].some(vis);
  const idle = Date.now() - window.__cxLast;
  const rendered = live >= 3 || (idle >= 250 && (live >= 1 || !!document.querySelector("frame,iframe") || ((document.body && document.body.innerText) || "").trim().length > 40)) ||
    (document.readyState === "complete" && idle >= 1500);
  return { ready: document.readyState !== "loading" && rendered, idle, busy, href: location.href, born: performance.timeOrigin };
}

async function quietTab(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: __axonQuiet });
    return r?.result || null;
  } catch (err) {
    const msg = String(err && err.message || err || "");
    if (/showing error page|chrome-error|Cannot access contents of the page|Cannot access a chrome:/i.test(msg)) {
      return { errorPage: true, error: msg };
    }
    return null;
  }
}

// Ready, not asleep: return as soon as the effect is visible and the DOM has settled; never a fixed sleep.
async function waitReady(tabId, capMs = 8000) {
  const t0 = Date.now();
  while (Date.now() - t0 < capMs) {
    const q = await quietTab(tabId);
    if (q && q.errorPage) return q;
    if (q && q.ready && q.idle >= 50) return q;
    await new Promise((r) => setTimeout(r, 25));
  }
  return null;
}
