// Meter: every browser tool result ends with elapsed time, call count, slow/repeat warnings (time sense for the model).
const fs = require("fs"); const f = process.argv[2]; let s = fs.readFileSync(f, "utf8");
if (s.includes("__meter")) { console.log("already"); process.exit(0); }
const a = `        const text = mode === "browser"
          ? await handleBrowserTool(p.name, p.arguments || {})
          : await handleMentorTool(p.name, p.arguments || {});`;
const b = `        const __t0 = Date.now();
        let text = mode === "browser"
          ? await handleBrowserTool(p.name, p.arguments || {})
          : await handleMentorTool(p.name, p.arguments || {});
        if (mode === "browser") text = __meter(p.name, p.arguments || {}, __t0, text, false);`;
const c = `        result: { isError: true, content: [{ type: "text", text: err instanceof Error ? err.message : String(err) }] },`;
const d = `        result: { isError: true, content: [{ type: "text", text: mode === "browser" ? __meter(req.params?.name, req.params?.arguments || {}, __m.last, err instanceof Error ? err.message : String(err), true) : (err instanceof Error ? err.message : String(err)) }] },`;
const helper = `
const __m = { start: 0, n: 0, fails: 0, seen: new Map(), last: Date.now() };
function __meter(name, args, t0, text, failed) {
  const now = Date.now(); if (!__m.start || now - __m.last > 600000) { __m.start = t0; __m.n = 0; __m.fails = 0; __m.seen.clear(); }
  __m.last = now; __m.n++; if (failed) __m.fails++;
  const dt = ((now - t0) / 1000).toFixed(1), total = Math.round((now - __m.start) / 1000);
  const key = name + JSON.stringify(args); const rep = (__m.seen.get(key) || 0) + 1; __m.seen.set(key, rep);
  const w = [];
  if (rep >= 2) w.push(\`identical call #\${rep}: same input gives the same result; change approach or stop\`);
  if (now - t0 > 8000) w.push("slow page: avoid extra snapshots/screenshots here");
  if (__m.fails >= 3) w.push(\`\${__m.fails} failures so far: stop retrying, report what blocks you\`);
  if (__m.n >= 15) w.push("15+ browser calls: finish now with what you have");
  return String(text) + \`\n[clock: this call \${dt}s · task \${total}s · call \${__m.n}\${w.length ? " · " + w.join(" · ") : ""}]\`;
}
`;
for (const [x, y] of [[a, b], [c, d]]) { if (s.split(x).length !== 2) throw new Error("anchor " + x.slice(0, 50)); s = s.replace(x, () => y); }
const i = s.indexOf("async function handleBrowserTool"); if (i < 0) throw new Error("no handleBrowserTool");
s = s.slice(0, i) + helper + "\n" + s.slice(i);
fs.writeFileSync(f, s); console.log("patched");
