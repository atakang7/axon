/* Cortex Browser Bridge — Manifest V3 Service Worker
 *
 * Uses ONLY standard Chrome Extension APIs (tabs, tabGroups, scripting, storage, alarms).
 * Uses chrome.debugger (like Claude in Chrome) only for trusted input and
 * screenshots in background tabs, so it never activates tabs or steals focus.
 * Strictly isolates all agent tabs inside named Chrome Tab Groups ("Cortex" / "Cortex · Mentor")
 * and refuses access to personal tabs outside those groups.
 */

importScripts("brother-tab.js"); // the shared brother tab: lock, sidebar, send

const HUB_WS_URL = "ws://127.0.0.1:19335/extension";
let ws = null;
let connecting = false;
let keepaliveTimer = null;

// Serializes brief tab-group creation & focus-sensitive prompt injection so
// 3-judge parallel fan-out (ChatGPT + Claude + Gemini) never steals focus from
// each other mid-paste, while all 3 stream responses 100% in parallel!
let uiMutex = Promise.resolve();
// Agent groups: the shared "Axon" group (and legacy "Cortex*" groups).
function isAgentGroupTitle(t) { return t === "Axon" || String(t || "").startsWith("Cortex"); }

// Tab-strip edits fail while the user drags a tab; retry instead of failing the agent.
async function retryTabEdit(fn) {
  for (let i = 0; ; i++) {
    try { return await fn(); } catch (e) {
      if (i >= 10 || !/cannot be edited|dragging/i.test(String(e && e.message))) throw e;
      await new Promise((r) => setTimeout(r, 200));
    }
  }
}

// Per-tab lock: background CDP ops on different tabs run in parallel.
const keyLocks = new Map();
function withKeyLock(key, fn) {
  const prev = keyLocks.get(key) || Promise.resolve();
  const next = prev.then(fn, fn);
  const tail = next.catch(() => {});
  keyLocks.set(key, tail);
  tail.then(() => { if (keyLocks.get(key) === tail) keyLocks.delete(key); });
  return next;
}

function withUiLock(fn) {
  const next = uiMutex.then(fn, fn);
  uiMutex = next.catch(() => {});
  return next;
}

// sessionState persisted in chrome.storage.session so MV3 service worker restarts
// never lose track of owned tabs, groups, or selected tab per session.
let stateLoaded = false;
const mem = {
  groups: {},          // groupKey -> groupId (number)
  ownedTabs: {},       // tabId (string) -> { groupKey, createdAt }
  selectedTab: {},     // groupKey -> tabId (number)
  userActive: {},      // windowId (string) -> last non-Cortex active tabId (number)
  councilWindowId: 0,  // dedicated unfocused Chrome window for Cortex · Council so active-tab wake never touches personal tabs
};

async function seedUserActive() {
  try {
    const groups = await chrome.tabGroups.query({}).catch(() => []);
    const cortexGroupIds = new Set(groups.filter((g) => g && g.title && isAgentGroupTitle(g.title)).map((g) => g.id));
    const activeTabs = await chrome.tabs.query({ active: true });
    let changed = false;
    for (const t of activeTabs) {
      const isCortex = Boolean(mem.ownedTabs[String(t.id)]) ||
        (typeof t.groupId === "number" && cortexGroupIds.has(t.groupId)) ||
        (t.openerTabId && Boolean(mem.ownedTabs[String(t.openerTabId)]));
      if (!isCortex && mem.userActive[String(t.windowId)] !== t.id) {
        mem.userActive[String(t.windowId)] = t.id;
        changed = true;
      }
    }
    if (changed) await saveState();
  } catch { /* ignore */ }
}

async function loadState() {
  if (stateLoaded) return;
  try {
    const stored = await chrome.storage.local.get(["groups", "ownedTabs", "selectedTab", "userActive", "councilWindowId"]);
    if (stored.groups) Object.assign(mem.groups, stored.groups);
    if (stored.ownedTabs) Object.assign(mem.ownedTabs, stored.ownedTabs);
    if (stored.selectedTab) Object.assign(mem.selectedTab, stored.selectedTab);
    if (stored.userActive) Object.assign(mem.userActive, stored.userActive);
    if (stored.councilWindowId) mem.councilWindowId = Number(stored.councilWindowId) || 0;
  } catch { /* ignore */ }
  stateLoaded = true;
  await seedUserActive();
}

async function saveState() {
  try {
    await chrome.storage.local.set({
      groups: mem.groups,
      ownedTabs: mem.ownedTabs,
      selectedTab: mem.selectedTab,
      userActive: mem.userActive,
      councilWindowId: mem.councilWindowId || 0,
    });
  } catch { /* ignore */ }
}

// Ownership: an axon session (owner tag) holds a lease it renews every 10 s.
// A lapsed lease (axon killed, hub gone) closes all of that owner's tabs.
const LEASE_MS = 30000;
const leases = {}; // owner tag -> last renew ms
const ownerOf = (key) => String(key || "").split(":").pop();
async function closeOwnerTabs(owner) {
  await loadState();
  const ids = Object.entries(mem.ownedTabs).filter(([, t]) => ownerOf(t.groupKey) === owner).map(([id]) => Number(id));
  for (const id of ids) { noteClose(id, "lease lapsed: " + owner); try { await retryTabEdit(() => chrome.tabs.remove(id)); } catch { /* gone */ } delete mem.ownedTabs[String(id)]; }
  delete leases[owner];
  await chrome.storage.local.set({ leases }).catch(() => {});
  await saveState();
  return ids;
}
const unleasedSince = {};
async function sweepLeases() {
  const now = Date.now();
  for (const [owner, at] of Object.entries(leases)) if (now - at > LEASE_MS) await closeOwnerTabs(owner);
  // agent tabs whose owner never took a lease (killed before its first heartbeat, older builds)
  await loadState();
  const owners = new Set(Object.values(mem.ownedTabs).filter((t) => /^(axon|cortex)-(brother|council|surf):/.test(t.groupKey || "")).map((t) => ownerOf(t.groupKey)));
  for (const o of owners) {
    if (leases[o]) { delete unleasedSince[o]; continue; }
    unleasedSince[o] = unleasedSince[o] || now;
    if (now - unleasedSince[o] > LEASE_MS) { delete unleasedSince[o]; await closeOwnerTabs(o); }
  }
}
// Worker start (also after a Chrome restart): owners whose lease lapsed are dead.
chrome.storage.local.get(["leases"]).then((s) => { Object.assign(leases, s.leases || {}); return sweepLeases(); }).catch(() => {});
setInterval(() => { sweepLeases().catch(() => {}); sweepBrotherTab().catch(() => {}); }, 10000);

// Close events, pushed to the bridge through a long poll.
const closeWaiters = new Set();
chrome.tabs.onRemoved.addListener((tabId) => {
  for (const w of [...closeWaiters]) if (w.ids.has(tabId)) w.done(tabId);
});

chrome.tabs.onRemoved.addListener(async (tabId) => {
  await loadState();
  if (mem.ownedTabs[String(tabId)]) {
    delete mem.ownedTabs[String(tabId)];
    for (const [k, sel] of Object.entries(mem.selectedTab)) {
      if (sel === tabId) delete mem.selectedTab[k];
    }
    await saveState();
  }
});

// ---------------------------------------------------------------------------
// Tab Group Sandbox Isolation
// ---------------------------------------------------------------------------

// The ONLY way Cortex closes a tab: it must be inside a Cortex-titled group right now.
// Saved ids go stale (Chrome reuses tab ids), so ownership records alone never justify closing.
const closeLog = [];
function noteClose(id, why) { closeLog.push({ at: Date.now(), id, why: why || (new Error().stack || "").split("\n").slice(2, 5).map((l) => l.trim()).join(" < ") }); if (closeLog.length > 50) closeLog.shift(); }
async function safeRemove(tabId) {
  const id = Number(tabId);
  noteClose(id);
  const t = await chrome.tabs.get(id);
  if (typeof t.groupId !== "number" || t.groupId < 0) throw new Error(`refusing to close tab ${id}: not in a Cortex group`);
  const g = await chrome.tabGroups.get(t.groupId);
  if (!g || !g.title || !isAgentGroupTitle(g.title)) throw new Error(`refusing to close tab ${id}: not in a Cortex group`);
  return chrome.tabs.remove(id);
}

async function getTargetWindowId() {
  await loadState();
  // Jail: every Cortex tab lives in one home window, inside its own group.
  if (mem.councilWindowId) {
    try { await chrome.windows.get(mem.councilWindowId); return mem.councilWindowId; } catch { mem.councilWindowId = 0; }
  }
  try {
    for (const g of await chrome.tabGroups.query({})) {
      if (g.title && isAgentGroupTitle(g.title)) { mem.councilWindowId = g.windowId; await saveState(); return g.windowId; }
    }
  } catch { /* none */ }
  const home = await getUserWindowId();
  mem.councilWindowId = home; await saveState();
  return home;
}

async function getUserWindowId() {
  try {
    const win = await chrome.windows.getLastFocused({ windowTypes: ["normal"] });
    if (win && win.id && win.id !== mem.councilWindowId) return win.id;
  } catch { /* fallback */ }
  const wins = await chrome.windows.getAll({ windowTypes: ["normal"] });
  const nonCouncil = wins.find((w) => w.id !== mem.councilWindowId);
  if (nonCouncil) return nonCouncil.id;
  if (wins.length) return wins[0].id;
  const created = await chrome.windows.create({ focused: false });
  return created.id;
}

// Never steal the user's screen: remember the user's own active tab per window; when a Cortex tab
// spawns a new tab (target=_blank, "Apply on company website") Chrome activates it, so put the user back
// and adopt the new tab silently into the Cortex group.
async function restoreUserTab(windowId, avoidTabId) {
  const back = mem.userActive[String(windowId)];
  if (!back || back === avoidTabId) return;
  try {
    await chrome.tabs.update(back, { active: true });
  } catch {
    delete mem.userActive[String(windowId)];
  }
}

chrome.tabs.onActivated.addListener(async ({ tabId, windowId }) => {
  await loadState();
  let tab = null;
  try { tab = await chrome.tabs.get(tabId); } catch { return; }
  const spawnedByCortex = Boolean(tab.openerTabId && mem.ownedTabs[String(tab.openerTabId)]);
  if (spawnedByCortex && !mem.ownedTabs[String(tabId)]) {
    // Chrome activated a popup/target=_blank tab before adoptTab finished: bounce user back immediately.
    await restoreUserTab(windowId, tabId);
    return;
  }
  let inCortexGroup = false;
  if (typeof tab.groupId === "number" && tab.groupId >= 0) {
    try {
      const g = await chrome.tabGroups.get(tab.groupId);
      inCortexGroup = Boolean(g && g.title && isAgentGroupTitle(g.title));
    } catch { /* ignore */ }
  }
  if (!mem.ownedTabs[String(tabId)] && !inCortexGroup) {
    if (mem.userActive[String(windowId)] !== tabId) {
      mem.userActive[String(windowId)] = tabId;
      await saveState();
    }
  }
});
chrome.tabs.onCreated.addListener((tab) => { adoptTab(tab); });
// Idempotent: the listener and the click that opened the tab may both call it.
async function adoptTab(tab) {
  await loadState();
  if (!tab.openerTabId || !mem.ownedTabs[String(tab.openerTabId)]) return;
  if (mem.ownedTabs[String(tab.id)] && mem.selectedTab[mem.ownedTabs[String(tab.id)].groupKey] === tab.id) return;
  const gk = mem.ownedTabs[String(tab.openerTabId)].groupKey || "cortex-surf";
  mem.ownedTabs[String(tab.id)] = { groupKey: gk, createdAt: Date.now(), label: mem.ownedTabs[String(tab.openerTabId)].label || "" };
  mem.selectedTab[gk] = tab.id; mem.selectedTab.__last = tab.id;
  await saveState();
  // Restore the user's active tab FIRST before grouping/trimming so focus never lingers on the new tab.
  let isActive = Boolean(tab.active);
  if (!isActive) {
    try { isActive = Boolean((await chrome.tabs.get(tab.id)).active); } catch { /* ignore */ }
  }
  if (isActive) await restoreUserTab(tab.windowId, tab.id);
  try { const og = (await chrome.tabs.get(tab.openerTabId)).groupId; if (og > -1) await chrome.tabs.group({ groupId: og, tabIds: [tab.id] }); } catch { /* ignore */ }
  await trimTabs(gk, tab.id);
}

