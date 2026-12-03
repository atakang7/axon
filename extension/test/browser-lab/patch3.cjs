// Patch 3: actions poll up to 2.5s for a visible effect (slow dialogs/toasts); case-insensitive fill readback.
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
if (s.includes("observeUntilChange")) { console.log("already patched"); process.exit(0); }
const rep = (a, b) => { const n = s.split(a).length - 1; if (n !== 1) throw new Error(`anchor x${n}: ${a.slice(0, 80)}`); s = s.replace(a, () => b); };
rep("function describeChange(before, after) {", `async function observeUntilChange(tabId, before, maxMs = 2500) {
  const t0 = Date.now();
  let after = await observeTab(tabId);
  while (Date.now() - t0 < maxMs && after && describeChange(before, after).includes("no visible change")) {
    await new Promise((r) => setTimeout(r, 250));
    after = await observeTab(tabId);
  }
  if (after && before && after.url !== before.url) { await new Promise((r) => setTimeout(r, 400)); after = (await observeTab(tabId)) || after; }
  return after;
}
function describeChange(before, after) {`);
rep("    await new Promise((r) => setTimeout(r, cmd === \"click\" ? 700 : 250));\n    const after = await observeTab(tab.id);",
    "    await new Promise((r) => setTimeout(r, 250));\n    const after = cmd === \"click\" ? await observeUntilChange(tab.id, before) : null;");
rep("    await new Promise((r) => setTimeout(r, 600));\n    const after = await observeTab(tab.id);",
    "    const after = await observeUntilChange(tab.id, before);");
rep(`(got.includes(String(item.value ?? "").slice(0, 20))`, `(got.toLowerCase().includes(String(item.value ?? "").slice(0, 20).toLowerCase())`);
fs.writeFileSync(f, s);
console.log("patched", f);
