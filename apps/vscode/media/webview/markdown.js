// Renders the Markdown subset replies use.

function markdown(container, text) {
  const fence = "```";
  const lines = String(text).split(/\r?\n/);
  let paragraph = [], code = [], inCode = false, language = "", list = null;
  const flushParagraph = () => {
    if (!paragraph.length) return;
    const p = h("p");
    paragraph.forEach((line, i) => { inline(p, line.trimEnd()); if (i < paragraph.length - 1) p.append(line.endsWith("  ") ? h("br") : document.createTextNode(" ")); });
    container.append(p); paragraph = [];
  };
  const flushList = () => { if (list) { container.append(list); list = null; } };
  const flushCode = () => {
    const codeEl = h("code", { class: language ? "language-" + language : null, text: code.join("\n") });
    const copy = wireCopy(h("button", { class: "code-copy", text: "Copy", "aria-label": "Copy code block" }), () => codeEl.textContent);
    container.append(h("pre", null, copy, codeEl)); code = []; language = "";
  };
  const flush = () => { flushParagraph(); flushList(); };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.trimStart().startsWith(fence)) {
      if (inCode) { flushCode(); inCode = false; } else { flush(); inCode = true; language = line.trim().slice(3).trim().split(/\s+/)[0] || ""; }
      continue;
    }
    if (inCode) { code.push(line); continue; }
    if (!line.trim()) { flush(); continue; }
    const heading = line.match(/^(#{1,6})\s+(.+?)\s*#*$/);
    if (heading) { flush(); const el = h("h" + Math.min(3, heading[1].length)); inline(el, heading[2]); container.append(el); continue; }
    if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) { flush(); container.append(h("hr")); continue; }
    if (/^\s*>/.test(line)) {
      flush(); const quoted = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) { quoted.push(lines[i].replace(/^\s*>\s?/, "")); i++; }
      i--; const q = h("blockquote"); markdown(q, quoted.join("\n")); container.append(q); continue;
    }
    if (line.includes("|") && i + 1 < lines.length && /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)+\|?\s*$/.test(lines[i + 1])) {
      flush(); const rows = [line]; i += 2;
      while (i < lines.length && lines[i].includes("|") && lines[i].trim()) { rows.push(lines[i]); i++; }
      i--; container.append(table(rows)); continue;
    }
    const bullet = line.match(/^\s*[-*+]\s+(.+)$/), ordered = line.match(/^\s*\d+[.)]\s+(.+)$/);
    if (bullet || ordered) {
      flushParagraph(); const tag = ordered ? "ol" : "ul";
      if (!list || list.tagName.toLowerCase() !== tag) { flushList(); list = h(tag); }
      const value = (bullet || ordered)[1], task = value.match(/^\[([ xX])\]\s+(.+)$/), li = h("li");
      if (task) { li.append(h("input", { type: "checkbox", disabled: true, checked: task[1].toLowerCase() === "x", "aria-label": task[2] })); inline(li, " " + task[2]); } else inline(li, value);
      list.append(li); continue;
    }
    paragraph.push(line);
  }
  flush(); if (inCode) flushCode();
}
function table(rows) {
  const head = h("thead"), body = h("tbody");
  rows.forEach((row, i) => {
    const tr = h("tr");
    row.trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((v) => v.replace(/\\\|/g, "|").trim())
      .forEach((v) => { const cell = h(i ? "td" : "th"); inline(cell, v); tr.append(cell); });
    (i ? body : head).append(tr);
  });
  return h("table", null, head, body);
}
function inline(container, text) {
  const pattern = /(\[[^\]]+\]\(https?:\/\/[^\s)]+\)|`[^`]+`|\*\*[^*]+\*\*|~~[^~]+~~|\*[^*\s][^*]*\*|https?:\/\/[^\s)]+)/g;
  let last = 0;
  for (const m of String(text).matchAll(pattern)) {
    if (m.index > last) container.append(document.createTextNode(text.slice(last, m.index)));
    const t = m[0]; let el;
    const link = t.match(/^\[([^\]]+)\]\((https?:\/\/[^)]+)\)$/);
    if (link) el = h("a", { href: link[2], text: link[1], target: "_blank", rel: "noopener noreferrer" });
    else if (t.startsWith("`")) el = h("code", { text: t.slice(1, -1) });
    else if (t.startsWith("**")) el = h("strong", { text: t.slice(2, -2) });
    else if (t.startsWith("~~")) el = h("s", { text: t.slice(2, -2) });
    else if (t.startsWith("*")) el = h("em", { text: t.slice(1, -1) });
    else el = h("a", { href: t, text: t, target: "_blank", rel: "noopener noreferrer" });
    container.append(el); last = m.index + t.length;
  }
  if (last < text.length) container.append(document.createTextNode(text.slice(last)));
}