async function isOwnedTab(tabId) {
  await loadState();
  if (mem.ownedTabs[String(tabId)]) return true;
  try {
    const tab = await chrome.tabs.get(tabId);
    if (tab && typeof tab.groupId === "number" && tab.groupId >= 0) {
      const grp = await chrome.tabGroups.get(tab.groupId);
      if (grp && grp.title && isAgentGroupTitle(grp.title)) {
        const key = Object.keys(mem.groups).find((k) => mem.groups[k] === tab.groupId) || grp.title;
        mem.ownedTabs[String(tabId)] = { groupKey: key, createdAt: Date.now() };
        await saveState();
        return true;
      }
    }
  } catch { /* tab gone */ }
  return false;
}

async function assertOwnedTab(tabId, groupKey = "") {
  if (!(await isOwnedTab(tabId))) {
    throw new Error(`Tab ${tabId} is outside Cortex's isolated Tab Group and cannot be accessed.`);
  }
  const owner = mem.ownedTabs[String(tabId)];
  if (groupKey && owner && owner.groupKey && owner.groupKey !== groupKey) {
    throw new Error(`Tab ${tabId} belongs to another Cortex session and cannot be accessed; use your own pages.`);
  }
  return await chrome.tabs.get(tabId);
}

// Every axon session shares one Chrome group; ownedTabs[id].groupKey still
// names the session that owns the tab, and its label marks the tab's title.
const SHARED_GROUP_KEY = "axon";
const SHARED_GROUP_TITLE = "Axon";
const SHARED_GROUP_COLOR = "purple";

async function putTabInGroup(tabId, ownerKey, _title, _color, collapsed = false, label = "") {
  await loadState();
  const groupKey = SHARED_GROUP_KEY, groupTitle = SHARED_GROUP_TITLE, groupColor = SHARED_GROUP_COLOR;
  let groupId = mem.groups[groupKey];
  if (typeof groupId === "number") {
    try {
      await chrome.tabGroups.get(groupId);
    } catch {
      groupId = undefined;
      delete mem.groups[groupKey];
    }
  }
  if (typeof groupId !== "number") {
    // Also check if an existing tab group in Chrome already has this exact title
    try {
      const existing = await chrome.tabGroups.query({ title: groupTitle });
      if (existing && existing.length) groupId = existing[0].id;
    } catch { /* ignore */ }
  }
  const tab = await chrome.tabs.get(tabId);
  // Never pull a tab into a group in another window (that moves it into the user's window).
  if (typeof groupId === "number") { try { const g = await chrome.tabGroups.get(groupId); if (g.windowId !== tab.windowId) { const same = (await chrome.tabGroups.query({ title: groupTitle, windowId: tab.windowId }))[0]; groupId = same ? same.id : undefined; } } catch { groupId = undefined; } }
  const isNewGroup = typeof groupId !== "number";
  const newGroupId = await retryTabEdit(() => chrome.tabs.group(
    !isNewGroup
      ? { groupId, tabIds: [tabId] }
      : { createProperties: { windowId: tab.windowId }, tabIds: [tabId] }
  ));
  const groupUpdate = {
    title: groupTitle,
    color: groupColor || "orange",
  };
  if (isNewGroup) groupUpdate.collapsed = Boolean(collapsed);
  await retryTabEdit(() => chrome.tabGroups.update(newGroupId, groupUpdate));
  mem.groups[groupKey] = newGroupId;
  const prev = mem.ownedTabs[String(tabId)];
  mem.ownedTabs[String(tabId)] = { groupKey: ownerKey, createdAt: Date.now(), label: label || (prev && prev.groupKey === ownerKey ? prev.label || "" : "") };
  await saveState();
  labelTab(tabId);
  return newGroupId;
}

// Chrome has no per-tab name, so the label goes in front of the page title and
// a MutationObserver keeps it there when the site rewrites the title.
async function labelTab(tabId) {
  const o = mem.ownedTabs[String(tabId)];
  if (!o || !o.label) return;
  try {
    await chrome.scripting.executeScript({
      target: { tabId: Number(tabId) },
      args: [`[${o.label}] `],
      func: (prefix) => {
        const apply = () => {
          const cur = document.title || "";
          if (cur.startsWith(prefix)) return;
          document.title = prefix + cur.replace(/^\[[^\]]*\]\s*/, "");
        };
        // Kept on the page itself: after an extension reload the old watcher still
        // runs, and two watchers with different labels would rewrite the title forever.
        document.documentElement.setAttribute("data-cx-label", prefix);
        apply();
        if (window.__cxLabelObs) return;
        const obs = new MutationObserver(() => { const p = document.documentElement.getAttribute("data-cx-label"); if (p) { if (!(document.title || "").startsWith(p)) document.title = p + (document.title || "").replace(/^\[[^\]]*\]\s*/, ""); } });
        window.__cxLabelObs = obs;
        obs.observe(document.head || document.documentElement, { childList: true, characterData: true, subtree: true });
      },
    });
  } catch { /* chrome:// and other closed pages */ }
}
chrome.tabs.onUpdated.addListener(async (tabId, info) => {
  if (info.status !== "complete") return;
  await loadState();
  if (mem.ownedTabs[String(tabId)]?.label) labelTab(tabId);
});

async function createGroupedTab({ groupKey, groupTitle, groupColor, url, collapsed = false, windowId: explicitWindowId, label = "" }) {
  const windowId = explicitWindowId || await getTargetWindowId();
  // Never steal focus from the user's active tab when creating an agent tab.
  const tab = await chrome.tabs.create({ windowId, url: url || "about:blank", active: false });
  await putTabInGroup(tab.id, groupKey, groupTitle, groupColor, collapsed, label);
  mem.selectedTab[groupKey] = tab.id;
  mem.selectedTab.__last = tab.id;
  await saveState();
  await trimTabs(groupKey, tab.id);
  return tab;
}

// Tabs are a shared resource: keep at most MAX_TABS Cortex tabs per group, closing the least recently used.
const MAX_TABS = 3;
const tabUsed = {};
let touchSaveTimer = null;
function touchTab(id) {
  tabUsed[id] = Date.now();
  const o = mem.ownedTabs && mem.ownedTabs[String(id)];
  if (o) { o.used = tabUsed[id]; if (!touchSaveTimer) touchSaveTimer = setTimeout(() => { touchSaveTimer = null; saveState(); }, 2000); }
}
async function trimTabs(groupKey, keepId) {
  touchTab(keepId);
  const mine = Object.entries(mem.ownedTabs).filter(([, v]) => (v.groupKey || "cortex-surf") === groupKey).map(([k, v]) => ({ id: Number(k), t: tabUsed[k] || v.used || v.createdAt || 0 }));
  const live = [];
  for (const m of mine) { try { await chrome.tabs.get(m.id); live.push(m); } catch { delete mem.ownedTabs[String(m.id)]; } }
  live.sort((a, b) => b.t - a.t);
  for (const m of live.slice(MAX_TABS)) { if (m.id === keepId) continue; try { await safeRemove(m.id); } catch { /* ignore */ } delete mem.ownedTabs[String(m.id)]; }
  await saveState();
}

const cdpAttached = new Set();
chrome.debugger?.onDetach?.addListener((src) => cdpAttached.delete(src.tabId));
// Trusted (CDP) prompt submit: focus composer, replace text via Input.insertText, real mouse click on send.
// Gemini rejects/errs on synthetic input, so it uses this as its primary path.
async function typeKeys(tabId, text) {
  text = text.replace(/\r\n?/g, "\n");
  // Real keystrokes only for a few chars at the start and end (what the site
  // checks for), the bulk in one trusted insert: any prompt lands in ~0.2 s.
  if (text.length > 16) {
    await typeKeys(tabId, text.slice(0, 8));
    await cdp(tabId, "Input.insertText", { text: text.slice(8, -4) });
    return typeKeys(tabId, text.slice(-4));
  }
  const pending = [];
  for (const ch of text) {
    const ev = ch === "\n"
      ? { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13, modifiers: 8, text: "\r", unmodifiedText: "\r" }
      : { key: ch, text: ch, unmodifiedText: ch };
    pending.push(cdp(tabId, "Input.dispatchKeyEvent", { type: "keyDown", ...ev }));
    pending.push(cdp(tabId, "Input.dispatchKeyEvent", { type: "keyUp", key: ev.key, code: ev.code, windowsVirtualKeyCode: ev.windowsVirtualKeyCode, modifiers: ev.modifiers || 0 }));
    if (pending.length >= 80) await Promise.all(pending.splice(0));
  }
  await Promise.all(pending);
}

async function trustedSubmit(tab, params) {
  const sendSel = params.cfg?.sendButton || params.cfg?.send || "button[aria-label*=Send i],button.send-button,button[data-testid=send-button]";
  const compSel = params.cfg?.composer || "[contenteditable=true]";
  const t0 = Date.now();
  // ChatGPT keeps earlier chats mounted but hidden: only the visible one may be typed into.
  const page = `(document.querySelector("[data-app-shell-active-page='true']")||document)`;
  const guard = params.guard || "true"; // false = another chat is open now: stop
  const ev = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `(()=>{if(!${guard})return null;const c=${page}.querySelector(${JSON.stringify(compSel)});if(!c)return null;c.focus();document.execCommand("selectAll");return 1})()` });
  if (!ev?.result?.value) return { ok: false, why: "no-composer" };
  const tFocus = Date.now();
  // Real keystrokes like Claude in Chrome: Gemini rejects a prompt pasted with no key events.
  if (params.text) await typeKeys(tab.id, String(params.text));
  const tTyped = Date.now();
  await new Promise((r) => setTimeout(r, 120));
  const lenExpr = `(()=>{const c=${page}.querySelector(${JSON.stringify(compSel)});return c?(c.innerText||c.value||"").trim().length:-1})()`;
  const btnExpr = `(()=>{if(!${guard})return "moved";const all=[...${page}.querySelectorAll(${JSON.stringify(sendSel)})].filter(x=>x.offsetParent);const b=all.find(x=>!x.disabled);if(!b)return all.length&&${Boolean(params.guard)}?"wait":null;const r=b.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`;
  let clicks = 0, method = "";
  // send, then check every 100 ms; if the composer has not cleared after 500 ms, send again
  for (let k = 0; k < 120; k++) {
    if (k % 5 === 0) {
      const bv = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: btnExpr });
      const pt = bv?.result?.value;
      if (pt === "moved") return { ok: false, why: "chat-changed", clicks };
      if (pt === "wait") { await new Promise((r) => setTimeout(r, 100)); continue; } // an image is still uploading
      if (pt) { for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) await cdp(tab.id, "Input.dispatchMouseEvent", { type, x: pt.x, y: pt.y, button: "left", clickCount: 1 }); method = "cdp-click"; }
      else { const key = { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }; for (const type of ["rawKeyDown", "char", "keyUp"]) await cdp(tab.id, "Input.dispatchKeyEvent", { type, ...key, ...(type === "char" ? { text: String.fromCharCode(13) } : {}) }); method = "cdp-enter"; }
      clicks++;
    }
    await new Promise((r) => setTimeout(r, 100));
    const lv = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: lenExpr });
    if (lv?.result?.value === 0) return { ok: true, method: `${method}x${clicks}`, ms: { focus: tFocus - t0, type: tTyped - tFocus, send: Date.now() - tTyped } };
  }
  const lf = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: lenExpr }).catch(() => null);
  return { ok: false, why: "not-cleared", len: lf?.result?.value, clicks };
}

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

