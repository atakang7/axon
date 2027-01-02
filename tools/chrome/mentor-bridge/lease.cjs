// Keeps this session's tabs alive: the extension closes them when renewals stop.

"use strict";

const { SESSION_TAG } = require("./session.cjs");
const { callExtension } = require("./hub-client.cjs");

// Lease: this axon session renews ownership every 10 s; when it dies the
// extension closes all of its tabs within 30 s.
let leaseTimer = null;
const usedHubs = new Set();
const hubsInUse = () => usedHubs.size ? [...usedHubs] : [null];

function startLease() {
  if (leaseTimer || !process.env.AXON_AGENT_ID) return;
  const renew = () => { for (const hub of hubsInUse()) callExtension("lease", { owner: SESSION_TAG }, 5000, hub).catch(() => {}); };
  renew();
  leaseTimer = setInterval(renew, 10000);
  leaseTimer.unref?.();
}

function stopLease() {
  clearInterval(leaseTimer);
  leaseTimer = null;
}

// A hub picked after the lease began gets its first renewal at once.
function leaseHub(hub) {
  if (usedHubs.has(hub)) return;
  usedHubs.add(hub);
  if (leaseTimer && hub) callExtension("lease", { owner: SESSION_TAG }, 5000, hub).catch(() => {});
}

module.exports = { startLease, stopLease, leaseHub };
