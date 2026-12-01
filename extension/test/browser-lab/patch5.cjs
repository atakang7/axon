// Patch 5: new_page / navigate_page return the fresh snapshot too (needs patch4's withAutoSnapshot).
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
if (s.includes("withAutoSnapshot(`Opened")) { console.log("already patched"); process.exit(0); }
const lines = s.split("\n");
let hits = 0;
for (let i = 0; i < lines.length; i++) {
  const m = lines[i].match(/^(\s*)return \{ text: (`(?:Opened|Navigated pageId)[\s\S]*?)\s*\};\s*$/);
  if (!m) continue;
  hits++;
  lines[i] = `${m[1]}await new Promise((r) => setTimeout(r, 400));\n${m[1]}return withAutoSnapshot(${m[2]}, "URL ->", { pageId: updated.id });`;
}
if (hits !== 2) throw new Error("expected 2 nav returns, got " + hits);
fs.writeFileSync(f, lines.join("\n"));
console.log("patched", f);
