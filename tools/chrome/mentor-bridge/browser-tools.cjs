// Runs the browser tools in the Chrome the agent picked.

"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const { SESSION_TAG, tabLabel } = require("./session.cjs");
const { HUBS, LOCAL_HUB } = require("./hub-config.cjs");
const { callExtension, confirmHub, discoverHubs, discovered, hubGetStatus } = require("./hub-client.cjs");
const hubClient = require("./hub-client.cjs");
const { leaseHub } = require("./lease.cjs");
const {
  DOWNLOAD_ACTIONS,
  PAGE_AFTER_DOWNLOAD_MS,
  downloadNote,
  startDownloadWatch,
  withDownloadNote,
} = require("./downloads.cjs");
const { formAutopilot } = require("./form-autopilot.cjs");

// The Chrome this agent picked by name; null is the default one.
let pickedHub = null;

async function pickHub(browser) {
  const want = String(browser || "").trim().toLowerCase();
  if (!want) return pickedHub;
  const named = () => HUBS.find((h) => h.name.toLowerCase() === want) || discovered.get(want);
  // A hub also answers to its machine's own name (zperson for pc).
  const own = async () => { for (const h of HUBS) { const st = await hubGetStatus(700, h).catch(() => null); if (st && String(st.name || "").toLowerCase() === want) return h; } return null; };
  const hub = named() || (await own()) || (await discoverHubs(), named());
  if (!hub) throw new Error(HUBS.length > 1 ? `Unknown browser "${browser}". Use ${HUBS.map((h) => h.name).join(" or ")}.` : `Unknown browser "${browser}". Only ${(HUBS[0] || LOCAL_HUB).name || "this machine's"} Chrome is set up here; leave browser out.`);
  return hub;
}

// Later calls stay in the Chrome picked here until another is named.
async function useHub(browser) {
  const hub = await pickHub(browser);
  if (hub !== pickedHub) { await confirmHub(hub); pickedHub = hub; }
  leaseHub(hub);
}

