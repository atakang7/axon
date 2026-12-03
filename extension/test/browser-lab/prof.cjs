// prof.cjs <log>: per-step timeline from a Cortex trace: where every second went.
const fs = require("fs");
const log = fs.readFileSync(process.argv[2], "utf8");
const T = (log.match(/trace: (.*\.jsonl)/) || [])[1];
const L = fs.readFileSync(T, "utf8").trim().split("\n").map((l) => { try { return JSON.parse(l); } catch { return {}; } });
const ts = (x) => Date.parse(x.ts || x.time || x.at || 0) || x.t || 0;
const t0 = ts(L.find((x) => ts(x))); let prev = t0;
const kinds = {};
for (const x of L) {
  const t = ts(x); if (!t) continue;
  const d = t - prev; prev = t;
  kinds[x.kind] = (kinds[x.kind] || 0) + d;
  let info = "";
  const w = x.wire;
  if (x.kind === "wire_reply" && w) { const u = w.usage || w.reply?.usage || {}; info = `in ${u.prompt_tokens || u.input_tokens || 0} out ${u.completion_tokens || u.output_tokens || 0}`; }
  const tc = x.tool || x.call; if (tc) info += " " + (tc.name || "") + " " + JSON.stringify(tc.input || tc.args || tc.arguments || "").slice(0, 70);
  if (x.text) info += " " + String(x.text).slice(0, 70).replace(/\n/g, " ");
  console.log(`${((t - t0) / 1000).toFixed(1).padStart(6)}s +${(d / 1000).toFixed(1).padStart(5)} ${String(x.kind).padEnd(14)} ${info}`);
}
console.log("by kind (time spent BEFORE each event):", Object.entries(kinds).map(([k, v]) => k + " " + (v / 1000).toFixed(1) + "s").join(" | "));
