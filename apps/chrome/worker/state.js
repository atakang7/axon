// What the worker remembers (owned tabs, selected tabs, groups) and the locks around it.
// Chrome stops an idle worker, so the state lives in extension storage.

// Serializes brief tab-group creation & focus-sensitive prompt injection so
// 3-judge parallel fan-out (ChatGPT + Claude + Gemini) never steals focus from
// each other mid-paste, while all 3 stream responses 100% in parallel!
let uiMutex = Promise.resolve();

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
  userActive: {},      // windowId (string) -> last non-Axon active tabId (number)
  councilWindowId: 0,  // dedicated unfocused Chrome window for Axon · Council so active-tab wake never touches personal tabs
};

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