async function ensureDedicatedCouncilWindow(existingTab = null, initialUrl = "about:blank") {
  // Council tabs live in their session's group inside Cortex's one home window.
  if (existingTab) return { windowId: existingTab.windowId, createdTab: null };
  return { windowId: await getTargetWindowId(), createdTab: null };
  await loadState();
  if (mem.councilWindowId) {
    try {
      const win = await chrome.windows.get(mem.councilWindowId, { populate: true });
      const hasPersonalTabs = (win.tabs || []).some((t) => !mem.ownedTabs[String(t.id)] && t.url !== "about:blank" && !String(t.url || "").startsWith("chrome://newtab"));
      if (win && !hasPersonalTabs) {
        if (existingTab && existingTab.windowId !== win.id) {
          await chrome.tabs.move(existingTab.id, { windowId: win.id, index: -1 });
        }
        return { windowId: win.id, createdTab: null };
      }
    } catch { /* closed */ }
    mem.councilWindowId = 0;
  }

  // Create a dedicated UNFOCUSED normal window (focused: false -> never steals OS or browser focus!)
  const createOpts = existingTab
    ? { tabId: existingTab.id, focused: false, type: "normal", width: 1120, height: 840 }
    : { url: initialUrl, focused: false, type: "normal", width: 1120, height: 840 };
  const createdWin = await chrome.windows.create(createOpts);
  mem.councilWindowId = createdWin.id;
  await saveState();
  const firstTab = !existingTab && createdWin.tabs && createdWin.tabs[0] ? createdWin.tabs[0] : null;
  return { windowId: createdWin.id, createdTab: firstTab };
}

let lastGroupSyncAt = 0;
async function syncCortexGroupMembership(force = false) {
  await loadState();
  if (!force && Date.now() - lastGroupSyncAt < 2000 && Object.keys(mem.ownedTabs).length > 0) return;
  lastGroupSyncAt = Date.now();
  let groups = [];
  try { groups = await chrome.tabGroups.query({}); } catch { return; }
  const cortexGroupIds = new Map();
  for (const g of groups) {
    if (g && g.title && isAgentGroupTitle(g.title)) {
      cortexGroupIds.set(g.id, g.title);
    }
  }
  const allTabs = await chrome.tabs.query({});
  let dirty = false;
  // Tab ids restart after a Chrome restart, so a stale owned id can point at someone
  // else's tab (e.g. Claude in Chrome's group). Never own a tab in a non-Cortex group.
  const live = new Map(allTabs.map((t) => [String(t.id), t]));
  for (const id of Object.keys(mem.ownedTabs)) {
    const t = live.get(id);
    if (!t || !(typeof t.groupId === "number" && cortexGroupIds.has(t.groupId))) { delete mem.ownedTabs[id]; dirty = true; }
  }
  for (const t of allTabs) {
    if (typeof t.groupId === "number" && cortexGroupIds.has(t.groupId) && !mem.ownedTabs[String(t.id)]) {
      mem.ownedTabs[String(t.id)] = { groupKey: cortexGroupIds.get(t.groupId), createdAt: Date.now() };
      dirty = true;
    }
  }
  if (dirty) await saveState();
}

async function listGroupTabs(groupKey, includeAllCortex = false, forceSync = false) {
  await syncCortexGroupMembership(forceSync);
  const allTabs = await chrome.tabs.query({});
  const matched = [];
  for (const t of allTabs) {
    const owned = mem.ownedTabs[String(t.id)];
    if (!owned) continue;
    if (includeAllCortex || !groupKey || owned.groupKey === groupKey) {
      matched.push(t);
    }
  }
  // Garbage-collect stray about:blank Cortex tabs whenever real tabs exist!
  const realTabs = matched.filter((t) => t.url && t.url !== "about:blank" && !t.url.startsWith("chrome://newtab"));
  if (realTabs.length > 0 && realTabs.length < matched.length) {
    for (const blank of matched) {
      // a tab still loading its first page is blank too: only sweep blanks older than 30 s
      const born = mem.ownedTabs[String(blank.id)]?.createdAt || 0;
      if ((!blank.url || blank.url === "about:blank") && !(blank.pendingUrl && blank.pendingUrl !== "about:blank") && Date.now() - born > 30000) {
        delete mem.ownedTabs[String(blank.id)];
        try { await safeRemove(blank.id); } catch { /* ignore */ }
      }
    }
    await saveState();
    return realTabs;
  }
  return matched;
}

async function resolveTargetTab(params, groupKey) { const t = await resolveTargetTab0(params, groupKey); if (t && t.id) touchTab(t.id); return t; }
async function resolveTargetTab0(params, groupKey) {
  await syncCortexGroupMembership();
  if (params && params.pageId != null) {
    const explicit = await assertOwnedTab(Number(params.pageId), groupKey);
    mem.selectedTab[groupKey] = explicit.id;
    mem.selectedTab.__last = explicit.id;
    await saveState();
    return explicit;
  }
  const mine = (id) => { const o = mem.ownedTabs[String(id)]; return !!o && (!groupKey || o.groupKey === groupKey); };
  for (const candidateId of [mem.selectedTab[groupKey]]) {
    if (candidateId && mine(candidateId)) {
      try {
        const t = await chrome.tabs.get(candidateId);
        if (t && t.url !== "about:blank") return t;
      } catch { /* closed */ }
    }
  }
  const tabs = await listGroupTabs(groupKey, false);
  if (tabs.length) {
    const pick = tabs.find((t) => t.url && t.url !== "about:blank") || tabs[tabs.length - 1];
    mem.selectedTab[groupKey] = pick.id;
    mem.selectedTab.__last = pick.id;
    await saveState();
    return pick;
  }
  throw new Error("No open tab in Cortex's Tab Group yet. Call new_page with a URL first.");
}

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
  return waitForTabCompleteOld(tabId, timeoutMs, navigated);
}
function waitForTabCompleteOld(tabId, timeoutMs = 15000, navigated = false) {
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

function formatPagesBlock(tabs, selectedId) {
  if (!tabs.length) return "Pages in Cortex Tab Group: (none)";
  const lines = ["Pages in Cortex Tab Group:"];
  for (const t of tabs) {
    lines.push(`  pageId=${t.id}${t.id === selectedId ? " [selected]" : ""} — ${t.title || "(untitled)"} (${t.url || ""})`);
  }
  return lines.join("\n");
}

// ---------------------------------------------------------------------------
// Telemetry Hook (Console + Network in MAIN world, zero debugger needed)
// ---------------------------------------------------------------------------

async function ensurePageTelemetry(tabId) {
  try {
    await chrome.scripting.executeScript({
      target: { tabId },
      world: "MAIN",
      func: () => {
        if (window.__cortexTelemetry) return;
        const tel = { logs: [], requests: [] };
        window.__cortexTelemetry = tel;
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
        if (!window.__cortexWakeInstalled) {
          window.__cortexWakeInstalled = true;
          try {
            Object.defineProperty(document, "hidden", { get: () => false, configurable: true });
            Object.defineProperty(document, "visibilityState", { get: () => "visible", configurable: true });
            Document.prototype.hasFocus = () => true;
          } catch { /* ignore */ }
        }
        if (!window.__cortexRafInstalled) {
          window.__cortexRafInstalled = true;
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

// ---------------------------------------------------------------------------
// Command Handlers
// ---------------------------------------------------------------------------

function __cortexObserve() {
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
  try { const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: __cortexObserve }); return r?.result || null; } catch { return null; }
}
function __cortexQuiet() {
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
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: __cortexQuiet });
    return r?.result || null;
  } catch (err) {
    const msg = String(err && err.message || err || "");
    if (/showing error page|chrome-error|Cannot access contents of the page|Cannot access a chrome:/i.test(msg)) {
      return { errorPage: true, error: msg };
    }
    return null;
  }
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

// A tab Axon opens must behave as if a person opened it, without taking focus:
// rendered (screencast: visible, not throttled, media not deferred), focused
// (focus emulation, set on CDP attach) and user-activated (a CDP user gesture gives
// the document sticky activation, so autoplay is allowed). Activation is per
// document: prime again after each navigation commits.
async function primeTab(tabId) {
  try { await keepRendering(tabId, 30000); } catch { /* no debugger: nothing to do */ }
  try { await cdp(tabId, "Runtime.evaluate", { expression: "void 0", userGesture: true }); } catch { /* restricted page */ }
}

// ---- Media: start it for real, and say so only when it really plays ----
// A tab the agent opens in the background has never been shown, so Chrome defers its
// media: play() stays pending, the player shows "Pause" and nothing is heard. Without a
// user gesture, autoplay is refused too. Rendering the tab (screencast) lifts the
// deferral and a CDP user gesture satisfies autoplay; playback then keeps going in the
// background. The tab is never brought to front (focus_tab does that, on request).
const MEDIA_FIND = `const __m = []; const __w = (r) => { try { __m.push(...r.querySelectorAll("video,audio")); for (const n of r.querySelectorAll("*")) if (n.shadowRoot) __w(n.shadowRoot); } catch {} }; __w(document);`;
async function mediaState(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => { const __m = []; const __w = (r) => { try { __m.push(...r.querySelectorAll("video,audio")); for (const n of r.querySelectorAll("*")) if (n.shadowRoot) __w(n.shadowRoot); } catch {} }; __w(document); return __m.map((x) => ({ t: x.currentTime, paused: x.paused, muted: x.muted || x.volume === 0, src: !!(x.currentSrc || x.src || x.srcObject) })); } });
    return r?.result || [];
  } catch { return []; }
}
async function mediaVerify(tabId, ms) {
  const a = await mediaState(tabId);
  await new Promise((r) => setTimeout(r, ms));
  const b = await mediaState(tabId);
  let audible = false; try { audible = !!(await chrome.tabs.get(tabId)).audible; } catch { /* gone */ }
  const moving = b.map((x, i) => ({ ...x, from: a[i]?.t ?? x.t })).filter((x) => !x.paused && x.t - x.from >= 0.2);
  const loud = moving.filter((x) => !x.muted);
  return { playing: loud.length > 0 || audible, audible, moving: loud[0] || moving[0] || null, muted: !loud.length && moving.length > 0, media: b };
}
// start=true: play the page's media (play_media). start=false: only rescue media the page
// already wants playing (autoplay stuck in a hidden tab); never starts or unmutes others.
async function mediaKick(tabId, start = false) {
  const m0 = await mediaState(tabId);
  const stuck = m0.filter((x) => !x.paused && !x.muted && x.src);
  if (!start && !stuck.length) return null;
  try { await keepRendering(tabId, 20000); } catch { /* no debugger */ }
  let v = m0.length ? await mediaVerify(tabId, 700) : { playing: false, media: [] }, how = "rendered";
  const gesture = async () => {
    const expr = `(async () => { ${MEDIA_FIND} const out = []; for (const x of __m.filter((x) => x.currentSrc || x.src || x.srcObject).slice(0, 4)) { if (${start}) { x.muted = false; if (!x.volume) x.volume = 1; } else if (x.paused || x.muted) continue; try { await Promise.race([x.play(), new Promise((r) => setTimeout(r, 1500))]); out.push("ok"); } catch (e) { out.push(String(e.name || e)); } } return out.join(","); })()`;
    try { await chrome.tabs.update(tabId, { muted: false }); } catch { /* ignore */ }
    try { return (await cdp(tabId, "Runtime.evaluate", { expression: expr, userGesture: true, awaitPromise: true, returnByValue: true }))?.result?.value || ""; } catch (e) { return "no debugger: " + e.message; }
  };
  let note = "";
  if (!v.playing && m0.length) { note = await gesture(); how = "user gesture"; v = await mediaVerify(tabId, 1000); }
  if (v.playing) {
    const mv = v.moving ? `currentTime ${v.moving.from.toFixed(1)}s -> ${v.moving.t.toFixed(1)}s, unmuted` : "";
    return { playing: true, text: `media: PLAYING (verified: ${[mv, v.audible ? "tab audible" : ""].filter(Boolean).join(", ")}; ${how})` };
  }
  const why = !v.media.length ? "no audio/video element on this page" : v.muted ? "plays but muted" : v.media.some((x) => !x.paused) ? "player says playing but time does not advance" : "paused";
  return { playing: false, text: `media: NOT PLAYING (${why}${note ? "; play(): " + note : ""}). Do not tell the user it is playing; try play_media, or the site's own play control, then check again.` };
}
async function withMedia(out, tabId) {
  const k = await mediaKick(tabId, false).catch(() => null);
  if (!k) return out;
  if (typeof out === "string") return out + "\n" + k.text;
  return { ...out, text: String(out?.text || "") + "\n" + k.text };
}

