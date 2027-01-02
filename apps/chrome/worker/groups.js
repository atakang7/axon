// The Chrome tab groups axon's tabs live in, their labels, and the council's own window.

// Agent groups: the shared "Axon" group (and legacy "Axon*" groups).
function isAgentGroupTitle(t) { return t === "Axon" || String(t || "").startsWith("Axon"); }

// Tab-strip edits fail while the user drags a tab; retry instead of failing the agent.
async function retryTabEdit(fn) {
  for (let i = 0; ; i++) {
    try { return await fn(); } catch (e) {
      if (i >= 10 || !/cannot be edited|dragging/i.test(String(e && e.message))) throw e;
      await new Promise((r) => setTimeout(r, 200));
    }
  }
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

async function ensureDedicatedCouncilWindow(existingTab = null, initialUrl = "about:blank") {
  // Council tabs live in their session's group inside Axon's one home window.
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

async function syncAxonGroupMembership(force = false) {
  await loadState();
  if (!force && Date.now() - lastGroupSyncAt < 2000 && Object.keys(mem.ownedTabs).length > 0) return;
  lastGroupSyncAt = Date.now();
  let groups = [];
  try { groups = await chrome.tabGroups.query({}); } catch { return; }
  const axonGroupIds = new Map();
  for (const g of groups) {
    if (g && g.title && isAgentGroupTitle(g.title)) {
      axonGroupIds.set(g.id, g.title);
    }
  }
  const allTabs = await chrome.tabs.query({});
  let dirty = false;
  // Tab ids restart after a Chrome restart, so a stale owned id can point at someone
  // else's tab (e.g. Claude in Chrome's group). Never own a tab in a non-Axon group.
  const live = new Map(allTabs.map((t) => [String(t.id), t]));
  for (const id of Object.keys(mem.ownedTabs)) {
    const t = live.get(id);
    if (!t || !(typeof t.groupId === "number" && axonGroupIds.has(t.groupId))) { delete mem.ownedTabs[id]; dirty = true; }
  }
  for (const t of allTabs) {
    if (typeof t.groupId === "number" && axonGroupIds.has(t.groupId) && !mem.ownedTabs[String(t.id)]) {
      mem.ownedTabs[String(t.id)] = { groupKey: axonGroupIds.get(t.groupId), createdAt: Date.now() };
      dirty = true;
    }
  }
  if (dirty) await saveState();
}