async function handleBrowserTool(name, { browser, ...args } = {}) {
  globalThis.__cxUsedBrowser = true;
  if (name !== "batch") await useHub(browser);
  const hub = pickedHub;
  const callChrome = (command, params, timeoutMs) => callExtension(command, params, timeoutMs, hub);
  const sessionKey = process.env.AXON_SESSION_KEY || process.cwd();
  const groupName = process.env.AXON_GROUP_NAME || path.basename(sessionKey) || "";
  const groupTitle = groupName ? `Axon · ${groupName.slice(0, 18)}` : "Axon";
  const groupParams = {
    groupKey: `axon-surf:${SESSION_TAG}`,
    groupTitle,
    groupColor: "orange",
    tabLabel: tabLabel("surf"),
    ...args,
  };

  if (name === "batch") {
    const acts = Array.isArray(args.actions) ? args.actions : [];
    if (!acts.length) throw new Error("batch: actions is empty");
    const out = [];
    for (let i = 0; i < acts.length; i++) {
      const a = acts[i] || {};
      const tool = String(a.tool || a.name || "");
      if (!tool || tool === "batch") { out.push(`${i + 1}. ${tool || "?"}: skipped (invalid tool)`); continue; }
      let r;
      const { tool: _t, name: _n, args: _a, arguments: _g, ...flat } = a;
      const aa = a.args || a.arguments || flat;
      if (/^(click|hover|fill|fill_form|upload_file|navigate_page|type_text|form_autopilot)$/.test(tool) && !Object.keys(aa).length) { out.push(`${i + 1}. ${tool}: skipped (no arguments; put them inside the same item: {tool, args})`); continue; }
      try { r = String(await handleBrowserTool(tool, a.args || a.arguments || flat)); }
      catch (e) { out.push(`${i + 1}. ${tool}: FAILED: ${e instanceof Error ? e.message : String(e)}`); if (i < acts.length - 1) out.push(`(stopped; ${acts.length - i - 1} action(s) not run)`); break; }
      const last = i === acts.length - 1;
      out.push(`${i + 1}. ${tool}: ${last ? r : r.split("\n")[0].slice(0, 400)}`);
    }
    return out.join("\n");
  }

  if (name === "form_autopilot") return formAutopilot(args, handleBrowserTool);

  if (name === "upload_file") {
    let p = String(args.path || "");
    if (/^\/[a-z]\//i.test(p) && process.platform === "win32") p = p[1] + ":" + p.slice(2);
    const buf = fs.readFileSync(path.resolve(p));
    if (buf.length > 15 * 1024 * 1024) throw new Error("File too large (>15MB)");
    const ext = path.extname(p).toLowerCase();
    const mime = { ".pdf": "application/pdf", ".doc": "application/msword", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".txt": "text/plain" }[ext] || "application/octet-stream";
    const res = await callChrome("upload_file", { ...groupParams, path: undefined, fileName: path.basename(p), mime, b64: buf.toString("base64") }, 30000);
    return String(res?.text || res || "uploaded");
  }

  if (name === "drag") {
    // The extension has no drag command: replay HTML5 drag events in the page.
    // from/to are CSS selectors or the element's visible text.
    const fn = `() => { const find = (q) => { try { const e = document.querySelector(q); if (e) return e; } catch {} return [...document.querySelectorAll("body *")].reverse().find((e) => (e.textContent || "").trim() === q) || null; };
      const a = find(${JSON.stringify(String(args.from || ""))}), b = find(${JSON.stringify(String(args.to || ""))});
      if (!a || !b) return "drag: not found " + (!a ? "from" : "to");
      const dt = new DataTransfer(); const ev = (el, t) => el.dispatchEvent(new DragEvent(t, { bubbles: true, cancelable: true, dataTransfer: dt }));
      ev(a, "dragstart"); ev(b, "dragenter"); ev(b, "dragover"); ev(b, "drop"); ev(a, "dragend");
      return "dragged " + (a.id || a.tagName) + " -> " + (b.id || b.tagName) + "; target now: " + (b.textContent || "").trim().slice(0, 60); }`;
    const res = await callChrome("evaluate_script", { ...groupParams, function: fn }, 15000);
    return String(res?.text || res?.result || res || "dragged");
  }

  if (name === "focus_tab") {
    const waitMs = Math.max(0, Math.min(3000, Number(args.waitMs ?? 400) || 400));
    const focusParams = { ...groupParams, active: true, focus: true };
    let res;
    try {
      res = await callChrome("focus_tab", focusParams, 15000);
    } catch (e) {
      if (!/unknown command/i.test(String(e?.message || e))) throw e;
      // Fallback for older browser extensions without native focus_tab:
      // select the tab with active/focus flags and fire focus/visibility hooks in-page.
      if (args.pageId != null) {
        try { await callChrome("select_page", focusParams, 15000); } catch {}
      }
      const fn = `() => { try { window.focus(); } catch {} try { window.dispatchEvent(new Event("focus")); document.dispatchEvent(new Event("visibilitychange")); } catch {} return { url: location.href, title: document.title, visibilityState: document.visibilityState, hasFocus: document.hasFocus() }; }`;
      res = await callChrome("evaluate_script", { ...groupParams, function: fn }, 15000);
    }
    if (waitMs > 0) await new Promise((r) => setTimeout(r, waitMs));
    return String(res?.text || (typeof res === "string" ? res : JSON.stringify(res)));
  }

  if (name === "take_screenshot") {
    let res;
    try { res = await callChrome("take_screenshot", groupParams, 20000); } catch (e) { res = { error: e.message }; }
    if (!String(res?.dataUrl || "").includes(",")) {
      throw new Error(`Failed to capture tab: ${res?.error || "no image"}`);
    }
    const dataUrl = String(res?.dataUrl || "");
    const comma = dataUrl.indexOf(",");
    if (comma < 0) throw new Error("Failed to capture screenshot data.");
    const png = Buffer.from(dataUrl.slice(comma + 1), "base64");
    const outDir = path.join(process.env.AXON_DATA_DIR || path.join(os.homedir(), ".local", "share", "agent"), "axon-screenshots"); // kept, not temp
    fs.mkdirSync(outDir, { recursive: true });
    const targetPath = args.filePath
      ? path.resolve(String(args.filePath))
      : path.join(outDir, `shot-${Date.now()}.png`);
    fs.mkdirSync(path.dirname(targetPath), { recursive: true });
    fs.writeFileSync(targetPath, png);
    return `Captured screenshot of ${res.url || "page"} (${res.title || ""})\n[screenshot saved to ${targetPath}]`;
  }

  if (name === "evaluate_script" && args.filePath) {
    const { filePath, timeout, ...params } = groupParams;
    const res = await callChrome(name, params, Math.max(5, Number(timeout) || 300) * 1000);
    const text = String(res?.text ?? "");
    const target = path.resolve(String(filePath));
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target + ".tmp", text);
    fs.renameSync(target + ".tmp", target);
    return `Saved the result (${Buffer.byteLength(text)} bytes) to ${target}`;
  }

  // Say which Chrome answered, so the agent never mistakes one for the other.
  const where = HUBS.length > 1 && /^(new_page|select_page|list_pages)$/.test(name) ? () => `[${(hub || hubClient.defaultHub).name || "this machine's"} browser] ` : () => "";
  // Another machine's Chrome saves its downloads there, not in this Downloads folder.
  if (!DOWNLOAD_ACTIONS.has(name) || (hub && !hub.local)) {
    const res = await callChrome(name, groupParams, 30000);
    return where() + (res?.text || JSON.stringify(res));
  }
  startDownloadWatch();
  const call = callChrome(name, groupParams, 30000).then((res) => where() + (res?.text || JSON.stringify(res)));
  if (/^(navigate_page|new_page)$/.test(name)) {
    // Opening a file's own address downloads it and loads no page, and the
    // extension would wait its full time for one. A page that also starts a
    // download still gets a moment to finish.
    let settled = false;
    const result = call.then((value) => ({ value }), (error) => ({ error })).finally(() => { settled = true; });
    let note = "";
    while (!settled && !/downloaded:/.test(note)) {
      await Promise.race([result, new Promise((r) => setTimeout(r, 100))]);
      note = (await downloadNote(false)) || note;
    }
    const out = await Promise.race([result, new Promise((r) => setTimeout(r, note ? PAGE_AFTER_DOWNLOAD_MS : 30000, {}))]);
    if (out.error && !note) note = await downloadNote(true);
    if (out.error && !note) throw out.error;
    if (!out.value) return `The address is a file, so no page opened${note}`;
    return withDownloadNote(out.value, note || await downloadNote(false));
  }
  const text = await call;
  return withDownloadNote(text, await downloadNote(/no visible change/.test(text)));
}

module.exports = { handleBrowserTool };