async function handleCommand(cmd, params = {}) {
  const groupKey = params.groupKey || "cortex-surf";
  const groupTitle = params.groupTitle || "Cortex";
  const groupColor = params.groupColor || "orange";
  if (!["ping_status", "tabs_alive", "lease", "wait_tabs_closed"].includes(cmd)) { groupUsed[groupKey] = Date.now(); persistGroupUsed(); }

  if (cmd.startsWith("brother_")) return handleBrotherCommand(cmd, params);

  if (cmd === "ping_status") {
    await loadState();
    return {
      connected: true,
      ownedCount: Object.keys(mem.ownedTabs).length,
      groups: Object.keys(mem.groups),
    };
  }

  // Liveness for prewarmed tabs: which of these ids are still open.
  if (cmd === "lease") {
    const owner = String(params.owner || "");
    if (!owner) throw new Error("lease: owner required");
    if (params.release) return { closed: await closeOwnerTabs(owner) };
    leases[owner] = Date.now();
    await chrome.storage.local.set({ leases }).catch(() => {});
    return { ok: true, ttlMs: LEASE_MS };
  }

  if (cmd === "wait_tabs_closed") {
    const ids = new Set((params.tabIds || []).map(Number));
    for (const id of ids) { try { await chrome.tabs.get(id); } catch { return { closed: [id] }; } }
    return await new Promise((resolve) => {
      const w = { ids, done: (id) => { clearTimeout(w.t); closeWaiters.delete(w); resolve({ closed: [id] }); } };
      w.t = setTimeout(() => { closeWaiters.delete(w); resolve({ closed: [] }); }, Math.min(Number(params.timeoutMs) || 20000, 25000));
      closeWaiters.add(w);
    });
  }

  if (cmd === "tabs_alive") {
    const ids = (params.tabIds || []).map(Number);
    const alive = [];
    for (const id of ids) { try { await chrome.tabs.get(id); alive.push(id); } catch { /* closed */ } }
    return { alive };
  }

  if (cmd === "cdp") {
    const tab = await assertOwnedTab(Number(params.tabId));
    return { result: await cdp(tab.id, params.method, params.params || {}) };
  }

  if (cmd === "reload_self") {
    setTimeout(() => chrome.runtime.reload(), 100);
    return { reloaded: true };
  }

  if (cmd === "list_pages") {
    const tabs = await listGroupTabs(groupKey, false, true);
    return { text: formatPagesBlock(tabs, mem.selectedTab[groupKey]) };
  }

  if (cmd === "new_page") {
    const targetUrl = params.url || "about:blank"; const __p = [Date.now()];
    if (targetUrl !== "about:blank") {
      try { new URL(targetUrl); } catch { throw new Error(`Invalid URL: ${targetUrl}`); }
    }
    // Reuse an existing blank tab in the group instead of accumulating blanks, or create a grouped tab
    const tab = await createGroupedTab({
      groupKey,
      groupTitle,
      groupColor,
      label: params.tabLabel || "",
      url: targetUrl,
      collapsed: false,
    });
    try { await chrome.tabs.update(tab.id, { autoDiscardable: false }); } catch { /* ignore */ }
    await primeTab(tab.id);
    __p.push(Date.now()); const settled = await settlePage(tab.id, { since: __p[0] - 50, capMs: Math.min(params.timeout || 12000, 12000), blankOk: targetUrl === "about:blank" });
    await primeTab(tab.id);
    __p.push(Date.now()); if (!settled.documentPending) await within(ensurePageTelemetry(tab.id), 1500);
    const updated = await chrome.tabs.get(tab.id);
    const tabs = await listGroupTabs(groupKey, false);
    __p.push(Date.now()); const wr = settled.errorPage ? settled : settled.settled ? await within(waitReady(updated.id, 1500), 2000) : null; __p.push(Date.now());
    if (wr && wr.errorPage) {
      throw new Error(`Failed to open ${targetUrl}: page could not be reached (${wr.error || "DNS/network error"})`);
    }
    if (params.profile) return { text: "PROFILE create " + (__p[1] - __p[0]) + " load " + (__p[2] - __p[1]) + " inject " + (__p[3] - __p[2]) + " ready " + (__p[4] - __p[3]) + " settle " + JSON.stringify({ settled: settled.settled, waited: settled.waitedMs, net: !!chrome.webRequest, href: settled.href, born: settled.born, since: __p[0], reqs: [...(inflight.get(tab.id) || new Map()).values()].map((t) => t < 0 ? "D" + (Date.now() + t) : Date.now() - t) }) };
    return withMedia(await withAutoSnapshot(`Opened ${updated.url} in Tab Group "${SHARED_GROUP_TITLE}" (pageId=${updated.id}).${stillLoadingNote(settled)}\n` + formatPagesBlock(tabs, updated.id), "URL ->", { pageId: updated.id }), updated.id);
  }

  if (cmd === "select_page") {
    const pageId = Number(params.pageId);
    const tab = await assertOwnedTab(pageId, groupKey);
    mem.selectedTab[groupKey] = tab.id;
    mem.selectedTab.__last = tab.id;
    await saveState();
    const tabs = await listGroupTabs(groupKey, true);
    return { text: `Selected pageId=${tab.id} (${tab.url}).\n` + formatPagesBlock(tabs, tab.id) };
  }

  // The one command that visibly activates a tab: for pages that only work in front.
  if (cmd === "focus_tab") {
    const tab = params.pageId != null && params.pageId !== "" ? await assertOwnedTab(Number(params.pageId), groupKey) : await resolveTargetTab(params, groupKey);
    await chrome.tabs.update(tab.id, { active: true });
    try { await chrome.windows.update(tab.windowId, { focused: true }); } catch { /* window gone */ }
    mem.selectedTab[groupKey] = tab.id;
    mem.selectedTab.__last = tab.id;
    await saveState();
    const [r] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: () => ({ visibilityState: document.visibilityState, hasFocus: document.hasFocus() }) }).catch(() => [null]);
    return { text: `Focused pageId=${tab.id} (${tab.url}); it is in front now${r?.result ? ` (visibility=${r.result.visibilityState}, focus=${r.result.hasFocus})` : ""}.` };
  }

  if (cmd === "play_media") {
    let head = "";
    if (params.url) head = String((await handleCommand("navigate_page", { ...params, type: "url" }))?.text || "").split("\n")[0] + "\n";
    const tab = await resolveTargetTab(params, groupKey);
    const k = await mediaKick(tab.id, true);
    return { text: head + k.text };
  }

  if (cmd === "close_log") return { log: closeLog };
  if (cmd === "close_page") {
    const pageId = params.pageId != null && params.pageId !== "" ? Number(params.pageId) : (await resolveTargetTab(params, groupKey)).id; // no pageId = the selected page
    await assertOwnedTab(pageId);
    await safeRemove(pageId);
    const tabs = await listGroupTabs(groupKey, false);
    if (tabs.length) {
      mem.selectedTab[groupKey] = tabs[tabs.length - 1].id;
      mem.selectedTab.__last = tabs[tabs.length - 1].id;
      await saveState();
    }
    return { text: `Closed pageId=${pageId}.\n` + formatPagesBlock(tabs, mem.selectedTab[groupKey]) };
  }

  if (cmd === "navigate_page") {
    const navType = params.type || "url";
    if (navType === "url" && params.url && params.url !== "about:blank") {
      try { new URL(params.url); } catch { throw new Error(`Invalid URL: ${params.url}`); }
    }
    if (params.url && navType === "url" && params.pageId == null && !(await listGroupTabs(groupKey, false)).length) return handleCommand("new_page", params);
    const tab = await resolveTargetTab(params, groupKey);
    const navStart = Date.now();
    if (navType === "reload") {
      await chrome.tabs.reload(tab.id, { bypassCache: Boolean(params.ignoreCache) });
    } else if (navType === "back") {
      await stepHistory(tab.id, -1);
    } else if (navType === "forward") {
      await stepHistory(tab.id, 1);
    } else if (params.url) {
      await primeTab(tab.id);
      await chrome.tabs.update(tab.id, { url: params.url });
    }
    // back/forward can restore a cached page that keeps its old timeOrigin
    const settled = await settlePage(tab.id, { since: /back|forward/.test(navType) ? 0 : navStart - 50, capMs: Math.min(params.timeout || 12000, 12000) });
    await primeTab(tab.id);
    if (!settled.documentPending) await within(ensurePageTelemetry(tab.id), 1500);
    const updated = await chrome.tabs.get(tab.id);
    const wr = settled.errorPage ? settled : settled.settled ? await within(waitReady(updated.id, 1500), 2000) : null;
    if (wr && wr.errorPage) {
      throw new Error(`Navigation failed for ${params.url || updated.url}: page could not be reached (${wr.error || "DNS/network error"})`);
    }
    return withMedia(await withAutoSnapshot(`Navigated pageId=${updated.id} to ${updated.url} (${updated.title || ""}).${stillLoadingNote(settled)}`, "URL ->", { pageId: updated.id }), updated.id);
  }

  if (cmd === "take_snapshot" && !params._noRetry) {
    // Same rule as the auto-snapshot: an empty page gets one more look, then a recovery hint.
    let snap = await handleCommand("take_snapshot", { ...params, _noRetry: true });
    if (snap && !/\[e\d+\]/.test(String(snap.text || ""))) {
      await new Promise((r) => setTimeout(r, 1500));
      snap = (await handleCommand("take_snapshot", { ...params, _noRetry: true })) || snap;
      if (snap && !/\[e\d+\]/.test(String(snap.text || ""))) snap.text = String(snap.text || "") + NO_CONTROLS_HINT;
    }
    return snap;
  }
  if (cmd === "take_snapshot") {
    const tab = params._skipPrep && params.pageId ? { id: Number(params.pageId), url: "" } : await resolveTargetTab(params, groupKey);
    if (!params._skipPrep) await ensurePageTelemetry(tab.id);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [String(params.selector || ""), Boolean(params.full)],
      func: (customSelector, full) => {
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
          for (const old of root.querySelectorAll("[data-cortex-uid]")) old.removeAttribute("data-cortex-uid");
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
          try { el.setAttribute("data-cortex-uid", uid); } catch { /* ignore */ }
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
      },
    });
    return { text: (res?.result || `Page: ${tab.url}`).replace("PageId: 0", `PageId: ${tab.id}`) };
  }

  if (cmd === "take_screenshot") {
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

  if (cmd === "drag") {
    const tab = await resolveTargetTab(params, groupKey);
    const before = await observeTab(tab.id);
    await armDialogs(tab.id, params.dialog);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [String(params.from || ""), String(params.to || "")],
      func: (from, to) => {
        const find = (q) => { const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; }; q = String(q || "").replace(/\\"/g, '"').replace(/\\'/g, "'").trim();
  const byUid = __dq(document, '[data-cortex-uid="' + q.replace(/"/g, "") + '"]')[0]; if (byUid) return byUid;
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
  return null; };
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
      },
    });
    if (!res?.result?.ok) throw new Error(res?.result?.error || "drag failed");
    const after = await observeUntilChange(tab.id, before);
    const dlg = await takeDialogs(tab.id);
    let chg = describeChange(before, after);
    if (dlg) chg = dlg + chg.replace(/ -> no visible change.*/, "");
    return withAutoSnapshot(`Dragged [${params.from}] (${JSON.stringify(res.result.a)}) onto [${params.to}] (${JSON.stringify(res.result.b)})${chg}`, chg, params);
  }

  // release_tabs: the session ended; close its tabs except the one it ended on (the reaper takes that later).
  if (cmd === "release_tabs") {
    await loadState();
    const keep = mem.selectedTab[groupKey];
    const tabs = await listGroupTabs(groupKey, false);
    let n = 0;
    for (const t of tabs) { if (!params.all && t.id === keep) continue; try { await safeRemove(t.id); n++; } catch { /* gone */ } delete mem.ownedTabs[String(t.id)]; }
    await saveState();
    return { text: `Released ${n} tab(s).` };
  }

  if (cmd === "click" || cmd === "hover") {
    const tab = await resolveTargetTab(params, groupKey);
    const before = await observeTab(tab.id);
    if (cmd === "click") await armDialogs(tab.id, params.dialog);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [String(params.uid || ""), cmd, Boolean(params.dblClick), params.button === "right", cmd === "click" && params.button !== "right" && params.trusted !== false],
      func: (uid, action, dbl, right, planTrusted) => {
        const el = ((q) => { const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; }; q = String(q || "").replace(/\\"/g, '"').replace(/\\'/g, "'").trim();
  const byUid = __dq(document, '[data-cortex-uid="' + q.replace(/"/g, "") + '"]')[0]; if (byUid) return byUid;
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
  return null; })(uid);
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
      },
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

  if (cmd === "upload_file") {
    const tab = await resolveTargetTab(params, groupKey);
    const before = await observeTab(tab.id);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [String(params.uid || ""), params.fileName, params.mime, params.b64],
      func: (uid, fileName, mime, b64) => {
        const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; };
        const vis = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
        const dlg = __dq(document, '[role=dialog],[aria-modal=true],dialog[open]').filter(vis).pop();
        const root = dlg || document;
        let input = null;
        if (uid) {
          try { input = document.querySelector(uid); } catch {}
          if (!input) input = document.querySelector('[data-cortex-uid="' + uid.replace(/"/g, "") + '"]');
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
      },
    });
    if (!res?.result?.ok) throw new Error(res?.result?.error || ("Upload failed: " + (res?.error?.message || "page script error")));
    const after = await observeUntilChange(tab.id, before);
    return { text: `Attached ${params.fileName} to [${res.result.label}]${describeChange(before, after)}` };
  }

  if (cmd === "fill" || cmd === "fill_form" || cmd === "type_text") {
    const tab = await resolveTargetTab(params, groupKey);
    const fillBefore = await observeTab(tab.id);
    const fields = cmd === "fill_form" && Array.isArray(params.elements)
      ? params.elements
      : [{ uid: params.uid || "", value: cmd === "type_text" ? params.text : params.value, append: cmd === "type_text" }];
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [fields, String(params.submitKey || "")],
      func: async (items, submitKey) => {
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
            ? ((q) => { const __dq = (root, sel) => { const out = []; const walk = (r) => { try { out.push(...r.querySelectorAll(sel)); } catch {} for (const n of r.querySelectorAll("*")) if (n.shadowRoot) walk(n.shadowRoot); }; walk(root); return out; }; q = String(q || "").replace(/\\"/g, '"').replace(/\\'/g, "'").trim();
  const byUid = __dq(document, '[data-cortex-uid="' + q.replace(/"/g, "") + '"]')[0]; if (byUid) return byUid;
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
  return null; })(item.uid)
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
      },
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

  if (cmd === "press_key") {
    const tab = await resolveTargetTab(params, groupKey);
    const combo = String(params.key || "Enter");
    const before = await observeTab(tab.id);
    await armDialogs(tab.id, params.dialog);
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
      },
    });
    const after = await observeUntilChange(tab.id, before);
    let chg = describeChange(before, after);
    const dlg = await takeDialogs(tab.id);
    if (dlg) chg = dlg + chg.replace(/ -> no visible change.*/, "");
    // The key handlers already changed the page text: "no visible change" would contradict that.
    if (/page now shows/.test(res?.result || "")) chg = chg.replace(/ -> no visible change.*/, "");
    return withAutoSnapshot(`Pressed ${combo} (${res?.result || "ok"})${chg}`, chg, params);
  }

  if (cmd === "wait_for") {
    const tab = await resolveTargetTab(params, groupKey);
    const targets = (Array.isArray(params.text) ? params.text : [String(params.text || "")]).filter(Boolean);
    const tmo = Number(params.timeout) || 10000;
    const deadline = Date.now() + Math.min(tmo < 100 ? tmo * 1000 : tmo, 60000);
    while (Date.now() < deadline) {
      const [res] = await chrome.scripting.executeScript({
        target: { tabId: tab.id },
        args: [targets],
        func: (list) => {
          const readDeep = (n) => {
            if (!n) return "";
            if (n.nodeType === Node.TEXT_NODE) return n.nodeValue || "";
            let s = n.shadowRoot ? readDeep(n.shadowRoot) + " " : "";
            for (const c of n.childNodes || []) s += readDeep(c);
            return s;
          };
          const hay = (document.title + "\n" + (document.body ? document.body.innerText : "") + "\n" + readDeep(document.body)).toLowerCase();
          return list.find((t) => hay.includes(String(t).toLowerCase())) || "";
        },
      });
      if (res?.result) return { text: `Found "${res.result}" on page.` };
      await new Promise((r) => setTimeout(r, 50));
    }
    throw new Error(`Timed out waiting for text: ${targets.join(", ")}`);
  }

  if (cmd === "evaluate_script") {
    const tab = await resolveTargetTab(params, groupKey);
    const expr = String(params.function || params.script || "").trim();
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      world: "MAIN",
      args: [expr],
      func: async (fnSource) => {
        // 1. Try native eval first (works on sites without strict Trusted Types / CSP unsafe-eval blocks)
        try {
          const evaluated = (0, eval)(`(${fnSource})`);
          const out = typeof evaluated === "function" ? await evaluated() : evaluated;
          return { ok: true, value: out === undefined ? "undefined" : (typeof out === "string" ? out : JSON.stringify(out, null, 2)) };
        } catch (firstErr) {
          // 2. Trusted-Types / CSP-safe fallback (works on gemini.google.com, docs.google.com, github.com, etc.)!
          const msg = String(firstErr && firstErr.message ? firstErr.message : firstErr);
          if (!/Trusted Type|Content Security Policy|unsafe-eval/i.test(msg)) {
            return { ok: false, error: msg };
          }
          const body = fnSource.replace(/^\(\s*\)\s*=>\s*/, "").replace(/^function\s*\(\s*\)\s*\{\s*return\s+([\s\S]*?);?\s*\}$/, "$1").trim();
          if (body === "document.title") return { ok: true, value: document.title };
          if (body === "location.href" || body === "window.location.href") return { ok: true, value: location.href };
          if (body.startsWith("document.body.innerText")) {
            const mainEl = document.querySelector("main, [role='main']") || document.body;
            const full = mainEl ? mainEl.innerText : "";
            const sliceMatch = body.match(/\.slice\((-?\d+)(?:,\s*(-?\d+))?\)/);
            const val = sliceMatch ? full.slice(Number(sliceMatch[1]), sliceMatch[2] ? Number(sliceMatch[2]) : undefined) : full.slice(-6000);
            return { ok: true, value: val };
          }
          const qsAll = body.match(/^document\.querySelectorAll\((['"`])([\s\S]+?)\1\)/);
          if (qsAll) {
            const texts = [...document.querySelectorAll(qsAll[2])].map((e) => (e.innerText || e.textContent || "").trim()).filter(Boolean);
            return { ok: true, value: JSON.stringify(texts, null, 2) };
          }
          const qsOne = body.match(/^document\.querySelector\((['"`])([\s\S]+?)\1\)/);
          if (qsOne) {
            const el = document.querySelector(qsOne[2]);
            return { ok: true, value: el ? (el.innerText || el.textContent || "").trim() : "null" };
          }
          return { ok: false, error: "evaluate_script is BLOCKED on this site (CSP/Trusted Types). Do not retry. Read with take_snapshot (selector to narrow); act with click/fill/press_key by uid or CSS selector - each reports the dialog/alert/URL change it caused." };
        }
      },
    });
    if (!res?.result?.ok && /BLOCKED/.test(res?.result?.error || "")) {
      // The page's CSP forbids eval; the debugger is not bound by it (as in DevTools).
      try {
        const r = await cdp(tab.id, "Runtime.evaluate", {
          expression: `(async () => { const f = (${expr}); const out = typeof f === "function" ? await f() : await f; return out === undefined ? "undefined" : (typeof out === "string" ? out : JSON.stringify(out, null, 2)); })()`,
          awaitPromise: true, returnByValue: true, userGesture: true,
        });
        if (r?.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text || "Script threw");
        return { text: String(r?.result?.value ?? "") };
      } catch (e) {
        if (!/attach|debugger|Cannot access/i.test(String(e?.message))) throw e;
      }
    }
    if (!res?.result?.ok) throw new Error(res?.result?.error || "Script execution failed");
    return { text: res.result.value };
  }

  if (cmd === "list_console_messages" || cmd === "list_network_requests") {
    const tab = await resolveTargetTab(params, groupKey);
    await ensurePageTelemetry(tab.id);
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      world: "MAIN",
      args: [cmd],
      func: (which) => {
        const tel = window.__cortexTelemetry || { logs: [], requests: [] };
        if (which === "list_console_messages") {
          return tel.logs.length
            ? tel.logs.map((l) => `[${l.level}] ${l.text}`).join("\n")
            : "No console messages captured on this tab.";
        }
        const perf = performance.getEntriesByType("resource").slice(-40).map((r) => `GET ${r.name.slice(0, 200)} (${Math.round(r.duration)}ms)`);
        const live = tel.requests.map((r) => `${r.method} ${r.url} -> ${r.status}`);
        const combined = [...perf, ...live];
        return combined.length ? combined.join("\n") : "No network requests captured.";
      },
    });
    return { text: res?.result || "" };
  }

  // -------------------------------------------------------------------------
  // Mentor / Ideal Maximizer Tab Group Operations ("Cortex · Mentor" purple group)
  // -------------------------------------------------------------------------
  if (cmd === "mentor_ensure_tab") {
    return await withUiLock(async () => {
      const mGroupKey = params.mentorGroupKey || "cortex-council";
      const mTitle = params.groupTitle || "Cortex · Council";
      const mColor = params.groupColor || "purple";
      const mLabel = params.tabLabel || "";
      const groupTabs = await listGroupTabs(mGroupKey, false);

      // At most ONE tab per AI host per owner. Only this owner's tabs: all
      // sessions share one Chrome group, so another host match is someone else's.
      let tab = null;
      if (params.hostMatch) {
        const matches = groupTabs
          .filter((t) => (t.url || "").includes(params.hostMatch));
        if (matches.length > 0) {
          tab = matches[0];
          for (const extra of matches.slice(1)) {
            delete mem.ownedTabs[String(extra.id)];
            try { await safeRemove(extra.id); } catch { /* ignore */ }
          }
          await saveState();
        }
      }

      const isAlreadyFreshHome = (currentUrl, freshUrl) => {
        if (!currentUrl || !freshUrl) return false;
        const cleanCur = currentUrl.split("?")[0].replace(/\/$/, "");
        const cleanFresh = freshUrl.split("?")[0].replace(/\/$/, "");
        return cleanCur === cleanFresh;
      };

      let didNavigate = false;
      let needsNewChat = false;
      if (!tab) {
        const cw = await ensureDedicatedCouncilWindow(null, params.targetUrl);
        if (cw.createdTab) {
          tab = cw.createdTab;
          await putTabInGroup(tab.id, mGroupKey, mTitle, mColor, false, mLabel);
          mem.selectedTab[mGroupKey] = tab.id;
          mem.selectedTab.__last = tab.id;
          await saveState();
        } else {
          tab = await createGroupedTab({
            groupKey: mGroupKey,
            groupTitle: mTitle,
            groupColor: mColor,
            label: mLabel,
            url: params.targetUrl,
            active: false,
            collapsed: false,
            windowId: cw.windowId,
          });
        }
        didNavigate = true;
      } else {
        const cw = await ensureDedicatedCouncilWindow(tab, params.targetUrl);
        if (tab.windowId !== cw.windowId) {
          await putTabInGroup(tab.id, mGroupKey, mTitle, mColor, false, mLabel);
        } else if (mLabel && mem.ownedTabs[String(tab.id)] && mem.ownedTabs[String(tab.id)].label !== mLabel) {
          mem.ownedTabs[String(tab.id)].label = mLabel;
          await saveState();
          labelTab(tab.id);
        }
        // A prewarmed tab already on the new-chat page needs no reload.
        if (params.newThread && isAlreadyFreshHome(tab.url, params.targetUrl)) {
          // warm: keep it
        } else if (params.newThread && params.clickNewChat && params.hostMatch && (tab.url || "").includes(params.hostMatch) && !params.forceNavigate) {
          // same site: the bridge clicks the site's own "New chat" (no page load)
          needsNewChat = true;
        } else if (params.newThread) {
          await chrome.tabs.update(tab.id, { url: params.targetUrl, active: false });
          didNavigate = true;
        } else if (params.reuseThreadUrl && !(tab.url || "").startsWith(params.reuseThreadUrl.split("?")[0])) {
          await chrome.tabs.update(tab.id, { url: params.reuseThreadUrl, active: false });
          didNavigate = true;
        }
      }
      try { await chrome.tabs.update(tab.id, { autoDiscardable: false }); } catch { /* ignore */ }
      return { tabId: tab.id, didNavigate, needsNewChat };
    }).then(async ({ tabId, didNavigate, needsNewChat }) => withKeyLock("tab:" + tabId, async () => {
      await waitForTabCompleteOld(tabId, 15000, didNavigate); // the caller waits for the composer itself
      await wakeBackgroundPage(tabId);
      const updated = await chrome.tabs.get(tabId);
      return { tabId: updated.id, url: updated.url, title: updated.title || "", navigated: didNavigate, needsNewChat: Boolean(needsNewChat) };
    }));
  }

  if (cmd === "mentor_action") {
    // Runs strictly in the background via CDP focus emulation + screencast: never activates tabs or steals focus.
    const tab = await assertOwnedTab(Number(params.tabId));
    const opName = params.op || "";
    if (tab.id === brotherTabId()) assertBrotherToken(params.token).until = Date.now() + 2 * BROTHER_HOLD_MS;
    const runMentorOp = async () => {
      const opStart = Date.now();
      if (opName === "inject" || opName === "poll" || opName === "status") {
        await wakeBackgroundPage(tab.id);
      }
      const wakeMs = Date.now() - opStart;
      let winState = "";
      try { winState = (await chrome.windows.get(tab.windowId)).state; } catch { /* ignore */ }
      // Real keystrokes for sites that ignore synthetic input (Gemini) or send a stale saved draft (ChatGPT).
      if (opName === "inject" && /gemini\.google\.com|chatgpt\.com/.test(tab.url || "")) {
        let lastWhy = "";
        for (let attempt = 0; attempt < 2; attempt++) {
          try {
            if (attempt) {
              await cdp(tab.id, "Page.navigate", { url: params.cfg?.newUrl || "https://gemini.google.com/app" });
              for (let k = 0; k < 40; k++) { await new Promise((r) => setTimeout(r, 250)); const c = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `!!document.querySelector(${JSON.stringify(params.cfg?.composer || "[contenteditable=true]")})&&document.readyState==="complete"` }); if (c?.result?.value) break; }
              await new Promise((r) => setTimeout(r, 800));
            }
            const t = await trustedSubmit(tab, params);
            if (t.ok) return { result: { ok: true, method: t.method + (attempt ? "+reload" : ""), inputMethod: "cdp", ms: { wake: wakeMs, ...t.ms } } };
            lastWhy = `${t.why} len=${t.len} clicks=${t.clicks}`;
          } catch (e) { lastWhy = String(e?.message || e); }
        }
        return { result: { ok: false, reason: "send-not-submitted", method: "cdp-trusted", inputMethod: "cdp", cdpError: lastWhy } };
      }
      // ChatGPT shows code in CodeMirror, which draws only the lines on screen. The whole text lives in the
      // editor's document, reachable from the page's own world; one entry per .cm-content, in page order.
      let codes = [];
      if (opName === "poll") {
        try {
          const [c] = await chrome.scripting.executeScript({
            target: { tabId: tab.id },
            world: "MAIN",
            func: () => [...document.querySelectorAll(".cm-content")].map((el) => {
              const v = el.cmTile?.view || el.cmTile?.root?.view || el.cmView?.view || el.cmView?.rootView?.view;
              const doc = v?.state?.doc;
              return doc ? doc.toString() : null;
            }),
          });
          codes = c?.result || [];
        } catch { /* fall back to the drawn lines */ }
      }
      const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [opName, params.cfg || {}, params.text || "", codes],
      func: async (op, cfg, text, codes) => {
        const editors = [...document.querySelectorAll(".cm-content")];
        // Read the visible chat only (ChatGPT keeps earlier ones hidden in the page),
        // or just one question and its answer when the caller names it.
        const page = document.querySelector("[data-app-shell-active-page='true']") || document;
        const turn = cfg.turnKey ? page.querySelector(`[data-turn-key="${CSS.escape(cfg.turnKey)}"]`) : null;
        if (cfg.turnKey && !turn) return { missing: true, url: location.href };
        const scope = turn || page;
        const codeText = (el) => {
          const whole = codes[editors.indexOf(el)];
          const body = typeof whole === "string" ? whole : [...el.querySelectorAll(".cm-line")].map((l) => l.textContent).join("\n");
          let fence = "```";
          while (body.includes(fence)) fence += "`"; // code may hold fences of its own
          return "\n" + fence + "\n" + body.replace(/\n+$/, "") + "\n" + fence + "\n";
        };
        // Background/occluded tabs clamp setTimeout (1s, then 1min); MessageChannel ticks are not clamped.
        const __sleep = (ms) => new Promise((r) => setTimeout(r, ms));
        const cleanNodeText = (root) => {
          if (!root) return "";
          const walk = (n) => {
            if (!n) return "";
            if (n.nodeType === Node.TEXT_NODE) return n.nodeValue || "";
            if (n.nodeType !== Node.ELEMENT_NODE && n.nodeType !== Node.DOCUMENT_FRAGMENT_NODE) return "";
            if (n.nodeType === Node.ELEMENT_NODE) {
              const tag = n.tagName;
              if (/^(SCRIPT|STYLE|NOSCRIPT|SVG|BUTTON|NAV|ASIDE|FORM|TEXTAREA|INPUT)$/.test(tag)) return "";
              if (n.classList.contains("cm-content")) return codeText(n);
              if (n.isContentEditable || n.getAttribute("contenteditable") === "true") return "";
              if (n.getAttribute("aria-hidden") === "true") return "";
            }
            let s = n.shadowRoot ? walk(n.shadowRoot) + "\n" : "";
            for (const c of n.childNodes || []) s += walk(c);
            if (n.nodeType === Node.ELEMENT_NODE && /^(DIV|P|LI|PRE|BR|H[1-6]|TR|BLOCKQUOTE|ARTICLE|SECTION|MODEL-RESPONSE|MESSAGE-CONTENT)$/.test(n.tagName)) {
              s += "\n";
            }
            return s;
          };
          return walk(root)
            .replace(/[ \t]+\n/g, "\n")
            .replace(/\n{3,}/g, "\n\n")
            .replace(/^(?:ChatGPT said:|Gemini said|Claude responded:[^\n]*\n?)\s*/i, "")
            .replace(/\n+(?:just now|\d+\s+(?:seconds?|minutes?|hours?)\s+ago)\s*$/i, "")
            .trim();
        };

        const isThinkingStub = (txt) => {
          const s = String(txt || "").trim();
          if (!s) return true;
          return s.length < 48 && /^(?:thinking|thought for\b|searching|pondering|analyzing|reasoning|looking up)/i.test(s);
        };

        let sawThinkingStub = false;
        const findAssistantTurns = (promptSnippet) => {
          sawThinkingStub = false;
          const keepRealTurns = (arr) => {
            const nonEmpty = arr.filter(Boolean);
            if (nonEmpty.length && isThinkingStub(nonEmpty[nonEmpty.length - 1])) {
              sawThinkingStub = true;
            }
            return nonEmpty.filter((t) => !isThinkingStub(t));
          };
          // Tier 1: Memorized CSS selector
          if (cfg.assistantTurn) {
            const directEls = [...scope.querySelectorAll(cfg.assistantTurn)];
            const texts = keepRealTurns(directEls.map((el) => cleanNodeText(el)));
            if (texts.length) return texts;
          }
          // Tier 1.5: Stable semantic/data-* assistant containers (resilient to CSS-module hash changes)
          for (const sel of [
            "[data-response-body]",
            "[data-chatgpt-assistant-response]",
            "[data-dil-response]",
            "[data-markdown-text-style='assistant-message']",
            "[data-message-author-role='assistant']",
          ]) {
            const els = [...scope.querySelectorAll(sel)];
            if (els.length) {
              const texts = keepRealTurns(els.map((el) => cleanNodeText(el)));
              if (texts.length) return texts;
            }
          }
          // Tier 2: Semantic assistant action-bar anchors (ChatGPT 2026 Q&A pair / Claude / Gemini)
          if (turn) return [];
          const anchors = [...document.querySelectorAll(
            "button[aria-label='Read aloud'], button[aria-label='Good response'], button[aria-label*='positive feedback' i], button[aria-label='Retry'], button[aria-label*='Regenerate' i]"
          )];
          const seenRoots = new Set();
          const anchoredTurns = [];
          for (const btn of anchors) {
            let cur = btn.parentElement;
            let found = "";
            for (let depth = 0; depth < 12 && cur && cur !== document.body; depth++) {
              const hasUserEdit = Boolean(cur.querySelector("button[aria-label='Edit message'], button[aria-label='Copy message'], button[aria-label='Copy prompt']"));
              if (hasUserEdit) {
                // Q&A pair container: pick children that do NOT hold the user's Edit/Copy buttons
                const kids = [...cur.querySelectorAll(":scope > div > div, :scope > div")].filter((el) =>
                  !el.querySelector("button[aria-label='Edit message'], button[aria-label='Copy message'], button[aria-label='Read aloud']") &&
                  cleanNodeText(el).length > 0
                );
                if (kids.length) found = cleanNodeText(kids[kids.length - 1]);
                break;
              }
              const txt = cleanNodeText(cur);
              if (txt.length > 0) found = txt;
              cur = cur.parentElement;
            }
            if (found && !seenRoots.has(found)) {
              seenRoots.add(found);
              anchoredTurns.push(found);
            }
          }
          if (anchoredTurns.length) return anchoredTurns;

          // Tier 3: Live stream diff after the user's prompt inside main content area
          if (promptSnippet && promptSnippet.length >= 8) {
            const skipHref = document.querySelector("a[href^='#']")?.getAttribute("href");
            const root = (skipHref && document.getElementById(skipHref.slice(1))) ||
                         document.querySelector("main, [role='main']") ||
                         document.body;
            const full = cleanNodeText(root);
            const idx = full.lastIndexOf(promptSnippet);
            if (idx >= 0) {
              const after = full.slice(idx + promptSnippet.length)
                .replace(/\b(?:ChatGPT can make mistakes.*|Gemini is AI and can make mistakes.*|Claude can make mistakes.*)$/is, "")
                .replace(/^(?:ChatGPT said:|Gemini said)\s*/i, "")
                .trim();
              if (after) return [after];
            }
          }
          return [];
        };

        const isVisibleEl = (el) => {
          if (!el) return false;
          const r = el.getBoundingClientRect();
          if (r.width < 4 || r.height < 4) return false;
          const st = getComputedStyle(el);
          return st.visibility !== "hidden" && st.display !== "none" && Number(st.opacity) !== 0;
        };
        const queryVisible = (sel) => {
          if (!sel) return null;
          for (const el of document.querySelectorAll(sel)) {
            if (isVisibleEl(el)) return el;
          }
          return null;
        };

        if (op === "status") {
          const comp = queryVisible(cfg.composer);
          const badgeEl = queryVisible(cfg.modelBadge);
          const turns = findAssistantTurns("");
          return {
            url: location.href,
            hasComposer: Boolean(comp),
            pageHidden: document.hidden,
            badge: badgeEl ? (badgeEl.innerText || badgeEl.textContent || badgeEl.getAttribute("aria-label") || "").trim() : "",
            turnCount: turns.length,
            lastTurn: turns.length ? turns[turns.length - 1] : "",
            loginGate: /log in|sign in|continue with google/i.test((document.body?.textContent || "").slice(0, 700)) && !comp,
          };
        }
        if (op === "backfire") {
          const visible = (el) => {
            if (!el) return false;
            const r = el.getBoundingClientRect();
            return r.width > 8 && r.height > 8 && getComputedStyle(el).visibility !== "hidden";
          };
          const cssPath = (el) => {
            if (!el) return "";
            if (el.id) return "#" + CSS.escape(el.id);
            const dt = el.getAttribute("data-testid") || el.getAttribute("data-test-id");
            if (dt) return el.tagName.toLowerCase() + "[data-testid='" + dt + "']";
            const al = el.getAttribute("aria-label");
            if (al) return el.tagName.toLowerCase() + "[aria-label='" + al.replace(/'/g, "\\'") + "']";
            if (el.classList.length) return el.tagName.toLowerCase() + "." + [...el.classList].slice(0, 2).map((c) => CSS.escape(c)).join(".");
            return el.tagName.toLowerCase();
          };
          const editables = [...document.querySelectorAll("div[contenteditable='true'], textarea")].filter(visible);
          editables.sort((a, b) => b.getBoundingClientRect().width - a.getBoundingClientRect().width);
          const buttons = [...document.querySelectorAll("button")].filter(visible);
          const sendEl = buttons.find((b) => /send|submit|up arrow/i.test((b.getAttribute("aria-label") || "") + " " + (b.getAttribute("data-testid") || ""))) || null;
          const links = [...document.querySelectorAll("a, button")];
          const newEl = links.find((el) => /new chat/i.test((el.getAttribute("aria-label") || "") + " " + (el.getAttribute("data-testid") || el.getAttribute("data-test-id") || "") + " " + (el.textContent || "").trim().slice(0, 30)) || /create-new-chat|new-chat/i.test(el.getAttribute("data-testid") || el.getAttribute("data-test-id") || "")) || null;
          return { composer: cssPath(editables[0] || null), sendButton: cssPath(sendEl), newChat: cssPath(newEl) };
        }
        if (op === "new_chat") {
          const sel = cfg.newChat || "";
          const el = (sel && (queryVisible(sel) || document.querySelector(sel))) || null;
          if (!el) return { ok: false, reason: "no-new-chat-element" };
          const before = location.href;
          el.click();
          for (let i = 0; i < 30; i++) {
            await __sleep(100);
            const turns = cfg.assistantTurn ? document.querySelectorAll(cfg.assistantTurn).length : 0;
            if (location.href !== before && !turns && queryVisible(cfg.composer)) return { ok: true, url: location.href };
          }
          return { ok: false, reason: "clicked-but-chat-not-empty", url: location.href };
        }
        if (op === "upgrade_tier") {
          const btn = queryVisible(cfg.modelBadge);
          if (!btn) return "";
          btn.click();
          await __sleep(450);
          const terms = cfg.preferredMenuTerms || [];
          const items = [...document.querySelectorAll("[role='menuitem'], [role='option'], [role='menuitemradio'], [data-testid*='model'] button, [role='menu'] div")];
          for (const term of terms) {
            const hit = items.find((el) => (el.textContent || "").includes(term));
            if (hit) { hit.click(); await __sleep(300); return term; }
          }
          document.body.click();
          return "";
        }
        if (op === "inject") {
          const comp = queryVisible(cfg.composer);
          if (!comp) return { ok: false, reason: "no-composer" };
          const getComposerText = () =>
            (comp.tagName === "TEXTAREA" || comp.tagName === "INPUT" ? comp.value : comp.textContent || "").trim();
          const preUrl = location.href;

          const activateEl = (el) => {
            const rect = el.getBoundingClientRect();
            const cx = rect.left + rect.width / 2;
            const cy = rect.top + rect.height / 2;
            el.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, clientX: cx, clientY: cy }));
            el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, clientX: cx, clientY: cy }));
            el.focus?.();
            el.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, clientX: cx, clientY: cy }));
            el.dispatchEvent(new MouseEvent("mouseup", { bubbles: true, clientX: cx, clientY: cy }));
            el.click?.();
          };

          const findEnabledSend = () => {
            const candidates = [
              ...(cfg.sendButton ? [...document.querySelectorAll(cfg.sendButton)] : []),
              ...document.querySelectorAll("button[data-testid='send-button'], button.send-button, button[aria-label*='Send' i]"),
            ];
            return candidates.find((btn) =>
              btn &&
              !btn.disabled &&
              btn.getAttribute("aria-disabled") !== "true" &&
              btn.getBoundingClientRect().width > 0
            ) || null;
          };

          // The composer must hold OUR prompt, not just any text (a restored draft looks non-empty).
          const normText = (v) => String(v || "").replace(/\s+/g, "");
          const promptHead = normText(text).slice(0, 40);
          const hasOurText = () => normText(getComposerText()).includes(promptHead);
          activateEl(comp);
          let usedInputMethod = "";
          let pasteHandled = false;

          if (comp.tagName === "TEXTAREA" || comp.tagName === "INPUT") {
            const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
            if (setter) setter.call(comp, text); else comp.value = text;
            comp.dispatchEvent(new InputEvent("input", { bubbles: true, data: text, inputType: "insertText" }));
            comp.dispatchEvent(new Event("change", { bubbles: true }));
            usedInputMethod = "textarea";
          } else {
            await __sleep(80);
            const sel = window.getSelection();
            // Clear existing content ONLY if non-empty (avoid firing delete on fresh empty TipTap/ProseMirror <p>)
            if (getComposerText().length > 0) {
              const clearRange = document.createRange();
              clearRange.selectNodeContents(comp);
              sel.removeAllRanges();
              sel.addRange(clearRange);
              comp.dispatchEvent(new InputEvent("beforeinput", { bubbles: true, cancelable: true, inputType: "deleteContentBackward" }));
              document.execCommand("delete", false);
            }
            // Sites restore a saved draft (ChatGPT): make sure it is really gone.
            if (getComposerText().length > 0) {
              comp.focus();
              document.execCommand("selectAll", false);
              document.execCommand("delete", false);
              await __sleep(60);
            }

            const placeCaret = () => {
              const caretTarget = comp.querySelector("p") || comp;
              const caretRange = document.createRange();
              caretRange.selectNodeContents(caretTarget);
              caretRange.collapse(true);
              sel.removeAllRanges();
              sel.addRange(caretRange);
            };

            const tryInsertText = (val = text) => {
              comp.focus();
              placeCaret();
              const ok = document.execCommand("insertText", false, val);
              if (ok || getComposerText().length > 0) {
                comp.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: val }));
              }
              return hasOurText();
            };

            const tryPaste = async () => {
              comp.focus();
              placeCaret();
              try {
                const dt = new DataTransfer();
                dt.setData("text/plain", text);
                const pasteEv = new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: dt });
                const notCancelled = comp.dispatchEvent(pasteEv);
                if (!notCancelled) pasteHandled = true;
              } catch { /* ignore */ }
              await __sleep(220);
              return hasOurText() || (pasteHandled && getComposerText().length === 0 && Boolean(findEnabledSend()));
            };

            const isQuill = comp.classList.contains("ql-editor");
            if (isQuill) {
              // Quill (Gemini): use execCommand('insertText') ONLY — never overwrite comp.textContent, which wipes Angular's FormControl!
              const cleanVal = String(text).replace(/\r?\n+/g, " ");
              if (tryInsertText(cleanVal)) {
                usedInputMethod = "insertText";
              } else if (await tryPaste()) {
                usedInputMethod = "paste";
              }
            } else {
              const preferInsertText = cfg.preferredInjectMethod === "insertText" && !text.includes("\n");
              if (preferInsertText) {
                if (tryInsertText(text)) {
                  usedInputMethod = "insertText";
                } else if (await tryPaste()) {
                  usedInputMethod = getComposerText().length > 0 ? "paste" : "paste-chip";
                }
              } else {
                if (await tryPaste()) {
                  usedInputMethod = getComposerText().length > 0 ? "paste" : "paste-chip";
                } else if (!text.includes("\n") && tryInsertText(text)) {
                  usedInputMethod = "insertText";
                }
              }

              // Non-destructive beforeinput fallback (NEVER overwrite comp.innerHTML on ProseMirror/TipTap!)
              if (!usedInputMethod && getComposerText().length === 0) {
                comp.dispatchEvent(new InputEvent("beforeinput", { bubbles: true, cancelable: true, inputType: "insertText", data: text }));
                if (getComposerText().length > 0) usedInputMethod = "beforeinput";
              }
            }
          }

          // Wait up to 1500ms (polling every 150ms) for an enabled send button
          let enabledSend = findEnabledSend();
          const btnDeadline = Date.now() + 1500;
          while (!enabledSend && Date.now() < btnDeadline) {
            await __sleep(150);
            enabledSend = findEnabledSend();
          }

          const hadInlineText = getComposerText().length > 0;
          if (!hadInlineText && !enabledSend) {
            return { ok: false, reason: "composer-empty-after-inject" };
          }
          if (hadInlineText && !hasOurText()) {
            return { ok: false, reason: "composer-holds-other-text", composerHead: normText(getComposerText()).slice(0, 60) };
          }
          if (!usedInputMethod && enabledSend && pasteHandled) {
            usedInputMethod = "paste-chip";
          }

          const clickSend = (allowEnterFallback = true) => {
            const send = findEnabledSend();
            if (send) {
              activateEl(send);
              return "button";
            }
            if (allowEnterFallback) {
              comp.focus();
              const evInit = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
              comp.dispatchEvent(new KeyboardEvent("keydown", evInit));
              comp.dispatchEvent(new KeyboardEvent("keyup", evInit));
              return "enter";
            }
            return "none";
          };

          const targetLen = text.trim().length;
          const isSubmissionConfirmed = () => {
            if (location.href !== preUrl) return true;
            const stopBtn = queryVisible(cfg.stopButton);
            if (stopBtn && !stopBtn.disabled && stopBtn.getAttribute("aria-disabled") !== "true") return true;
            if (document.querySelector("[data-is-streaming='true'], .result-streaming")) return true;
            if (hadInlineText) {
              const remaining = getComposerText();
              if (remaining.length === 0 || (targetLen > 0 && remaining.length < targetLen * 0.5)) {
                return true;
              }
            } else {
              if (!findEnabledSend()) return true;
            }
            return false;
          };

          const waitForSubmission = async (maxMs) => {
            const deadline = Date.now() + maxMs;
            while (Date.now() < deadline) {
              if (isSubmissionConfirmed()) return true;
              await __sleep(180);
            }
            return isSubmissionConfirmed();
          };

          let method = clickSend(true);
          let confirmed = await waitForSubmission(5000);

          if (!confirmed) {
            const retryClick = clickSend(false);
            if (retryClick === "button") {
              method = `${method}+retry-button`;
            } else {
              comp.focus();
              const evInit = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
              comp.dispatchEvent(new KeyboardEvent("keydown", evInit));
              comp.dispatchEvent(new KeyboardEvent("keyup", evInit));
              method = `${method}+retry-enter`;
            }
            confirmed = await waitForSubmission(4000);
          }

          if (!confirmed) {
            const remaining = getComposerText();
            return {
              ok: false,
              reason: "send-not-submitted",
              method,
              inputMethod: usedInputMethod,
              remainingLen: remaining.length,
            };
          }

          return { ok: true, method, inputMethod: usedInputMethod };
        }
        if (op === "attach") {
          // cfg.attachMethod: "input" (set files on input[type=file], opening cfg.attachButton first if none exists),
          // "paste" (synthetic paste of the files into the composer) or "drop"; "auto" = input, then paste.
          const files = JSON.parse(text || "[]").map((f) => {
            const bin = atob(f.b64); const arr = new Uint8Array(bin.length);
            for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
            return new File([arr], f.name, { type: f.mime });
          });
          const mkDT = () => { const dt = new DataTransfer(); for (const f of files) dt.items.add(f); return dt; };
          const method = cfg.attachMethod || "auto";
          const comp = queryVisible(cfg.composer);
          const findInput = () => [...page.querySelectorAll(cfg.fileInput || "input[type='file']")].find((i) => !i.disabled && (!i.accept || (i.accept.includes("image") || i.accept.includes("*")))) || null;
          if (method === "input" || method === "auto") {
            let inp = findInput();
            if (!inp && cfg.attachButton) {
              const btn = queryVisible(cfg.attachButton);
              if (btn) {
                btn.click(); await __sleep(600);
                inp = findInput();
                document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", keyCode: 27, bubbles: true }));
                await __sleep(150);
              }
            }
            if (inp) {
              inp.files = mkDT().files;
              inp.dispatchEvent(new Event("input", { bubbles: true }));
              inp.dispatchEvent(new Event("change", { bubbles: true }));
              return { ok: true, method: "input", n: files.length };
            }
            if (method === "input") return { ok: false, reason: "no-file-input" };
          }
          if (!comp) return { ok: false, reason: "no-composer" };
          comp.focus();
          if (method === "drop") {
            const dt = mkDT();
            for (const t of ["dragenter", "dragover", "drop"]) comp.dispatchEvent(new DragEvent(t, { bubbles: true, cancelable: true, dataTransfer: dt }));
            return { ok: true, method: "drop", n: files.length };
          }
          const handled = !comp.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: mkDT() }));
          return { ok: true, method: "paste", handled, n: files.length };
        }
        if (op === "poll") {
          // Scroll + dispatch synthetic wake events so background Angular/React virtualized streams hydrate!
          window.scrollBy(0, 1);
          window.scrollBy(0, -1);
          window.dispatchEvent(new Event("scroll"));
          for (const sc of document.querySelectorAll(".thread-scroll-container, [class*='scrollContainer-'], chat-window, infinite-scroller, main")) {
            try {
              if (sc.scrollHeight > sc.clientHeight) sc.scrollTop = sc.scrollHeight;
              sc.dispatchEvent(new Event("scroll", { bubbles: true }));
            } catch { /* ignore */ }
          }
          const turns = findAssistantTurns(text || "");
          const stopBtn = queryVisible(cfg.stopButton);
          const stopVisible = Boolean(stopBtn && !stopBtn.disabled && stopBtn.getAttribute("aria-disabled") !== "true");
          const streamingEl = scope.querySelector("[data-is-streaming='true'], .result-streaming");
          // The bar under a finished reply (Read aloud, Feedback). It counts only
          // below the last user message: older turns keep theirs.
          const bars = cfg.doneMarker ? scope.querySelectorAll(cfg.doneMarker) : [];
          const asks = cfg.userMarker ? scope.querySelectorAll(cfg.userMarker) : [];
          const asked = asks[asks.length - 1];
          const bar = bars[bars.length - 1];
          const finished = Boolean(bar && asked && !stopVisible && (asked.compareDocumentPosition(bar) & Node.DOCUMENT_POSITION_FOLLOWING));
          return {
            finished,
            asks: asks.length,
            count: turns.length,
            streaming: stopVisible || Boolean(streamingEl) || sawThinkingStub,
            last: turns.length ? turns[turns.length - 1] : "",
            url: location.href,
            state: turn ? (turn.getAttribute("data-talvt-turn-state") || turn.querySelector("[data-talvt-turn-state]")?.getAttribute("data-talvt-turn-state") || "") : "",
            title: document.title,
            promptSeen: Boolean(text && (document.body.innerText || "").replace(/\s+/g, " ").includes(String(text).replace(/\s+/g, " ").trim().slice(-40))),
          };
        }
        return null;
      },
    });
      const out = res ? res.result : null;
      if (opName === "inject" && out && out.reason === "send-not-submitted") {
        try {
          const sendSel = params.cfg?.sendButton || params.cfg?.send || "button[aria-label*=Send i],button.send-button,button[data-testid=send-button]";
          const ev = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `(()=>{const c=document.querySelector(${JSON.stringify(params.cfg?.composer || "[contenteditable=true]")});c&&c.focus();document.execCommand("selectAll");const b=[...document.querySelectorAll(${JSON.stringify(sendSel)})].find(x=>x.offsetParent);if(!b)return null;const r=b.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()` });
          const pt = ev?.result?.value;
          if (params.text) await cdp(tab.id, "Input.insertText", { text: String(params.text) });
          await new Promise((r) => setTimeout(r, 300));
          if (pt) for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) await cdp(tab.id, "Input.dispatchMouseEvent", { type, x: pt.x, y: pt.y, button: "left", clickCount: 1 });
          await new Promise((r) => setTimeout(r, 400));
          const key = { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 };
          if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "rawKeyDown", ...key });
          if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "char", text: String.fromCharCode(13), ...key });
          if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "keyUp", ...key });
          for (let k = 0; k < 40; k++) {
            await new Promise((r) => setTimeout(r, 200));
            const [chk] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, args: [params.cfg?.composer || ""], func: (sel) => { const c = sel && document.querySelector(sel); return c ? (c.innerText || c.value || "").trim().length : -1; } });
            if (chk && chk.result === 0) { out.ok = true; delete out.reason; out.method = (out.method || "") + (pt ? "+cdp-click" : "+cdp-enter"); break; }
          }
        } catch (e) { out.cdpError = String(e?.message || e); }
      }
      if (out && typeof out === "object" && opName === "status") out.windowState = winState;
      return { result: out };
    };
    return await withKeyLock("tab:" + tab.id, runMentorOp);
  }

  throw new Error(`Unknown extension command: ${cmd}`);
}

