// The files a turn changed.

// Every screenshot call saves to a folder of its own, so pictures with one
// name are versions of one thing. Any other file is itself: two index.html
// in two folders are two pages. Oldest first, both inside and across groups.
function fileVersions(files) {
  const latest = new Map();
  for (const file of files) { latest.delete(file.path); latest.set(file.path, file); }
  const groups = new Map();
  for (const file of latest.values()) {
    const key = /\.(?:png|jpe?g|webp|gif)$/i.test(file.name) ? file.name.toLowerCase() : file.path;
    const versions = [...(groups.get(key) || []), file];
    groups.delete(key);
    groups.set(key, versions);
  }
  return [...groups.values()];
}

// Files sit in one row of small chips; a click opens the file (or its folder).
const FILE_CHIPS = 4;
function fileChip(versions) {
  const file = versions[versions.length - 1], n = versions.length;
  const act = () => post(file.openable && !window.axonRemoteFiles ? "openFile" : "revealFile", { path: file.path });
  return h("button", { class: "file-chip", title: file.path + (n > 1 ? " (" + n + " versions)" : ""), "aria-label": "Open " + file.name, onclick: act,
    oncontextmenu: (e) => { e.preventDefault(); post("revealFile", { path: file.path }); } },
    icon("file"), h("span", { class: "file-name", text: file.name }), n > 1 ? h("span", { class: "file-ver", text: "v" + n }) : null);
}
function fileStrip(files, messageId) {
  const strip = h("div", { class: "files", role: "group", "aria-label": "Files" }, files.slice(0, FILE_CHIPS).map(fileChip));
  if (files.length > FILE_CHIPS) {
    const d = details("files:" + (messageId || ""), "file-more");
    d.append(h("summary", { text: "+" + (files.length - FILE_CHIPS) + " more" }), ...files.slice(FILE_CHIPS).map(fileChip));
    strip.append(d);
  }
  return strip;
}

function changesCard(events) {
  const unique = new Map();
  events.forEach((e) => unique.set(e.change.path, e.change));
  const changes = [...unique.values()];
  const sum = (k) => changes.reduce((n, c) => n + (c[k] || 0), 0);
  const undo = h("button", { class: "btn", text: state.meta.undoing ? "Undoing…" : "Undo", disabled: state.busy || state.meta.undoing, title: undoTarget(), onclick: () => post("undo") });
  return h("div", { class: "changes" },
    h("div", { class: "changes-head" },
      h("span", { class: "changes-title", text: "Edited " + changes.length + " file" + (changes.length === 1 ? "" : "s") }),
      h("span", { class: "delta" }, h("span", { class: "add", text: "+" + sum("added") }), h("span", { class: "del", text: "-" + sum("removed") }), undo)),
    changes.map((c) => {
      const rel = c.relative || c.path || "", slash = rel.lastIndexOf("/");
      return h("button", { class: "change-row", "aria-label": "Open diff " + (c.name || rel), onclick: () => post("openDiff", { path: c.path }) },
        h("span", { class: "change-path" }, h("strong", { text: c.name || fileName(rel) }), slash >= 0 ? h("span", { text: "  " + rel.slice(0, slash + 1) }) : null),
        h("span", { class: "delta" }, h("span", { class: "add", text: "+" + (c.added || 0) }), h("span", { class: "del", text: "-" + (c.removed || 0) })));
    }));
}

function undoTarget() {
  const edits = state.meta.edits || [];
  const last = edits[edits.length - 1];
  const p = (last && (last.Path || last.path)) || "";
  return "Restore " + (p ? shortPath(p) : "the last edit") + " byte for byte";
}
