// Commands about the session itself: status, leases, and which tabs are still open.

async function pingStatus() {
  await loadState();
  return {
    connected: true,
    ownedCount: Object.keys(mem.ownedTabs).length,
    groups: Object.keys(mem.groups),
  };
}

// Liveness for prewarmed tabs: which of these ids are still open.
async function renewLease(params) {
  const owner = String(params.owner || "");
  if (!owner) throw new Error("lease: owner required");
  if (params.release) return { closed: await closeOwnerTabs(owner) };
  leases[owner] = Date.now();
  await chrome.storage.local.set({ leases }).catch(() => {});
  return { ok: true, ttlMs: LEASE_MS };
}

async function waitTabsClosed(params) {
  const ids = new Set((params.tabIds || []).map(Number));
  for (const id of ids) { try { await chrome.tabs.get(id); } catch { return { closed: [id] }; } }
  return await new Promise((resolve) => {
    const w = { ids, done: (id) => { clearTimeout(w.t); closeWaiters.delete(w); resolve({ closed: [id] }); } };
    w.t = setTimeout(() => { closeWaiters.delete(w); resolve({ closed: [] }); }, Math.min(Number(params.timeoutMs) || 20000, 25000));
    closeWaiters.add(w);
  });
}

async function tabsAlive(params) {
  const ids = (params.tabIds || []).map(Number);
  const alive = [];
  for (const id of ids) { try { await chrome.tabs.get(id); alive.push(id); } catch { /* closed */ } }
  return { alive };
}

async function runCdp(params) {
  const tab = await assertOwnedTab(Number(params.tabId));
  return { result: await cdp(tab.id, params.method, params.params || {}) };
}

async function reloadSelf() {
  setTimeout(() => chrome.runtime.reload(), 100);
  return { reloaded: true };
}

Object.assign(commands, {
  ping_status: pingStatus,
  lease: renewLease,
  wait_tabs_closed: waitTabsClosed,
  tabs_alive: tabsAlive,
  cdp: runCdp,
  reload_self: reloadSelf,
});
