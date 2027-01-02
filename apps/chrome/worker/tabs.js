// Which tabs are axon's: owning, resolving, trimming and closing them. Tabs outside
// the axon groups are the user's and are never touched.

async function seedUserActive() {
  try {
    const groups = await chrome.tabGroups.query({}).catch(() => []);
    const axonGroupIds = new Set(groups.filter((g) => g && g.title && isAgentGroupTitle(g.title)).map((g) => g.id));
    const activeTabs = await chrome.tabs.query({ active: true });
    let changed = false;
    for (const t of activeTabs) {
      const isAxon = Boolean(mem.ownedTabs[String(t.id)]) ||
        (typeof t.groupId === "number" && axonGroupIds.has(t.groupId)) ||
        (t.openerTabId && Boolean(mem.ownedTabs[String(t.openerTabId)]));
      if (!isAxon && mem.userActive[String(t.windowId)] !== t.id) {
        mem.userActive[String(t.windowId)] = t.id;
        changed = true;
      }
    }
    if (changed) await saveState();
  } catch { /* ignore */ }
}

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

// The ONLY way Axon closes a tab: it must be inside a Axon-titled group right now.
// Saved ids go stale (Chrome reuses tab ids), so ownership records alone never justify closing.
const closeLog = [];

function noteClose(id, why) { closeLog.push({ at: Date.now(), id, why: why || (new Error().stack || "").split("\n").slice(2, 5).map((l) => l.trim()).join(" < ") }); if (closeLog.length > 50) closeLog.shift(); }
async function safeRemove(tabId) {
  const id = Number(tabId);
  noteClose(id);
  const t = await chrome.tabs.get(id);
  if (typeof t.groupId !== "number" || t.groupId < 0) throw new Error(`refusing to close tab ${id}: not in a Axon group`);
  const g = await chrome.tabGroups.get(t.groupId);
  if (!g || !g.title || !isAgentGroupTitle(g.title)) throw new Error(`refusing to close tab ${id}: not in a Axon group`);
  return chrome.tabs.remove(id);
}

async function getTargetWindowId() {
  await loadState();
  // Jail: every Axon tab lives in one home window, inside its own group.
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

// Never steal the user's screen: remember the user's own active tab per window; when a Axon tab
// spawns a new tab (target=_blank, "Apply on company website") Chrome activates it, so put the user back
// and adopt the new tab silently into the Axon group.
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
  const spawnedByAxon = Boolean(tab.openerTabId && mem.ownedTabs[String(tab.openerTabId)]);
  if (spawnedByAxon && !mem.ownedTabs[String(tabId)]) {
    // Chrome activated a popup/target=_blank tab before adoptTab finished: bounce user back immediately.
    await restoreUserTab(windowId, tabId);
    return;
  }
  let inAxonGroup = false;
  if (typeof tab.groupId === "number" && tab.groupId >= 0) {
    try {
      const g = await chrome.tabGroups.get(tab.groupId);
      inAxonGroup = Boolean(g && g.title && isAgentGroupTitle(g.title));
    } catch { /* ignore */ }
  }
  if (!mem.ownedTabs[String(tabId)] && !inAxonGroup) {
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
  const gk = mem.ownedTabs[String(tab.openerTabId)].groupKey || "axon-surf";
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
    throw new Error(`Tab ${tabId} is outside Axon's isolated Tab Group and cannot be accessed.`);
  }
  const owner = mem.ownedTabs[String(tabId)];
  if (groupKey && owner && owner.groupKey && owner.groupKey !== groupKey) {
    throw new Error(`Tab ${tabId} belongs to another Axon session and cannot be accessed; use your own pages.`);
  }
  return await chrome.tabs.get(tabId);
}

// Tabs are a shared resource: keep at most MAX_TABS Axon tabs per group, closing the least recently used.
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
  const mine = Object.entries(mem.ownedTabs).filter(([, v]) => (v.groupKey || "axon-surf") === groupKey).map(([k, v]) => ({ id: Number(k), t: tabUsed[k] || v.used || v.createdAt || 0 }));
  const live = [];
  for (const m of mine) { try { await chrome.tabs.get(m.id); live.push(m); } catch { delete mem.ownedTabs[String(m.id)]; } }
  live.sort((a, b) => b.t - a.t);
  for (const m of live.slice(MAX_TABS)) { if (m.id === keepId) continue; try { await safeRemove(m.id); } catch { /* ignore */ } delete mem.ownedTabs[String(m.id)]; }
  await saveState();
}

async function listGroupTabs(groupKey, includeAllAxon = false, forceSync = false) {
  await syncAxonGroupMembership(forceSync);
  const allTabs = await chrome.tabs.query({});
  const matched = [];
  for (const t of allTabs) {
    const owned = mem.ownedTabs[String(t.id)];
    if (!owned) continue;
    if (includeAllAxon || !groupKey || owned.groupKey === groupKey) {
      matched.push(t);
    }
  }
  // Garbage-collect stray about:blank Axon tabs whenever real tabs exist!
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

async function resolveTargetTab(params, groupKey) { const t = await findTargetTab(params, groupKey); if (t && t.id) touchTab(t.id); return t; }

async function findTargetTab(params, groupKey) {
  await syncAxonGroupMembership();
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
  throw new Error("No open tab in Axon's Tab Group yet. Call new_page with a URL first.");
}