// ---------------------------------------------------------------------------
// Persistent WebSocket Client + Keepalive (MV3 Chrome 116+ standard)
// ---------------------------------------------------------------------------

function connectHub() {
  if (connecting || (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING))) {
    return;
  }
  connecting = true;
  try {
    const socket = new WebSocket(HUB_WS_URL);
    ws = socket;
    socket.onopen = async () => {
      connecting = false;
      await loadState();
      socket.send(JSON.stringify({
        type: "hello",
        extensionVersion: chrome.runtime.getManifest().version,
        ownedCount: Object.keys(mem.ownedTabs).length,
      }));
      clearInterval(keepaliveTimer);
      keepaliveTimer = setInterval(() => {
        if (ws === socket && socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "ping", ts: Date.now() }));
        }
      }, 20000);
    };
    socket.onmessage = async (event) => {
      let msg;
      try { msg = JSON.parse(event.data); } catch { return; }
      if (!msg || msg.type !== "request" || !msg.id) return;
      try {
        const result = await handleCommand(msg.command, msg.params || {});
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "response", id: msg.id, ok: true, result }));
        }
      } catch (err) {
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "response", id: msg.id, ok: false, error: String(err && err.message ? err.message : err) }));
        }
      }
    };
    socket.onclose = () => {
      connecting = false;
      if (ws === socket) {
        ws = null;
        clearInterval(keepaliveTimer);
      }
      setTimeout(connectHub, 2500);
    };
    socket.onerror = () => {
      connecting = false;
    };
  } catch {
    connecting = false;
  }
}

