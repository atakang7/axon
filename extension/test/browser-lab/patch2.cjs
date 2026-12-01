// Patch 2: forgiving element resolver (escaped quotes, Playwright-style :has-text / text=, plain labels) + select by option text.
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
if (s.includes("__cxFind")) { console.log("already patched"); process.exit(0); }
const rep = (a, b) => { const n = s.split(a).length - 1; if (n !== 1) throw new Error(`anchor x${n}: ${a.slice(0, 80)}`); s = s.replace(a, () => b); };

// Self-contained resolver (injected functions can't share scope, so it is inlined as an IIFE).
const FIND = (v) => String.raw`((q) => { q = String(q || "").replace(/\\"/g, '"').replace(/\\'/g, "'").trim();
  const byUid = document.querySelector('[data-cortex-uid="' + q.replace(/"/g, "") + '"]'); if (byUid) return byUid;
  const visible = (el) => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
  const norm = (t) => String(t || "").replace(/\s+/g, " ").trim().toLowerCase();
  const byText = (root, txt) => { txt = norm(txt); const c = [...root.querySelectorAll('button,a,[role=button],[role=link],[role=menuitem],[role=tab],input,select,textarea,label,[contenteditable=true],summary,option')].filter(visible);
    const lab = (el) => norm(el.getAttribute("aria-label") || el.innerText || el.value || el.placeholder || "");
    return c.find((el) => lab(el) === txt) || c.find((el) => lab(el).startsWith(txt)) || c.find((el) => lab(el).includes(txt)) || null; };
  let m = q.match(/^(.*?):has-text\((["']?)(.*?)\2\)\s*$/);
  if (m) { const base = m[1].trim() || "*"; let roots; try { roots = [...document.querySelectorAll(base)]; } catch { roots = []; }
    const hit = roots.filter(visible).filter((el) => norm(el.innerText || el.value).includes(norm(m[3])));
    return hit.sort((a, b) => (a.innerText || "").length - (b.innerText || "").length)[0] || null; }
  m = q.match(/^text=(["']?)(.*)\1$/); if (m) return byText(document, m[2]);
  try { const el = document.querySelector(q); if (el) return el; } catch {}
  const dlg = [...document.querySelectorAll('[role=dialog],[aria-modal=true],dialog[open]')].filter(visible).pop();
  if (!/[\[\]#.>=:]/.test(q)) return (dlg && byText(dlg, q)) || byText(document, q);
  return null; })(${v})`;

rep("document.querySelector(`[data-cortex-uid=${JSON.stringify(uid)}]`) || (() => { try { return document.querySelector(String(uid).replace(/\\\\\"/g, \"\\\"\")); } catch { return null; } })();", FIND("uid") + ";");
rep("(document.querySelector(`[data-cortex-uid=${JSON.stringify(item.uid)}]`) || document.querySelector(item.uid))", FIND("item.uid"));
rep(`          if (el.tagName === "SELECT") {
            el.value = val;`, `          if (el.tagName === "SELECT") {
            const lv = val.trim().toLowerCase();
            const opt = [...el.options].find((o) => o.value === val) || [...el.options].find((o) => o.text.trim().toLowerCase() === lv) || [...el.options].find((o) => o.text.trim().toLowerCase().includes(lv));
            if (!opt) return false;
            el.value = opt.value;`);
fs.writeFileSync(f, s);
console.log("patched", f);
