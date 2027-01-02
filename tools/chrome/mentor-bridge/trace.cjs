// Tracing (MENTOR_TRACE=1) and sleep.

"use strict";

const trace = (...a) => process.env.MENTOR_TRACE && console.error("[trace " + new Date().toISOString().slice(17, 23) + "]", ...a);

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

module.exports = { sleep, trace };