chrome.alarms.create("cortex-hub-keepalive", { periodInMinutes: 0.4 });
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "cortex-hub-keepalive") { connectHub(); reapIdleGroups(); }
});

const IDLE_GROUP_MS = 10 * 60 * 1000;
const groupUsed = {};
let groupUsedLoaded = false, groupUsedTimer = null;
async function loadGroupUsed() {
  if (groupUsedLoaded) return;
  groupUsedLoaded = true;
  try { const v = (await chrome.storage.local.get("cxGroupUsed")).cxGroupUsed || {}; for (const k in v) if (!(k in groupUsed)) groupUsed[k] = v[k]; } catch { /* ignore */ }
}
function persistGroupUsed() {
  if (groupUsedTimer) return;
  groupUsedTimer = setTimeout(async () => { groupUsedTimer = null; await loadGroupUsed(); try { await chrome.storage.local.set({ cxGroupUsed: groupUsed }); } catch { /* ignore */ } }, 2000);
}
async function reapIdleGroups() {
  await loadState(); await loadGroupUsed();
  const now = Date.now();
  let changed = false;
  for (const [id, v] of Object.entries(mem.ownedTabs)) {
    const gk = v.groupKey || "cortex-surf";
    if (gk.startsWith("cortex-council") || gk.startsWith("cortex-brother")) continue;
    const last = Math.max(tabUsed[id] || 0, v.used || 0, groupUsed[gk] || 0, v.createdAt || 0);
    if (now - last < IDLE_GROUP_MS) continue;
    try { await safeRemove(Number(id)); } catch { /* already gone */ }
    delete mem.ownedTabs[id];
    delete groupUsed[gk];
    changed = true;
  }
  if (changed) { await saveState(); persistGroupUsed(); }
}

chrome.runtime.onInstalled.addListener(() => connectHub());
chrome.runtime.onStartup.addListener(() => connectHub());

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg && msg.type === "cortex_status") {
    loadState().then(() => {
      sendResponse({
        connected: Boolean(ws && ws.readyState === WebSocket.OPEN),
        ownedCount: Object.keys(mem.ownedTabs).length,
      });
    });
    return true;
  }
  if (msg && msg.type === "cortex_reconnect") {
    if (ws) { try { ws.close(); } catch { /* ignore */ } ws = null; }
    connectHub();
    sendResponse({ ok: true });
    return false;
  }
  return false;
});

connectHub();
