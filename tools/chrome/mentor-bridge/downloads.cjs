// Reports files that land in the downloads folder during a browser call.

"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

// Chrome saves downloads without a word to the page, so a click that worked
// reads as "no visible change". The Downloads folder tells what really happened.
const DOWNLOAD_ACTIONS = new Set(["click", "press_key", "navigate_page", "new_page", "evaluate_script", "take_snapshot", "wait_for"]);
const DOWNLOAD_WAIT_MS = 500;
const PAGE_AFTER_DOWNLOAD_MS = 1500;
const dl = { known: null, last: 0, started: new Set() };
const downloadsDir = () => process.env.AXON_DOWNLOADS_DIR || path.join(os.homedir(), "Downloads");

function startDownloadWatch() {
  // After a long pause whatever is new there is the user's own.
  if (!dl.known || Date.now() - dl.last > 600000) {
    try { dl.known = new Set(fs.readdirSync(downloadsDir())); } catch { dl.known = null; }
    dl.started.clear();
  }
  dl.last = Date.now();
}

function newDownloads() {
  const done = [], running = [];
  if (!dl.known) return { done, running };
  let names = [];
  try { names = fs.readdirSync(downloadsDir()); } catch { /* folder gone */ }
  for (const name of names) {
    if (dl.known.has(name)) continue;
    if (/\.crdownload$/i.test(name)) { if (!dl.started.has(name)) running.push(name); continue; }
    if (/\.(tmp|part)$/i.test(name)) continue;
    const file = path.join(downloadsDir(), name);
    // Chrome holds the final name with an empty file until the data is in.
    try { const st = fs.statSync(file); if (!st.isFile() || !st.size) continue; } catch { continue; }
    dl.known.add(name);
    done.push(file);
  }
  return { done, running };
}

// downloadNote says what landed since the last call. wait gives a click that
// changed nothing a moment for its file to arrive.
async function downloadNote(wait) {
  const until = Date.now() + (wait ? DOWNLOAD_WAIT_MS : 0);
  let found = newDownloads();
  while (!found.done.length && Date.now() < until) {
    await new Promise((r) => setTimeout(r, 40));
    found = newDownloads();
  }
  if (found.done.length) return ` -> downloaded: ${found.done.map((f) => JSON.stringify(f).replace(/\\\\/g, "\\")).join(", ")}`;
  if (!found.running.length) return "";
  found.running.forEach((name) => dl.started.add(name));
  return " -> download started, still running; the next browser call reports the file when it is done";
}

// The note goes on the first line, the only one batch keeps of each step.
function withDownloadNote(text, note) {
  if (!note) return text;
  const [first, ...rest] = String(text).split("\n");
  return [first.replace(/ -> no visible change.*$/, "") + note, ...rest].join("\n");
}

module.exports = {
  startDownloadWatch,
  downloadNote,
  withDownloadNote,
  DOWNLOAD_ACTIONS,
  PAGE_AFTER_DOWNLOAD_MS,
};
