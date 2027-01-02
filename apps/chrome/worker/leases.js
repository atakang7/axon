// Tab leases: an axon session renews its lease, and its tabs close when it stops.

// Ownership: an axon session (owner tag) holds a lease it renews every 10 s.
// Tabs stay open even when an agent exits or is killed; lapsing only clears the
// expired lease entry without removing the user's tabs.
const LEASE_MS = 30000;
const leases = {}; // owner tag -> last renew ms
const ownerOf = (key) => String(key || "").split(":").pop();

async function closeOwnerTabs(owner) {
  delete leases[owner];
  await chrome.storage.local.set({ leases }).catch(() => {});
  return [];
}

const unleasedSince = {};
async function sweepLeases() {
  const now = Date.now();
  for (const [owner, at] of Object.entries(leases)) if (now - at > LEASE_MS) await closeOwnerTabs(owner);
  // agent tabs whose owner never took a lease (killed before its first heartbeat, older builds)
  await loadState();
  const owners = new Set(Object.values(mem.ownedTabs).filter((t) => /^(axon|axon)-(brother|council|surf):/.test(t.groupKey || "")).map((t) => ownerOf(t.groupKey)));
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
