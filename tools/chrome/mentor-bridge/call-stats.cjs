// Counts this task's browser calls: adds the clock line to results and refuses calls
// that are over budget or repeat the last one.

"use strict";

const callStats = { start: 0, n: 0, fails: 0, seen: new Map(), last: Date.now() };
const callKey = (name, args) => name + JSON.stringify(args);

const callBudget = () => Number(process.env.AXON_BROWSER_BUDGET || 400);

// refuseCall says why a call must not run: the budget is spent, or it repeats the one just before.
function refuseCall(name, args) {
  if (Date.now() - callStats.last >= 600000) return "";
  let why = "";
  if (callStats.n >= callBudget() && !/close_page|list_pages/.test(name)) why = "BUDGET SPENT (" + callBudget() + " browser calls). No more browser actions. Write your final answer now from the action reports you already have; mark anything unconfirmed as unconfirmed.";
  else if (callStats.lastOk === callKey(name, args) && !/close_page|list_pages|take_snapshot|click|press_key/.test(name)) why = "Refused: identical to the call just before, which succeeded, same input gives the same result. Use what you got, or finish.";
  if (why) callStats.last = Date.now();
  return why;
}

function withClock(name, args, t0, text, failed) {
  const now = Date.now(); if (!callStats.start || now - callStats.last > 600000) { callStats.start = t0; callStats.n = 0; callStats.fails = 0; callStats.seen.clear(); }
  callStats.last = now; callStats.n++; if (failed) callStats.fails++;
  const dt = ((now - t0) / 1000).toFixed(1), total = Math.round((now - callStats.start) / 1000);
  const key = callKey(name, args); const rep = (callStats.seen.get(key) || 0) + 1; callStats.seen.set(key, rep);
  const w = [];
  if (rep >= 2) w.push(`identical call #${rep}: same input gives the same result; change approach or stop`);
  if (now - t0 > 8000) w.push("slow page: avoid extra snapshots/screenshots here");
  if (callStats.fails >= 3) w.push(`${callStats.fails} failures so far: stop retrying, report what blocks you`);
  const budget = callBudget();
  if (callStats.n >= budget - 10) w.push(`${budget - callStats.n} calls left before hard stop: finish`);
  return String(text) + `
[clock: this call ${dt}s · task ${total}s · call ${callStats.n}${w.length ? " · " + w.join(" · ") : ""}]`;
}

module.exports = { refuseCall, withClock, callStats, callKey };
