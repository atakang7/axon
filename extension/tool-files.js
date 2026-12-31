// Finds the files and pictures a tool call produced, so the chat can show them
// under the call that made them.
const fs = require("fs");
const path = require("path");
const { NOT_VISUAL, inspectAttachmentPath, isImageExtension, localPath, parseArgs } = require("./media/session-history.js");

const IMAGE_PATH = /(?:(?<![A-Za-z])[A-Za-z]:[\\/]|\.{0,2}\/)?[^\s"'`<>|*?:()\[\]]+\.(?:png|jpe?g|webp|gif)\b/gi;

// Files the agent produced or downloaded, shown as cards under its answer.
const MAX_TOOL_FILES = 20;
const SAVED_FILE = /^\[file saved to (.+)\]$/;
const OUTPUT_EXT = "pdf|docx?|xlsx?|pptx?|odt|ods|odp|rtf|csv|tsv|parquet|sqlite|html?|md|epub|ics|svg|psd|zip|rar|7z|tar|gz|tgz|iso|exe|msi|apk|aab|dmg|deb|rpm|jar|whl|vsix|mp3|wav|m4a|flac|ogg|mp4|webm|mov|mkv|avi|ttf|otf|ipynb";
const PATH_START = "(?:(?<![A-Za-z])[A-Za-z]:[\\\\/]|\\.{0,2}\\/|~\\/)?";
const OUTPUT_TYPES = new RegExp(`\\.(?:${OUTPUT_EXT})$`, "i");
const OUTPUT_PATH = new RegExp(`${PATH_START}[^\\s"'\`<>|*?:()\\[\\]]+\\.(?:${OUTPUT_EXT})\\b`, "gi");
const ANY_PATH = new RegExp(`${PATH_START}[^\\s"'\`<>|*?:()\\[\\]]+\\.[A-Za-z0-9]{1,8}\\b`, "g");
const SAFE_TO_OPEN = /\.(?:pdf|docx|xlsx|pptx|odt|ods|odp|rtf|csv|tsv|html?|md|txt|json|epub|ics|zip|rar|7z|tar|gz|tgz|mp3|wav|m4a|flac|ogg|mp4|webm|mov|mkv|avi|png|jpe?g|gif|webp)$/i;
const PARTIAL_DOWNLOAD = /\.(?:crdownload|tmp|part|partial|download)$/i;
const BROWSER_ACTIONS = new Set(["click", "batch", "new_page", "navigate_page", "press_key", "fill_form", "form_autopilot", "evaluate_script"]);

// addToolFiles is addToolImages for any other file.
function addToolFiles(event, paths, cwd, newerThan = 0, createdOnly = false) {
  const added = [];
  for (const raw of paths) {
    if ((event.files || []).length >= MAX_TOOL_FILES) break;
    const file = localPath(raw, cwd);
    if (!file || /[\\/](?:node_modules|\.git)[\\/]/.test(file) || (event.files || []).some((known) => known.path === file)) continue;
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile() || !stat.size) continue;
      // An unpacked or copied file keeps its old write time.
      if ((createdOnly ? stat.birthtimeMs : Math.max(stat.mtimeMs, stat.birthtimeMs)) < newerThan) continue;
      const item = { path: file, name: path.basename(file), size: stat.size, openable: SAFE_TO_OPEN.test(file) };
      event.files = [...(event.files || []), item];
      added.push(item);
    } catch { /* not on disk */ }
  }
  return added;
}

// findPaths lists the local paths a text names, tried from each folder. Quoted
// ones may hold spaces, and a URL stands for the file it would be saved as.
function findPaths(text, pattern, folders) {
  const found = new Set();
  const quoted = [...text.matchAll(/(["'`])([^"'`\n]{1,400}\.[A-Za-z0-9]{1,8})\1/g)].map((match) => match[2])
    .filter((value) => /\s/.test(value) && !value.includes("://") && new RegExp(pattern.source + "$", "i").test(value));
  for (const raw of [...(text.match(pattern) || []).slice(0, 200), ...quoted]) {
    const name = raw.startsWith("//") ? path.posix.basename(raw) : raw;
    for (const folder of folders) { const file = localPath(name, folder); if (file) found.add(file); }
  }
  return [...found];
}

// Any file of a kind a call names, such as one a script in bash wrote. Only
// worth showing when the call made it, so callers pass its start time.
function mentionedPaths(event, cwd, pattern) {
  if (NOT_VISUAL.has(event.name)) return [];
  const command = String(parseArgs(event.args).command || "").slice(0, 20000);
  const folders = [cwd || "."];
  for (const match of command.matchAll(/(?:^|[;&|(\n])\s*(?:cd|Set-Location)\s+(?:"([^"]+)"|'([^']+)'|([^\s;&|)]+))/g)) {
    const folder = localPath(match[1] || match[2] || match[3], folders[folders.length - 1]);
    if (folder && folders.length < 5) folders.push(folder);
  }
  return findPaths(String(event.result || "").slice(0, 20000) + "\n" + command, pattern, folders);
}

function readToolImage(file) {
  return isImageExtension(file) ? inspectAttachmentPath(file, true)?.preview || "" : "";
}

function sanitizeAttachmentName(name, mime) {
  const clean = path.basename(String(name || "")).replace(/[^a-zA-Z0-9._-]/g, "_");
  if (clean && path.extname(clean)) return clean;
  const ext = ({ "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif", "image/png": ".png" })[String(mime || "").toLowerCase()] || ".png";
  return (clean || "pasted-image") + (String(mime || "").startsWith("image/") ? ext : "");
}

module.exports = {
  ANY_PATH, BROWSER_ACTIONS, IMAGE_PATH, OUTPUT_PATH, OUTPUT_TYPES, PARTIAL_DOWNLOAD, SAFE_TO_OPEN, SAVED_FILE,
  addToolFiles, findPaths, mentionedPaths, readToolImage, sanitizeAttachmentName
};
