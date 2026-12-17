#!/usr/bin/env node
/**
 * Axon Unified Chrome Extension Bridge & Hub (Zero Test Browser, Zero Debugging)
 *
 * Connects to the user's EXISTING Chrome via the Axon Browser Bridge MV3 Extension
 * over a local loopback Hub (127.0.0.1:19335).
 *
 * - Never launches a separate automated/test Chrome instance.
 * - Never requires chrome://inspect/#remote-debugging or chrome.debugger.
 * - Isolates all tabs inside named Chrome Tab Groups ("Axon" & "Axon · Mentor").
 * - Runs under IsolateEnv: true so zero Axon API keys or .env secrets enter this process.
 */

"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const http = require("node:http");
const crypto = require("node:crypto");
// All axon sessions share one Chrome tab group ("Axon"); each owns its
// tabs by key and labels their titles with its id. axon passes a per-agent id,
// so two agents in one folder never share tabs.
const SESSION_TAG = String(process.env.AXON_AGENT_ID || "").replace(/[^\w-]/g, "").slice(0, 8) ||
  crypto.createHash("sha1").update(String(process.env.AXON_SESSION_KEY || process.cwd())).digest("hex").slice(0, 4);
const tabLabel = (role) => `${SESSION_TAG}·${role}`;
const COUNCIL_KEY = `axon-council:${SESSION_TAG}`;
const COUNCIL_TITLE = `Axon · Council ${SESSION_TAG}`;
const cp = require("node:child_process");
const readline = require("node:readline");

const LOCAL_HUB_HOST = "127.0.0.1";
const LOCAL_HUB_PORT = Number(process.env.AXON_CHROME_HUB_PORT || 19335);
// AXON_CHROME_HUB="pc=host:port,lab=host:port" names the Chromes an agent can use: the user's PC, then the
// lab's. "pc=local" is this machine's own. The first that answers is the default, with this machine's own hub as
// the last resort; a browser picked by name is never swapped for another. Names left out are pc, lab, in order.
// Each hub says who it is (AXON_HUB_NAME, else the machine's name), so an agent can pick one it found.
const HUB_NAME = String(process.env.AXON_HUB_NAME || os.hostname() || "hub").trim().toLowerCase();
const LOCAL_HUB = { name: "", host: LOCAL_HUB_HOST, port: LOCAL_HUB_PORT, local: true, confirmed: false };
const HUBS = String(process.env.AXON_CHROME_HUB || "").split(",").map((h) => h.trim()).filter(Boolean).map((entry, i) => {
  const eq = entry.indexOf("="), name = eq > 0 ? entry.slice(0, eq).trim() : ["pc", "lab"][i] || `browser${i + 1}`;
  const addr = entry.slice(eq + 1).trim(), colon = addr.lastIndexOf(":");
  if (addr === "local") return Object.assign(LOCAL_HUB, { name });
  return { name, host: colon > 0 ? addr.slice(0, colon) : addr, port: (colon > 0 && Number(addr.slice(colon + 1))) || LOCAL_HUB_PORT, confirmed: false };
});
let defaultHub = HUBS[0] || LOCAL_HUB;
const HOME = process.env.SNAP_REAL_HOME || os.homedir();
const CONFIG_DIR = [path.join(HOME, ".config", "axon"), path.join(HOME, ".config", "axon")].find((d) => fs.existsSync(d)) || path.join(HOME, ".config", "axon");
const BOXES_PATH = path.join(CONFIG_DIR, "mentor-boxes.json");
const THREADS_PATH = path.join(CONFIG_DIR, "mentor-threads.json");
const BROTHER_PATH = path.join(CONFIG_DIR, "brother-threads.json");
// Brother's chat belongs to one axon session (agent), not to the folder:
// two agents in one workspace are unrelated unless an orchestrator links them.
const brotherThreadKey = () => process.env.AXON_AGENT_ID
  ? `agent:${String(process.env.AXON_AGENT_ID).replace(/[^\w-]/g, "")}#brother`
  : (process.env.AXON_SESSION_KEY || process.cwd()) + "#brother";
const EXT_DIR = path.join(CONFIG_DIR, "chrome-extension");

// The hub outlives axon updates, so a start replaces one that runs older code than this file.
// Raise it with every change to the hub or the frame decoder (hub-version.test.js checks).
const HUB_VERSION = 2;

const WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";

const trace = (...a) => process.env.MENTOR_TRACE && console.error("[trace " + new Date().toISOString().slice(17, 23) + "]", ...a);
function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

// ---------------------------------------------------------------------------
// Minimal RFC 6455 WebSocket Server Framing (Zero npm dependencies)
// ---------------------------------------------------------------------------

function encodeWsFrame(text, opcode = 0x01) {
  const payload = Buffer.from(text, "utf8");
  const len = payload.length;
  let header;
  if (len < 126) {
    header = Buffer.alloc(2);
    header[0] = 0x80 | opcode;
    header[1] = len;
  } else if (len < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | opcode;
    header[1] = 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | opcode;
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  return Buffer.concat([header, payload]);
}

function attachWsDecoder(socket, onMessage, onClose) {
  let buf = Buffer.alloc(0);
  let closed = false;
  let frags = [];
  const finish = () => {
    if (closed) return;
    closed = true;
    onClose();
  };
  socket.on("data", (chunk) => {
    buf = Buffer.concat([buf, chunk]);
    while (buf.length >= 2) {
      const b0 = buf[0];
      const b1 = buf[1];
      const opcode = b0 & 0x0f;
      const masked = (b1 & 0x80) !== 0;
      let payloadLen = b1 & 0x7f;
      let offset = 2;
      if (payloadLen === 126) {
        if (buf.length < 4) return;
        payloadLen = buf.readUInt16BE(2);
        offset = 4;
      } else if (payloadLen === 127) {
        if (buf.length < 10) return;
        payloadLen = Number(buf.readBigUInt64BE(2));
        offset = 10;
      }
      const maskLen = masked ? 4 : 0;
      if (buf.length < offset + maskLen + payloadLen) return;
      let payload = buf.subarray(offset + maskLen, offset + maskLen + payloadLen);
      if (masked) {
        const mask = buf.subarray(offset, offset + 4);
        const unmasked = Buffer.allocUnsafe(payloadLen);
        for (let i = 0; i < payloadLen; i++) unmasked[i] = payload[i] ^ mask[i & 3];
        payload = unmasked;
      }
      buf = buf.subarray(offset + maskLen + payloadLen);
      if (opcode === 0x08) {
        try { socket.end(encodeWsFrame("", 0x08)); } catch { /* ignore */ }
        finish();
        return;
      }
      if (opcode === 0x09) {
        try { socket.write(encodeWsFrame(payload.toString("utf8"), 0x0a)); } catch { /* ignore */ }
        continue;
      }
      // Chrome splits large messages (screenshots) into a text frame plus continuation frames; join them on FIN.
      const fin = (b0 & 0x80) !== 0;
      if (opcode === 0x01 || opcode === 0x00) {
        if (opcode === 0x01) frags = [];
        frags.push(payload);
        if (fin) { const text = Buffer.concat(frags).toString("utf8"); frags = []; onMessage(text); }
      }
    }
  });
  socket.on("close", finish);
  socket.on("end", finish);
  socket.on("error", finish);
}

// ---------------------------------------------------------------------------
// Persistent Local Hub Daemon (127.0.0.1:19335)
// ---------------------------------------------------------------------------

function runHubDaemon() {
  let extSocket = null;
  let extMeta = { version: "", ownedCount: 0, connectedAt: "" };
  let nextId = 1;
  const pending = new Map();
  let councilLockOwner = "";
  let councilLockTimer = null;
  const councilWaiters = [];
  let councilLockPid = 0;
  // A holder that died (killed agent, crashed MCP) frees the lock within 1s
  // instead of stalling every later council call for the 130s lease.
  setInterval(() => {
    if (!councilLockOwner || !councilLockPid) return;
    try { process.kill(councilLockPid, 0); } catch (e) { if (e.code === "ESRCH") releaseCouncilLock(councilLockOwner); }
  }, 1000).unref();

  const releaseCouncilLock = (owner) => {
    if (owner && councilLockOwner && councilLockOwner !== owner) return;
    clearTimeout(councilLockTimer);
    councilLockTimer = null;
    councilLockOwner = "";
    const next = councilWaiters.shift();
    if (next) next();
  };

  const failPending = (reason) => {
    for (const [, p] of pending) {
      clearTimeout(p.timer);
      p.reject(new Error(reason));
    }
    pending.clear();
  };

  const server = http.createServer((req, res) => {
    if (req.method === "GET" && req.url === "/status") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({
        ok: true,
        hubPid: process.pid,
        hubVersion: HUB_VERSION,
        name: HUB_NAME,
        extensionConnected: Boolean(extSocket && !extSocket.destroyed),
        extensionVersion: extMeta.version,
        ownedCount: extMeta.ownedCount,
        extensionPath: EXT_DIR,
      }));
      return;
    }

    if (req.method === "POST" && req.url.startsWith("/council-lock")) {
      const token = crypto.randomUUID();
      const pid = Number(new URL(req.url, "http://h").searchParams.get("pid")) || 0;
      const grant = () => {
        // A waiter that hung up (its process died) must not take the lock.
        if (res.destroyed || res.writableEnded || req.socket.destroyed) { releaseCouncilLock(""); return; }
        councilLockOwner = token;
        councilLockPid = pid;
        councilLockTimer = setTimeout(() => releaseCouncilLock(token), 130000);
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ ok: true, token }));
      };
      if (!councilLockOwner) grant();
      else councilWaiters.push(grant);
      return;
    }

    if (req.method === "POST" && req.url === "/council-unlock") {
      let body = "";
      req.setEncoding("utf8");
      req.on("data", (c) => { body += c; });
      req.on("end", () => {
        let parsed = {};
        try { parsed = JSON.parse(body || "{}"); } catch { /* ignore */ }
        releaseCouncilLock(parsed.token || "");
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ ok: true }));
      });
      return;
    }

    if (req.method === "POST" && req.url === "/call") {
      let body = "";
      req.setEncoding("utf8");
      req.on("data", (c) => { body += c; });
      req.on("end", async () => {
        let parsed;
        try { parsed = JSON.parse(body || "{}"); } catch {
          res.writeHead(400, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ ok: false, error: "Invalid JSON" }));
          return;
        }
        // The extension reconnects within seconds after a reload or a Chrome
        // start; wait for it instead of failing the agent's first call.
        for (let i = 0; i < 30 && (!extSocket || extSocket.destroyed); i++) {
          await new Promise((r) => setTimeout(r, 500));
        }
        if (!extSocket || extSocket.destroyed) {
          res.writeHead(503, { "Content-Type": "application/json" });
          res.end(JSON.stringify({
            ok: false,
            code: "EXTENSION_NOT_CONNECTED",
            error: `Axon Browser Bridge Chrome extension is not connected yet. Click "Connect Extension" in the Axon Inspector (or load ${EXT_DIR} as unpacked in chrome://extensions) — uses your existing Chrome with isolated Tab Groups and zero debugging.`,
          }));
          return;
        }
        const id = nextId++;
        const timeoutMs = Number(parsed.timeoutMs) || 35000;
        try {
          const result = await new Promise((resolve, reject) => {
            const timer = setTimeout(() => {
              pending.delete(id);
              reject(new Error(`Extension command '${parsed.command}'${parsed.params?.op ? ` op=${parsed.params.op}` : ""}${parsed.params?.tabId != null ? ` tab=${parsed.params.tabId}` : ""} timed out after ${timeoutMs}ms: Chrome or the page is busy (many agent tabs loading, a hung page, or a throttled background tab). Retrying once is reasonable; repeated timeouts mean the tab is stuck.`));
            }, timeoutMs);
            pending.set(id, { resolve, reject, timer });
            extSocket.write(encodeWsFrame(JSON.stringify({
              type: "request",
              id,
              command: parsed.command,
              params: parsed.params || {},
            })));
          });
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ ok: true, result }));
        } catch (err) {
          res.writeHead(500, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ ok: false, error: err instanceof Error ? err.message : String(err) }));
        }
      });
      return;
    }

    res.writeHead(404);
    res.end();
  });

  server.on("upgrade", (req, socket) => {
    if (req.url !== "/extension") {
      socket.destroy();
      return;
    }
    const key = req.headers["sec-websocket-key"];
    if (!key) {
      socket.destroy();
      return;
    }
    const accept = crypto.createHash("sha1").update(key + WS_GUID).digest("base64");
    socket.write(
      "HTTP/1.1 101 Switching Protocols\r\n" +
      "Upgrade: websocket\r\n" +
      "Connection: Upgrade\r\n" +
      `Sec-WebSocket-Accept: ${accept}\r\n\r\n`
    );
    socket.setNoDelay(true);
    if (extSocket && extSocket !== socket) {
      try { extSocket.destroy(); } catch { /* ignore */ }
    }
    extSocket = socket;
    extMeta = { version: "", ownedCount: 0, connectedAt: new Date().toISOString() };

    attachWsDecoder(socket, (raw) => {
      let msg;
      try { msg = JSON.parse(raw); } catch { return; }
      if (msg.type === "hello") {
        extMeta.version = msg.extensionVersion || "";
        extMeta.ownedCount = msg.ownedCount || 0;
        return;
      }
      if (msg.type === "ping") {
        try { socket.write(encodeWsFrame(JSON.stringify({ type: "pong", ts: Date.now() }))); } catch { /* ignore */ }
        return;
      }
      if (msg.type === "response" && msg.id) {
        const p = pending.get(msg.id);
        if (!p) return;
        pending.delete(msg.id);
        clearTimeout(p.timer);
        if (msg.ok) p.resolve(msg.result);
        else p.reject(new Error(msg.error || "Extension command failed"));
      }
    }, () => {
      if (extSocket === socket) {
        extSocket = null;
        failPending("Chrome extension disconnected.");
      }
    });
  });

  server.keepAliveTimeout = 60000;
  server.on("connection", (s) => s.setNoDelay(true));
  server.on("error", () => process.exit(0));
  // AXON_CHROME_HUB_LISTEN=0.0.0.0 lets other machines (a lab app) use this Chrome.
  server.listen(LOCAL_HUB_PORT, process.env.AXON_CHROME_HUB_LISTEN || LOCAL_HUB_HOST);
}

// ---------------------------------------------------------------------------
// Hub Client Helpers
// ---------------------------------------------------------------------------

const hubAgent = new http.Agent({ keepAlive: true, maxSockets: 16 });

function hubGetStatus(timeoutMs = 800, hub = defaultHub) {
  return new Promise((resolve) => {
    const req = http.get({ host: hub.host, port: hub.port, path: "/status", agent: hubAgent, timeout: timeoutMs }, (res) => {
      let data = "";
      res.setEncoding("utf8");
      res.on("data", (c) => { data += c; });
      res.on("end", () => {
        try {
          const parsed = JSON.parse(data);
          if (parsed && parsed.ok) hub.confirmed = true;
          resolve(parsed);
        } catch { resolve(null); }
      });
    });
    req.on("error", () => { hub.confirmed = false; resolve(null); });
    req.on("timeout", () => { req.destroy(); resolve(null); });
  });
}

// ensureHubRunning finds the Chrome to use: the configured ones in order, then this machine's own,
// then any hub a neighbor on the network runs (found when it is needed, see discoverHubs).
// A hub counts only while its extension is connected; this machine's hub is the last resort.
async function ensureHubRunning() {
  for (const hub of HUBS) {
    const st = hub.local ? await ensureLocalHub() : await hubGetStatus(2500, hub);
    if (st && st.ok && st.extensionConnected) { defaultHub = hub; return st; }
  }
  const own = HUBS.some((h) => h.local) ? null : await ensureLocalHub();
  if (own && own.extensionConnected) { defaultHub = LOCAL_HUB; return own; }
  const found = (await discoverHubs()).find((h) => h.status.extensionConnected);
  if (found) { defaultHub = found; return found.status; }
  defaultHub = LOCAL_HUB;
  return own || ensureLocalHub();
}

// neighborAddresses lists the IPv4 addresses this machine has talked to lately (its ARP/neighbor
// table, VPN peers included), skipping its own, multicast and broadcast ones.
function neighborAddresses() {
  let text = "";
  try { text = fs.readFileSync("/proc/net/arp", "utf8"); } catch {
    try { text = cp.execFileSync("arp", ["-a"], { encoding: "utf8", timeout: 2000, windowsHide: true }); } catch {}
  }
  const own = new Set(Object.values(os.networkInterfaces()).flat().map((i) => i && i.address));
  const seen = new Set();
  for (const ip of text.match(/\b\d{1,3}(?:\.\d{1,3}){3}\b/g) || []) {
    const [a, , , d] = ip.split(".").map(Number);
    if (own.has(ip) || a === 0 || a === 127 || a >= 224 || d === 0 || d === 255) continue;
    seen.add(ip);
  }
  return [...seen];
}

// discoverHubs knocks on the hub port of every neighbor at once and returns the ones that answer,
// named by what each hub says it is. It runs only when a Chrome is needed and none is at hand.
const discovered = new Map(); // name -> hub
async function discoverHubs(timeoutMs = 700) {
  const answers = await Promise.all(neighborAddresses().map(async (host) => {
    const hub = { name: "", host, port: LOCAL_HUB_PORT, confirmed: false };
    const status = await hubGetStatus(timeoutMs, hub);
    return status && status.ok ? Object.assign(hub, { name: String(status.name || host).toLowerCase(), status }) : null;
  }));
  const hubs = answers.filter(Boolean);
  for (const h of hubs) if (!discovered.has(h.name)) discovered.set(h.name, h);
  return hubs;
}

// confirmHub checks the one hub that was asked for, or finds the default one.
async function confirmHub(hub) {
  if (!hub) return ensureHubRunning();
  const st = hub.local ? await ensureLocalHub() : await hubGetStatus(2500, hub);
  if (!st || !st.ok || (!hub.local && st.extensionConnected === false)) {
    hub.confirmed = false;
    throw new Error(`The ${hub.name} browser is not reachable right now. Nothing was opened anywhere else.`);
  }
  return st;
}

async function ensureLocalHub() {
  const st = await hubGetStatus(600, LOCAL_HUB);
  if (st && st.ok) {
    if ((st.hubVersion || 0) >= HUB_VERSION || !st.hubPid) return st;
    // An older hub this process can't stop (another container's, such as
    // the lab's hub sidecar, or another user's) stays in use: starting a
    // second one would only take its port.
    try { process.kill(st.hubPid); } catch { return st; }
    LOCAL_HUB.confirmed = false;
    let gone = false;
    for (let i = 0; i < 20 && !(gone = !(await hubGetStatus(300, LOCAL_HUB))); i++) await sleep(50);
    if (!gone) return st;
  }
  const child = cp.spawn(process.execPath, [__filename, "--hub"], {
    detached: true,
    stdio: "ignore",
    windowsHide: true,
  });
  child.unref();
  let next = null;
  for (let i = 0; i < 15 && !(next && next.ok); i++) {
    await sleep(150);
    next = await hubGetStatus(600, LOCAL_HUB);
  }
  // A fresh hub: give this machine's Chrome one reconnect (every 2.5 s) to find it.
  for (let i = 0; next && next.ok && !next.extensionConnected && i < 12; i++) {
    await sleep(250);
    next = (await hubGetStatus(600, LOCAL_HUB)) || next;
  }
  return next && next.ok ? next : null;
}

function postHubCall(command, params, timeoutMs, hub) {
  return new Promise((resolve, reject) => {
    const payload = JSON.stringify({ command, params, timeoutMs });
    const req = http.request({
      host: hub.host,
      port: hub.port,
      path: "/call",
      method: "POST",
      agent: hubAgent,
      headers: {
        "Content-Type": "application/json",
        "Content-Length": Buffer.byteLength(payload),
      },
      timeout: timeoutMs + 2000,
    }, (res) => {
      let data = "";
      res.setEncoding("utf8");
      res.on("data", (c) => { data += c; });
      res.on("end", () => {
        let parsed;
        try { parsed = JSON.parse(data); } catch {
          reject(new Error(`Invalid hub response: ${data.slice(0, 120)}`));
          return;
        }
        hub.confirmed = true;
        if (parsed.ok) resolve(parsed.result);
        else reject(new Error(parsed.error || "Chrome extension call failed"));
      });
    });
    req.on("error", (err) => reject(err));
    req.on("timeout", () => { req.destroy(); reject(new Error("Hub request timed out")); });
    req.write(payload);
    req.end();
  });
}

// callExtension runs a command in the default Chrome, or in the one given as hub.
async function callExtension(command, params = {}, timeoutMs = 35000, hub = null) {
  if (!(hub || defaultHub).confirmed) await confirmHub(hub);
  try {
    return await postHubCall(command, params, timeoutMs, hub || defaultHub);
  } catch (err) {
    if (err && (err.code === "ECONNREFUSED" || err.code === "ECONNRESET" || err.code === "EPIPE")) {
      (hub || defaultHub).confirmed = false;
      await confirmHub(hub);
      return await postHubCall(command, params, timeoutMs, hub || defaultHub);
    }
    throw err;
  }
}

// ---------------------------------------------------------------------------
// Cached DOM Boxes + Backfirer + Frontier Tier Lock (Mentor / Maximizer)
// ---------------------------------------------------------------------------

const DEFAULT_BOXES = {
  version: 8,
  sites: {
    chatgpt: {
      name: "ChatGPT Web",
      host: "chatgpt.com",
      newUrl: "https://chatgpt.com/",
      newChat: "a[data-testid='create-new-chat-button'], button[data-testid='create-new-chat-button'], a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "paste",
      composer: "#prompt-textarea, div.ProseMirror[role='textbox'], [aria-label='Ask ChatGPT'], div[contenteditable='true'][id*='prompt'], textarea[placeholder*='Ask']",
      sendButton: "button[data-testid='send-button'], button[aria-label*='Send prompt' i], button[aria-label='Send'], form button[type='submit']",
      stopButton: "button[data-testid='stop-button'], button[aria-label*='Stop streaming' i], button[aria-label*='Stop generating' i], button[aria-label='Stop']",
      assistantTurn: "[data-response-body], [class*='MarkdownRoot-'], [class*='DilResponseRoot-'], [data-message-author-role='assistant'], article [data-message-author-role='assistant']",
      doneMarker: "button[aria-label='Read aloud'], button[aria-label='Feedback'], button[data-testid='copy-turn-action-button']",
      userMarker: "button[aria-label='Copy message'], [data-message-author-role='user']",
      modelBadge: "button[aria-label*='Select ChatGPT model' i], button[data-testid='model-switcher-dropdown-button'], button[aria-label*='Model selector' i]",
      frontierPatterns: ["select chatgpt model", "o3", "o4", "pro", "thinking", "gpt-5", "5.", "4.5", "chatgpt plus"],
      weakPatterns: ["mini", "instant", "3.5", "free"],
      preferredMenuTerms: ["Thinking", "Pro", "o3", "GPT-5"],
    },
    claude: {
      name: "Claude Web",
      host: "claude.ai",
      newUrl: "https://claude.ai/new",
      newChat: "a[href='/new'], a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "paste",
      composer: "[aria-label='Write your prompt to Claude'], div.ProseMirror[contenteditable='true'], fieldset div[contenteditable='true'], [data-testid='chat-input']",
      sendButton: "button[aria-label='Send message' i], button[data-testid='send-button']",
      stopButton: "button[aria-label*='Stop response' i], button[aria-label*='Stop' i], button[data-testid='stop-button']",
      assistantTurn: ".font-claude-response, .font-claude-message, [data-testid='assistant-message']",
      modelBadge: "button[aria-label^='Model:' i], button[data-testid='model-selector-dropdown']",
      frontierPatterns: ["opus", "sonnet", "extended", "thinking", "4.", "5."],
      weakPatterns: ["haiku"],
      preferredMenuTerms: ["Opus", "Sonnet"],
    },
    gemini: {
      name: "Gemini Web",
      host: "gemini.google.com",
      newUrl: "https://gemini.google.com/app",
      newChat: "[data-test-id='new-chat-button'] a, [data-test-id='new-chat-button'] button, a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "insertText",
      composer: "div[aria-label*='Enter a prompt' i], div.ql-editor[contenteditable='true'], rich-textarea div[contenteditable='true'], div[role='textbox'][contenteditable='true']",
      sendButton: "button.send-button, button[aria-label*='Send message' i], button[mattooltip*='Send' i]",
      stopButton: "button[aria-label='Stop response'], button[aria-label*='Stop response' i], button[aria-label*='Stop' i]",
      assistantTurn: "model-response, message-content, .model-response-text",
      modelBadge: "button[aria-label*='Open mode picker' i], button.input-area-switch, [data-test-id*='bard-mode-menu-button'], button[aria-label*='mode' i]",
      frontierPatterns: ["neon", "pro", "thinking", "ultra", "deep", "2.5 pro", "3 pro"],
      weakPatterns: ["flash-lite", "nano"],
      preferredMenuTerms: ["Neon", "Pro", "Thinking"],
    },
  },
};

function loadBoxes() {
  try {
    if (fs.existsSync(BOXES_PATH)) {
      const saved = JSON.parse(fs.readFileSync(BOXES_PATH, "utf8"));
      if (saved.version === DEFAULT_BOXES.version) {
        const merged = JSON.parse(JSON.stringify(DEFAULT_BOXES));
        for (const [k, v] of Object.entries(saved.sites || {})) {
          if (merged.sites[k]) Object.assign(merged.sites[k], v);
        }
        return merged;
      }
    }
    saveBoxes(DEFAULT_BOXES);
  } catch { /* fallback */ }
  return JSON.parse(JSON.stringify(DEFAULT_BOXES));
}

function saveBoxes(boxes) {
  fs.mkdirSync(CONFIG_DIR, { recursive: true });
  fs.writeFileSync(BOXES_PATH, JSON.stringify(boxes, null, 2) + "\n");
}

// In-memory session URL & active tab maps ONLY for explicit continue_thread=true or poll follow-ups.
// Never persisted to disk so fresh calls never reopen stale old chats!
const sessionLastUrls = {};
const sessionActiveTabs = {};
const sessionPollState = {};
const brotherTabIds = new Set();
const councilTabIds = new Set();
try { if (fs.existsSync(THREADS_PATH)) fs.unlinkSync(THREADS_PATH); } catch { /* ignore */ }

const PREWARM = process.env.AXON_PREWARM !== "0";
const BROTHER_KEY = `axon-brother:${SESSION_TAG}`;
const BROTHER_TITLE = `Axon · Brother ${SESSION_TAG}`;

// Ownership (RAII): every tab belongs to this axon session and dies with it.
//   brother: sticky, 1 session = 1 chat = 1 tab
//   council: one-shot, used once then closed, a fresh spare warms behind it
// Warm = tab open, composer mounted, tier checked; an ask on a warm tab goes
// straight to inject. No warm-up message: its ACK cost a model round trip
// (4-17 s), and an early ask raced it into the same chat and got "ACK" back.
const warmPromises = {}; // "brother:chatgpt" -> Promise<tabId|null>
const warmState = {};    // same key -> { tabId, tier, used }
const closedTabs = new Set();
const metrics = [];      // { role, site, warm, sentMs } per ask: call start -> prompt injected

const roleOf = (opts) => (opts.brother ? "brother" : "council");

// A council tab is done after its answer: close it and warm the next spare.
async function closeJudgeTab(tabId, siteKey, sessionKey, opts = {}) {
  if (tabId == null || opts.brother || brotherTabIds.has(tabId)) return;
  for (const m of Object.values(sessionActiveTabs)) for (const [s, id] of Object.entries(m || {})) if (id === tabId) delete m[s];
  const extCall = opts.callExtension || callExtension;
  const k = `council:${siteKey}`;
  if (warmState[k]?.tabId === tabId) { delete warmState[k]; delete warmPromises[k]; }
  councilTabIds.delete(tabId);
  await extCall("close_page", { groupKey: opts.groupKey || COUNCIL_KEY, pageId: tabId }, 5000).catch(() => {});
  if (PREWARM && !opts.callExtension && warmStarted) warmJudge(siteKey, "council");
}

function brotherSavedUrl(siteKey) {
  let url = sessionLastUrls[brotherThreadKey()]?.[siteKey] || "";
  if (!url) { try { url = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8"))[brotherThreadKey()] || ""; } catch { /* none yet */ } }
  return url;
}

function warmJudge(siteKey, role) {
  if (role !== "brother") return Promise.resolve(null); // only brother is prewarmed; council opens on demand
  const k = `${role}:${siteKey}`;
  if (warmPromises[k]) return warmPromises[k];
  if (!loadBoxes().sites[siteKey]) return Promise.resolve(null);
  const brother = role === "brother";
  warmPromises[k] = (async () => {
    const t0 = Date.now();
    const url = brother ? brotherSavedUrl(siteKey) : "";
    const sessionKey = brother ? brotherThreadKey() : (process.env.AXON_SESSION_KEY || process.cwd()) + "#warm";
    if (brother && url) {
      sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
      sessionLastUrls[sessionKey][siteKey] = url;
    }
    const r = await prepareAndInjectJudge(siteKey, "", sessionKey, {
      warming: true,
      brother,
      groupKey: brother ? BROTHER_KEY : COUNCIL_KEY,
      groupTitle: brother ? BROTHER_TITLE : COUNCIL_TITLE,
      groupColor: brother ? "blue" : "purple",
      continueThread: brother && Boolean(url),
    });
    if (!r?.ok || r.tabId == null) {
      // never leave a half-open tab behind: close it before the retry opens a new one
      if (r?.tabId != null) {
        brotherTabIds.delete(r.tabId); councilTabIds.delete(r.tabId);
        await callExtension("close_page", { groupKey: brother ? BROTHER_KEY : COUNCIL_KEY, pageId: r.tabId }, 5000).catch(() => {});
      }
      throw new Error(r?.error || "tab not ready");
    }
    if (brother) {
      brotherTabIds.add(r.tabId);
      const now = sessionLastUrls[sessionKey]?.[siteKey];
      if (now && now !== url) { try { const saved = (() => { try { return JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8")); } catch { return {}; } })(); saved[sessionKey] = now; fs.writeFileSync(BROTHER_PATH, JSON.stringify(saved, null, 2) + "\n"); } catch { /* best effort */ } }
    } else councilTabIds.add(r.tabId);
    warmState[k] = { tabId: r.tabId, tier: r.tier || "", used: false };
    trace(`prewarm ${k} tab=${r.tabId} ${Date.now() - t0}ms`);
    kickWatch();
    return r.tabId;
  })().catch((e) => {
    trace(`prewarm ${k} failed: ${e.message}`);
    // retry in 5 s (tab strip busy, hub hiccup)
    setTimeout(() => { if (warmPromises[k] && !warmState[k]) { delete warmPromises[k]; if (warmStarted) warmJudge(siteKey, role); } }, 5000).unref?.();
    return null;
  });
  return warmPromises[k];
}

let warmStarted = false;
let warmBoot = null; // the start-up warm-up; an ask that beats it waits, never races it
async function prewarmAll() {
  const st = await ensureHubRunning().catch(() => null);
  if (!st || !st.extensionConnected) return;
  warmStarted = true;
  startLease();
  const site = process.env.MENTOR_BROTHER || "chatgpt";
  if (site === "chatgpt") await callExtension("brother_warm", {}, 25000); // the one shared tab
  else await warmJudge(site, "brother");
}

// Lease: this axon session renews ownership every 10 s; when it dies the
// extension closes all of its tabs within 30 s.
let leaseTimer = null;
function startLease() {
  if (leaseTimer || !process.env.AXON_AGENT_ID) return;
  const renew = () => { for (const hub of hubsInUse()) callExtension("lease", { owner: SESSION_TAG }, 5000, hub).catch(() => {}); };
  renew();
  leaseTimer = setInterval(renew, 10000);
  leaseTimer.unref?.();
}
async function releaseAll() {
  // shutting down: stop the close watcher and warm-ups so released tabs are not reopened
  warmStarted = false; watchGen++; clearInterval(leaseTimer); leaseTimer = null;
  if (process.env.AXON_AGENT_ID) return callExtension("lease", { owner: SESSION_TAG, release: true }, 3000).catch(() => {});
  const toClose = [...new Set([...councilTabIds, ...brotherTabIds])];
  return Promise.all(toClose.map((pageId) => callExtension("close_page", { groupKey: COUNCIL_KEY, pageId }, 2500).catch(() => {})));
}

// Close events: the extension pushes a closed warm tab through a long poll;
// it is reopened at once (brother at its own chat, council as a new spare).
let watchGen = 0;
function kickWatch() {
  const gen = ++watchGen;
  (async () => {
    while (gen === watchGen) {
      const ids = Object.values(warmState).map((w) => w.tabId).filter((id) => id != null);
      if (!ids.length) return;
      const r = await callExtension("wait_tabs_closed", { tabIds: ids, timeoutMs: 20000 }, 26000).catch(() => null);
      if (!r) { await sleep(1000); continue; }
      for (const id of r.closed || []) {
        closedTabs.add(id);
        const k = Object.keys(warmState).find((key) => warmState[key].tabId === id);
        if (!k) continue;
        delete warmState[k]; delete warmPromises[k];
        brotherTabIds.delete(id); councilTabIds.delete(id);
        const [role, site] = k.split(":");
        if (!warmStarted) continue;
        trace(`warm tab closed ${k} tab=${id}: reopening`);
        warmJudge(site, role);
      }
    }
  })();
}

function classifyTier(badgeText, siteCfg) {
  const lower = String(badgeText || "").trim().toLowerCase();
  if (!lower) return { badge: "default", frontier: true, switched: false };
  const isWeak = (siteCfg.weakPatterns || []).some((w) => lower.includes(w));
  if (isWeak) return { badge: badgeText.trim(), frontier: false };
  const isFrontier = (siteCfg.frontierPatterns || []).some((f) => lower.includes(f));
  return { badge: badgeText.trim(), frontier: isFrontier || !isWeak };
}

async function mentorAction(tabId, op, cfg = {}, text = "", keepFocused = false, timeoutMs = 45000, extCall = callExtension) {
  const res = await extCall("mentor_action", { tabId, op, cfg, text, keepFocused }, timeoutMs);
  return res ? res.result : null;
}

async function backfireRepair(tabId, siteKey, boxes, extCall = callExtension) {
  const cfg = boxes.sites[siteKey];
  const discovered = await mentorAction(tabId, "backfire", cfg, "", false, 45000, extCall);
  const repaired = [];
  if (discovered && discovered.composer && !cfg.composer.includes(discovered.composer)) {
    cfg.composer = `${discovered.composer}, ${cfg.composer}`;
    repaired.push("composer");
  }
  if (discovered && discovered.sendButton && !cfg.sendButton.includes(discovered.sendButton)) {
    cfg.sendButton = `${discovered.sendButton}, ${cfg.sendButton}`;
    repaired.push("sendButton");
  }
  if (discovered && discovered.newChat && !String(cfg.newChat || "").includes(discovered.newChat)) {
    cfg.newChat = cfg.newChat ? `${discovered.newChat}, ${cfg.newChat}` : discovered.newChat;
    repaired.push("newChat");
  }
  if (discovered && discovered.assistantTurn && !cfg.assistantTurn.includes(discovered.assistantTurn)) {
    cfg.assistantTurn = `${discovered.assistantTurn}, ${cfg.assistantTurn}`;
    repaired.push("assistantTurn");
  }
  if (repaired.length) {
    cfg.lastBackfireAt = new Date().toISOString();
    saveBoxes(boxes);
  }
  return repaired;
}

async function verifyAndLockFrontierTier(tabId, siteCfg, initialBadge = "", extCall = callExtension) {
  const check = classifyTier(initialBadge, siteCfg);
  if (check.frontier) return { badge: check.badge || siteCfg.name + " Frontier", frontier: true, switched: false };
  const upgraded = await mentorAction(tabId, "upgrade_tier", siteCfg, "", false, 45000, extCall);
  if (upgraded) return { badge: upgraded, frontier: true, switched: true };
  return { badge: initialBadge || "unverified", frontier: false, switched: false };
}

async function prepareAndInjectJudge(siteKey, promptText, sessionKey, opts = {}) {
  const boxes = loadBoxes();
  const siteCfg = boxes.sites[siteKey];
  if (!siteCfg) throw new Error(`Unknown mentor site: ${siteKey}`);

  const extCall = opts.callExtension || callExtension;
  // A call made while the agent is still warming up waits for that tab; a warm
  // tab skips open, mount and tier checks and goes straight to inject.
  const wk = `${roleOf(opts)}:${siteKey}`;
  let warm = null;
  if (!opts.callExtension && !opts.warming) {
    if (opts.brother) await warmBoot;
    if (!warmPromises[wk] && warmStarted) warmJudge(siteKey, roleOf(opts));
    await warmPromises[wk];
    const ws = warmState[wk];
    if (ws && !ws.used && !closedTabs.has(ws.tabId) && (opts.brother || !opts.continueThread)) { warm = ws; if (!opts.brother) ws.used = true; }
  }
  if (warm) return injectInto(warm.tabId, siteKey, promptText, sessionKey, { ...opts, __warm: true }, boxes, extCall, { hasComposer: true, badge: warm.tier }, { badge: warm.tier, frontier: true, switched: false }, []);
  const continueThread = Boolean(opts.continueThread);
  const savedUrl = continueThread ? (sessionLastUrls[sessionKey]?.[siteKey] || "") : "";
  const tabInfo = await extCall("mentor_ensure_tab", {
    mentorGroupKey: opts.groupKey || COUNCIL_KEY,
    groupTitle: opts.groupTitle || COUNCIL_TITLE,
    groupColor: opts.groupColor || "purple",
    tabLabel: tabLabel(opts.brother ? "brother" : "council"),
    hostMatch: siteCfg.host,
    targetUrl: savedUrl || siteCfg.newUrl,
    reuseThreadUrl: savedUrl,
    // A thread this process never started is someone else's (an old task's
    // drift checks): continuing it made brother answer "ON_TRACK" to a new
    // request. No saved URL means a fresh chat.
    newThread: !continueThread || !savedUrl,
    clickNewChat: true,
    focusTab: Boolean(opts.focusTab),
  }, 25000);

  trace("ensure_tab done " + siteKey);
  // New chat on a tab already on the site: click the memorized "New chat"
  // element (no page load). Not found or no effect: rediscover it once, then
  // fall back to loading the new-chat URL.
  if (tabInfo.needsNewChat) {
    let nc = await mentorAction(tabInfo.tabId, "new_chat", siteCfg, "", false, 10000, extCall).catch(() => null);
    if (!nc?.ok) {
      const repaired = await backfireRepair(tabInfo.tabId, siteKey, boxes, extCall).catch(() => []);
      if (repaired.includes("newChat")) nc = await mentorAction(tabInfo.tabId, "new_chat", boxes.sites[siteKey], "", false, 10000, extCall).catch(() => null);
    }
    trace(`new chat click ${siteKey}: ${nc?.ok ? "ok" : (nc?.reason || "failed") + " -> navigate"}`);
    if (!nc?.ok) {
      await extCall("mentor_ensure_tab", { mentorGroupKey: opts.groupKey || COUNCIL_KEY, groupTitle: opts.groupTitle || COUNCIL_TITLE, groupColor: opts.groupColor || "purple", tabLabel: tabLabel(opts.brother ? "brother" : "council"), hostMatch: siteCfg.host, targetUrl: siteCfg.newUrl, newThread: true, forceNavigate: true, focusTab: false }, 25000);
    }
  }
  const tabId = tabInfo.tabId;
  if (!opts.warming && warmState[wk]?.tabId === tabId && !opts.brother) { delete warmState[wk]; delete warmPromises[wk]; }
  sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
  sessionActiveTabs[sessionKey][siteKey] = tabId;
  if (tabId != null) {
    if (opts.brother) brotherTabIds.add(tabId);
    else councilTabIds.add(tabId);
  }

  // Wait up to 8s for SPA hydration (Claude ProseMirror / Gemini Quill / ChatGPT composer mount)
  let st = null;
  const mountDeadline = Date.now() + (opts.warming ? 25000 : 8000);
  while (Date.now() < mountDeadline) {
    st = await mentorAction(tabId, "status", siteCfg, "", false, 45000, extCall);
    if (st?.hasComposer || st?.loginGate) break;
    await sleep(150);
  }
  trace("composer ready " + siteKey);
  let backfired = [];
  if (!st?.hasComposer && !st?.loginGate) {
    backfired = await backfireRepair(tabId, siteKey, boxes, extCall);
    st = await mentorAction(tabId, "status", boxes.sites[siteKey], "", false, 45000, extCall);
  }

  if (!st?.hasComposer) {
    return {
      ok: false,
      status: "failed",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      url: st?.url || "",
      error: `${siteCfg.name} composer not ready or sign-in needed (pageId=${tabId}, url=${st?.url || tabInfo.url}): the input box never appeared. Usually a sign-in page, a captcha or an error page; the user has to open the tab and fix it.`,
    };
  }

  const tier = opts.skipTierLock
    ? { badge: st.badge || siteCfg.name, frontier: true, switched: false }
    : await verifyAndLockFrontierTier(tabId, boxes.sites[siteKey], st.badge || "", extCall);
  trace("tier locked " + siteKey);
  if (opts.warming) return { ok: true, tabId, tier: tier.badge };
  return injectInto(tabId, siteKey, promptText, sessionKey, opts, boxes, extCall, st, tier, backfired);
}

async function injectInto(tabId, siteKey, promptText, sessionKey, opts, boxes, extCall, st, tier, backfired) {
  const siteCfg = boxes.sites[siteKey];
  sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
  sessionActiveTabs[sessionKey][siteKey] = tabId;
  const imageNotes = opts.images?.length ? await attachImagesToJudge(tabId, opts.images, opts, extCall, boxes.sites[siteKey]) : [];
  if (imageNotes.length) { try { fs.appendFileSync(path.join(os.tmpdir(), "axon-council.log"), `${new Date().toISOString()} ${siteKey} image attach: ${imageNotes.join("; ")}
`); } catch {} }
  const beforePoll = await mentorAction(tabId, "poll", boxes.sites[siteKey], "", false, 45000, extCall);
  const prevCount = beforePoll?.count ?? (st.turnCount || 0);
  const prevLastText = beforePoll?.last || "";
  const prevAsks = beforePoll?.asks ?? 0;

  trace("before-poll done " + siteKey);
  let injected = await mentorAction(tabId, "inject", boxes.sites[siteKey], promptText, Boolean(opts.focusTab), 45000, extCall);
  trace("inject " + siteKey + " " + JSON.stringify(injected).slice(0, 300));
  if (!injected?.ok) {
    const extraRepaired = await backfireRepair(tabId, siteKey, boxes, extCall);
    for (const r of extraRepaired) {
      if (!backfired.includes(r)) backfired.push(r);
    }
    const prevMethod = boxes.sites[siteKey].preferredInjectMethod || "insertText";
    boxes.sites[siteKey].preferredInjectMethod = prevMethod === "paste" ? "insertText" : "paste";
    injected = await mentorAction(tabId, "inject", boxes.sites[siteKey], promptText, Boolean(opts.focusTab), 45000, extCall);
    if (injected?.ok) {
      saveBoxes(boxes);
    }
  }
  if (!injected?.ok) {
    return {
      ok: false,
      status: "failed",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      tier: tier.badge,
      frontierVerified: tier.frontier,
      repairedSelectors: backfired,
      error: `Failed to submit prompt on ${siteCfg.name} (${injected?.reason || "inject-failed"}${injected?.method ? ", method=" + injected.method + ", input=" + injected.inputMethod + ", left=" + injected.remainingLen : ""}${injected?.cdpError ? ", cdpError=" + injected.cdpError : ""}, pageId=${tabId})`,
    };
  }

  if (opts.callStartMs && !opts.warming) metrics.push({ role: roleOf(opts), site: siteKey, warm: Boolean(opts.__warm), sentMs: Date.now() - opts.callStartMs });
  // Persist winning input method (insertText vs paste/paste-chip) so future calls hit it on attempt #1!
  const winningMethod = injected.inputMethod === "paste" || injected.inputMethod === "paste-chip"
    ? "paste"
    : injected.inputMethod === "insertText"
      ? "insertText"
      : "";
  if (winningMethod && boxes.sites[siteKey].preferredInjectMethod !== winningMethod) {
    boxes.sites[siteKey].preferredInjectMethod = winningMethod;
    saveBoxes(boxes);
  }

  const promptAnchor = String(promptText || "").trim().slice(-60);
  sessionPollState[sessionKey] = sessionPollState[sessionKey] || {};
  sessionPollState[sessionKey][siteKey] = {
    tabId,
    prevCount,
    prevLastText,
    promptAnchor,
    tier,
    repairedSelectors: backfired,
    completedResult: null,
  };

  return {
    ok: true,
    status: "submitted",
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier.badge,
    tierUpgraded: tier.switched,
    frontierVerified: tier.frontier,
    repairedSelectors: backfired,
    prevCount,
    prevLastText,
    prevAsks,
    promptAnchor,
    siteCfg: boxes.sites[siteKey],
  };
}

async function submitPromptViaExtension(siteKey, promptText, sessionKey, opts = {}) {
  const prep = await prepareAndInjectJudge(siteKey, promptText, sessionKey, opts);
  trace("prepared+injected", prep.ok, prep.error || "");
  if (!prep.ok) return prep;
  return {
    ok: true,
    status: "submitted",
    site: prep.site,
    siteName: prep.siteName,
    tabId: prep.tabId,
    tier: prep.tier,
    tierUpgraded: prep.tierUpgraded,
    frontierVerified: prep.frontierVerified,
    repairedSelectors: prep.repairedSelectors,
    prevCount: prep.prevCount,
    prevLastText: prep.prevLastText,
  };
}

async function pollJudgeViaExtension(siteKey, sessionKey, opts = {}) {
  const boxes = loadBoxes();
  const siteCfg = boxes.sites[siteKey];
  if (!siteCfg) throw new Error(`Unknown mentor site: ${siteKey}`);

  const saved = sessionPollState[sessionKey]?.[siteKey] || {};
  // Never re-poll a judge that already finished this turn — return its cached answer immediately!
  if (saved.completedResult) {
    return saved.completedResult;
  }

  const extCall = opts.callExtension || callExtension;
  let tabId = sessionActiveTabs[sessionKey]?.[siteKey] || saved.tabId;
  if (!tabId) {
    const tabInfo = await extCall("mentor_ensure_tab", {
      mentorGroupKey: opts.groupKey || COUNCIL_KEY,
      groupTitle: opts.groupTitle || COUNCIL_TITLE,
      groupColor: opts.groupColor || "purple",
    tabLabel: tabLabel(opts.brother ? "brother" : "council"),
      hostMatch: siteCfg.host,
      targetUrl: sessionLastUrls[sessionKey]?.[siteKey] || siteCfg.newUrl,
      reuseThreadUrl: sessionLastUrls[sessionKey]?.[siteKey] || "",
      newThread: false,
      focusTab: false,
    }, 15000);
    tabId = tabInfo.tabId;
    sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
    sessionActiveTabs[sessionKey][siteKey] = tabId;
  }

  const promptAnchor = saved.promptAnchor || String(opts.prompt || "").trim().slice(-60);
  const prevCount = saved.prevCount ?? 0;
  const prevLastText = saved.prevLastText ?? "";
  const tier = saved.tier || { badge: siteCfg.name, frontier: true, switched: false };
  const repairedSelectors = saved.repairedSelectors || [];
  const pollWaitMs = Math.min(opts.timeoutMs || 18000, 25000);
  const pollIntervalMs = opts.pollIntervalMs ?? 600;
  const deadline = Date.now() + pollWaitMs;
  let lastSnap = null;

  while (Date.now() < deadline) {
    const snap = await mentorAction(tabId, "poll", siteCfg, promptAnchor, false, 12000, extCall).catch((err) => ({ __err: err.message }));
    if (!snap || snap.__err) {
      return {
        ok: false,
        status: "failed",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier.badge,
        frontierVerified: tier.frontier,
        repairedSelectors,
        reply: "",
        streaming: false,
        error: snap?.__err || `Failed to poll ${siteCfg.name} (pageId=${tabId}).`,
      };
    }
    lastSnap = snap;

    const hasNewTurn = Boolean(
      snap.count > prevCount ||
      (snap.streaming && snap.last && snap.last !== prevLastText) ||
      (snap.last && snap.last !== prevLastText && snap.last.length > 0)
    );

    if (hasNewTurn && snap.last && !snap.streaming) {
      if (snap.url && !snap.url.endsWith("/new")) {
        sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
        sessionLastUrls[sessionKey][siteKey] = snap.url;
      }
      const doneRes = {
        ok: true,
        status: "done",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier.badge,
        tierUpgraded: tier.switched,
        frontierVerified: tier.frontier,
        repairedSelectors,
        streaming: false,
        threadUrl: snap.url,
        url: snap.url,
        reply: snap.last,
      };
      if (sessionPollState[sessionKey]?.[siteKey]) {
        sessionPollState[sessionKey][siteKey].completedResult = doneRes;
      }
      return doneRes;
    }

    if (!snap.streaming && !hasNewTurn) break;
    await sleep(pollIntervalMs);
  }

  const snap = lastSnap || {};
  const hasNewTurn = Boolean(
    snap.count > prevCount ||
    (snap.streaming && snap.last && snap.last !== prevLastText) ||
    (snap.last && snap.last !== prevLastText && snap.last.length > 0)
  );

  if (snap.streaming) {
    return {
      ok: Boolean(hasNewTurn && snap.last),
      status: "streaming",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      tier: tier.badge,
      frontierVerified: tier.frontier,
      repairedSelectors,
      streaming: true,
      url: snap.url,
      reply: hasNewTurn && snap.last ? snap.last : "",
    };
  }

  return {
    ok: false,
    status: "waiting",
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier.badge,
    frontierVerified: tier.frontier,
    repairedSelectors,
    streaming: false,
    url: snap.url,
    reply: "",
  };
}

// A review counts only if it is real content, not the site's own error text.
function isStrongReply(reply) {
  const t = String(reply || "").trim();
  if (!t) return false;
  if (t.length < 300 && /something went wrong|encountering an error|try (your request )?again|network error|there was an error|unable to (respond|generate)|rate limit|too many requests|hard time fulfilling|help you with something else/i.test(t)) return false;
  return true;
}

// ---------------------------------------------------------------------------
// Brother on ChatGPT: one browser tab for every axon, one chat per axon.
// lock -> open own chat from the sidebar -> send -> unlock, then come back for
// the answer. The lock is in the extension (chrome-extension/brother-tab.js);
// every step re-checks there that the visible chat is this axon's.
// ---------------------------------------------------------------------------
const BROTHER_DIR = path.join(CONFIG_DIR, "brother-threads");
// One file per axon: a shared file lost entries when two axons saved at once,
// and a lost entry means a second chat.
const brotherThreadFile = () => path.join(BROTHER_DIR, crypto.createHash("sha1").update(brotherThreadKey()).digest("hex").slice(0, 16) + ".json");
const BROTHER_MAX_TURNS = Math.max(4, Number(process.env.AXON_BROTHER_MAX_TURNS) || 16);
const BROTHER_MAX_CHARS = Math.max(20000, Number(process.env.AXON_BROTHER_MAX_CHARS) || 120000);
const CHAT_LIMIT_RE = /maximum length|conversation.*(limit|full|too long)|start a new chat|reached the maximum|message is too long|can't continue this conversation/i;

function loadBrotherThread() {
  try {
    const t = JSON.parse(fs.readFileSync(brotherThreadFile(), "utf8"));
    return { chatId: "", turnKey: "", turns: 0, chars: 0, ...t };
  } catch { /* none yet */ }
  let url = "";
  try { url = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8"))[brotherThreadKey()] || ""; } catch { /* none yet */ }
  return { chatId: (/\/c\/([0-9a-f]{8}-[0-9a-f-]{27})/.exec(url) || [])[1] || "", turnKey: "", turns: 0, chars: 0 };
}
function saveBrotherThread(t) {
  fs.mkdirSync(BROTHER_DIR, { recursive: true });
  fs.writeFileSync(brotherThreadFile(), JSON.stringify({ key: brotherThreadKey(), ...t }) + "\n");
}
function resetBrotherThread(thread, persist) {
  thread.chatId = "";
  thread.turnKey = "";
  thread.turns = 0;
  thread.chars = 0;
  if (persist) saveBrotherThread(thread);
}

let brotherQueue = Promise.resolve(); // one question at a time per axon
function askBrother(action, text, opts = {}) {
  // A new-chat question owns its chat: it waits for no other question of this
  // axon (the tab lock alone keeps sends apart), so several run side by side.
  if (opts.newChat) return brotherTurn(action, text, opts);
  const run = brotherQueue.then(() => brotherTurn(action, text, opts));
  brotherQueue = run.catch(() => {});
  return run;
}

async function brotherTurn(action, text, opts) {
  const extCall = opts.callExtension || callExtension;
  const retryMs = opts.retryMs ?? 2000;   // tab taken: try again this often
  const checkMs = opts.checkMs ?? 10000;  // come back for the answer this often
  const stallMs = opts.brotherStallMs || 300000; // give up after this long with no change
  const boxes = loadBoxes();
  const cfg = boxes.sites.chatgpt;
  // new_chat: a fresh chat of its own, never saved as this axon's chat.
  const thread = opts.newChat ? { chatId: "", turnKey: "", turns: 0, chars: 0 } : loadBrotherThread();
  // Proactive chat-session rotation: ChatGPT Web degrades and hits hard
  // "maximum length for this conversation" limits on long threads. Rotate to a
  // fresh chat cleanly before sending once turns or cumulative chars exceed cap.
  if (action !== "poll" && !opts.newChat && thread.chatId && ((thread.turns || 0) >= BROTHER_MAX_TURNS || (thread.chars || 0) >= BROTHER_MAX_CHARS)) {
    trace(`brother proactive rotate: turns=${thread.turns} chars=${thread.chars} old=${thread.chatId}`);
    resetBrotherThread(thread, true);
  }
  const base = { site: "chatgpt", siteName: cfg.name, tier: "default", frontierVerified: true };
  const fail = (error) => ({ ...base, ok: false, status: "failed", error });

  // Hold the tab for fn. onlyIfOn: take it only while it still shows our chat.
  const withTab = async (fn, onlyIfOn = "") => {
    const giveUp = Date.now() + stallMs;
    let lock;
    for (;;) {
      lock = await extCall("brother_lock", { owner: SESSION_TAG, ...(onlyIfOn ? { onlyIfOn } : {}) }, 30000);
      if (lock?.ok) break;
      if (onlyIfOn) return null;
      if (Date.now() > giveUp) throw new Error(`the brother tab stayed locked by ${lock?.holder || "another axon"}`);
      await sleep(retryMs);
    }
    const held = (cmd, params, t) => extCall(cmd, { ...params, token: lock.token }, t);
    try { return await fn(held, lock.tabId); } finally { await extCall("brother_unlock", { token: lock.token }, 5000).catch(() => {}); }
  };
  const open = async (held, tabId) => {
    const o = await held("brother_step", { op: "open", chatId: thread.chatId }, 90000);
    trace("brother open " + JSON.stringify(o));
    if (o?.ok) return;
    const st = await mentorAction(tabId, "status", cfg, "", false, 15000, held).catch(() => null);
    throw new Error(st?.loginGate
      ? "ChatGPT is signed out: the user has to sign in on the brother tab"
      : `could not open this axon's own ChatGPT chat (${o?.reason || "no answer"}); nothing was sent`);
  };
  const read = (held, tabId) => mentorAction(tabId, "poll", { ...cfg, turnKey: thread.turnKey }, "", false, 15000, held);

  if (action !== "poll") {
    const tries = 2;
    let rotatedForLimit = false;
    for (let n = 1, waitFrom = Date.now(); ; ) {
      let sent = null, busy = false, err = "", maybeSent = false, hitLimit = false;
      try {
        await withTab(async (held, tabId) => {
          await open(held, tabId);
          // Still writing our last answer: sending now would cut it off.
          if (thread.chatId && (await mentorAction(tabId, "poll", cfg, "", false, 15000, held))?.streaming) { busy = true; return; }
          const st = await mentorAction(tabId, "status", cfg, "", false, 15000, held);
          // Detect ChatGPT conversation-length banner or missing composer on an existing thread.
          if (thread.chatId && (CHAT_LIMIT_RE.test(String(st?.error || st?.banner || st?.text || "")) || st?.chatLimit)) {
            hitLimit = true;
            return;
          }
          const tier = await verifyAndLockFrontierTier(tabId, cfg, st?.badge || "", held);
          base.tier = tier.badge; base.frontierVerified = tier.frontier;
          if (opts.images?.length) await attachImagesToJudge(tabId, opts.images, opts, held, cfg);
          maybeSent = true;
          sent = await held("brother_step", { op: "send", chatId: thread.chatId, cfg, text }, 90000);
          trace("brother send " + JSON.stringify(sent));
          maybeSent = Boolean(sent?.sent);
          if (!sent?.ok && thread.chatId && CHAT_LIMIT_RE.test(String(sent?.reason || ""))) {
            hitLimit = true;
            maybeSent = false;
            return;
          }
          // Saved before the tab is let go: this is the axon's only chat from now on.
          if (sent?.sent && sent.chatId) {
            thread.chatId = sent.chatId;
            thread.turnKey = sent.turnKey || "";
            thread.turns = (thread.turns || 0) + 1;
            thread.chars = (thread.chars || 0) + String(text || "").length;
            if (!opts.newChat) saveBrotherThread(thread);
          }
        });
      } catch (e) {
        err = e.message;
        if (/BROTHER_LOCK_LOST/.test(err) && !sent) maybeSent = false;
        if (thread.chatId && CHAT_LIMIT_RE.test(err)) { hitLimit = true; maybeSent = false; }
      }
      if (sent?.ok) break;
      if (hitLimit && !rotatedForLimit) {
        rotatedForLimit = true;
        trace(`brother session limit hit on ${thread.chatId}; rotating to new chat`);
        resetBrotherThread(thread, !opts.newChat);
        continue;
      }
      if (busy && Date.now() - waitFrom < stallMs) { await sleep(retryMs); continue; }
      err = err || (busy ? "the previous answer is still being written" : sent?.reason || "not sent");
      // If an existing thread failed to send (e.g. composer disabled at chat limit) without confirming send, rotate once.
      if (!maybeSent && !busy && thread.chatId && !rotatedForLimit && /composer|input|disabled|length|limit|cannot send|no send/i.test(err)) {
        rotatedForLimit = true;
        trace(`brother send blocked on ${thread.chatId} (${err}); rotating to new chat`);
        resetBrotherThread(thread, !opts.newChat);
        continue;
      }
      // Never sent twice: a retry only happens when the question certainly did not go out.
      if (maybeSent) return fail(`the question may have been sent, but ChatGPT did not confirm it (${err}); do not repeat it blindly`);
      if (busy || n++ >= tries) return fail(`brother question not sent: ${err}`);
      trace("brother retry: " + err);
    }
    if (opts.callStartMs) metrics.push({ role: "brother", site: "chatgpt", sentMs: Date.now() - opts.callStartMs });
    if (action === "send") return { ...base, ok: true, status: "submitted" };
  }
  if (!thread.chatId || !thread.turnKey) return fail("no question of this axon is waiting for an answer");

  let last = "", missing = 0, lastErr = "";
  let changed = Date.now(), visited = action === "poll" ? 0 : Date.now();
  for (;;) {
    if (action !== "poll" || visited) await sleep(retryMs);
    let snap = null;
    try {
      // Nobody moved the tab: look without switching. Otherwise go back to our chat.
      snap = await withTab(read, thread.chatId);
      if (!snap && Date.now() - visited >= checkMs) {
        snap = await withTab(async (held, tabId) => { await open(held, tabId); return read(held, tabId); });
        visited = Date.now();
      }
    } catch (e) { lastErr = e.message; visited = Date.now(); trace("brother check: " + lastErr); }
    if (snap?.missing) { if (++missing >= 5) return fail("this axon's question is no longer shown in its chat"); }
    else if (snap) {
      missing = 0; lastErr = "";
      const reply = String(snap.last || "").trim();
      if (reply !== last || snap.streaming) { if (reply) last = reply; changed = Date.now(); }
      if (reply && snap.finished && !snap.streaming) {
        if (!opts.newChat && thread.chatId) {
          thread.chars = (thread.chars || 0) + reply.length;
          if (CHAT_LIMIT_RE.test(reply)) resetBrotherThread(thread, true);
          else saveBrotherThread(thread);
        }
        return isStrongReply(reply) ? { ...base, ok: true, status: "done", reply } : fail(`weak/error reply: ${reply.slice(0, 120)}`);
      }
    }
    if (Date.now() - changed > stallMs) {
      return last ? { ...base, ok: true, status: "streaming", reply: last } : fail(`no answer from ChatGPT${lastErr ? " (" + lastErr + ")" : ""}`);
    }
  }
}

async function sendPromptViaExtension(siteKey, promptText, sessionKey, opts = {}) {
  const callStartMs = Date.now();
  // brother writes plans and first versions and may think 20+ minutes: no
  // clock cuts it. It waits while ChatGPT streams or its text grows and gives
  // up only after brotherStallMs with no change at all. Judges stay short.
  const brotherStallMs = opts.brotherStallMs || 300000;
  const totalBudgetMs = opts.brother ? brotherStallMs : Math.min(opts.timeoutMs || 120000, 125000);
  const hardDeadline = callStartMs + totalBudgetMs;

  const prep = await prepareAndInjectJudge(siteKey, promptText, sessionKey, { ...opts, callStartMs });
  if (!prep.ok) return prep;

  const extCall = opts.callExtension || callExtension;
  const pollIntervalMs = opts.pollIntervalMs ?? 500;
  const initialDelayMs = opts.initialDelayMs ?? 500;
  const firstActivityMs = opts.firstActivityMs || 30000;
  const { tabId, prevCount, prevLastText, prevAsks, promptAnchor, tier, tierUpgraded, repairedSelectors, siteCfg } = prep;

  const postInjectMs = Date.now();
  const firstActivityDeadline = Math.min(postInjectMs + firstActivityMs, hardDeadline);
  let deadline = hardDeadline;
  let lastText = "";
  let stableTicks = 0;
  let sawStreaming = false;
  let sawActivity = false;
  let firstSeen = null, firstAt = 0;
  if (initialDelayMs > 0 && Date.now() + initialDelayMs < deadline) await sleep(initialDelayMs);

  while (Date.now() < deadline) {
    if (closedTabs.has(tabId) && !opts.warming) {
      if (opts._resent) return { ok: false, status: "failed", site: siteKey, siteName: siteCfg.name, tabId, reply: "", error: `${siteCfg.name} tab was closed twice mid-answer (by the user or Chrome); the prompt was resent once and is not retried again.` };
      trace(`tab ${tabId} closed mid-answer: resend on the reopened tab`);
      return sendPromptViaExtension(siteKey, promptText, sessionKey, { ...opts, _resent: true });
    }
    const snap = await mentorAction(tabId, "poll", siteCfg, promptAnchor, false, 12000, extCall).catch(() => null);
    if (!snap) {
      if (!sawActivity && Date.now() >= firstActivityDeadline) {
        return {
          ok: false,
          status: "failed",
          site: siteKey,
          siteName: siteCfg.name,
          tabId,
          tier: tier,
          frontierVerified: prep.frontierVerified,
          repairedSelectors,
          reply: "",
          error: `${siteCfg.name} did not start responding within ${Math.round(firstActivityMs / 1000)}s (pageId=${tabId}): the prompt was injected but no answer began. Likely a rate limit, a dialog over the chat, or the send did not fire.`,
        };
      }
      await sleep(pollIntervalMs);
      continue;
    }
    trace("poll", snap ? `streaming=${snap.streaming} count=${snap.count}/${prevCount} len=${(snap.last || "").length} last=${JSON.stringify((snap.last || "").slice(-60))}` : "null");
    if (snap?.streaming) sawStreaming = true;
    if (opts.brother && (snap.streaming || (snap.last || "") !== lastText)) deadline = Date.now() + brotherStallMs;
    // Right after a new chat opens the page can still show the old chat's
    // reply for a moment; never take that text as the answer.
    if (firstSeen === null) firstSeen = snap.streaming ? "" : (snap.last || "");
    // Once our prompt is rendered on the page, a reply under it is ours, not the old chat.
    // Long prompts are folded on the page, so their text proves nothing; one more
    // user message than before the send does.
    const ours = snap.promptSeen || snap.asks > prevAsks;
    const stale = !sawStreaming && !ours && snap.last && snap.last === firstSeen;

    const hasNewTurn = snap && !stale && (
      snap.count > prevCount ||
      (sawStreaming && snap.last && snap.last !== prevLastText) ||
      (snap.last && snap.last !== prevLastText && snap.last.length > 0) ||
      // It streamed after our inject and stopped: that is our reply, even when
      // it repeats the previous one word for word (count can stay flat).
      (sawStreaming && !snap.streaming && snap.last && snap.last.length > 0)
    );
    if (sawStreaming || hasNewTurn) sawActivity = true;

    if (!sawActivity && Date.now() >= firstActivityDeadline) {
      return {
        ok: false,
        status: "failed",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier,
        frontierVerified: prep.frontierVerified,
        repairedSelectors,
        reply: "",
        error: `${siteCfg.name} did not start responding within ${Math.round(firstActivityMs / 1000)}s (pageId=${tabId}): the prompt was injected but no answer began. Likely a rate limit, a dialog over the chat, or the send did not fire.`,
      };
    }

    if (hasNewTurn && !firstAt) firstAt = Date.now();
    if (hasNewTurn && snap.last) {
      if (!snap.streaming && snap.last === lastText && snap.last.length > 0) {
        stableTicks++;
        // A thinking judge shows a one-line status ("Checking the circle's
        // centering...") that sits still between steps; do not take it as the
        // answer. A short single line with no closing punctuation waits longer.
        const one = snap.last.trim();
        const ellipsis = /(\.\.\.|…)$/.test(one);
        const statusLike = one.length < 160 && !one.includes("\n") && !/[.!?:)\]`"']$/.test(one);
        const tickScale = pollIntervalMs < 750 ? 2 : 1;
        // The site's own "reply finished" bar settles it: no guessing from silence.
        if ((snap.finished && ours) || stableTicks >= (ellipsis ? 20 * tickScale : statusLike ? 18 * tickScale : tickScale)) {
          if (snap.url && !snap.url.endsWith("/new")) {
            sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
            sessionLastUrls[sessionKey][siteKey] = snap.url;
          }
          trace(`reply-done ${siteKey} firstToken=${firstAt ? firstAt - postInjectMs : -1}ms`);
          const doneRes = {
            ok: true,
            status: "done",
            site: siteKey,
            siteName: siteCfg.name,
            tabId,
            tier: tier,
            tierUpgraded,
            frontierVerified: prep.frontierVerified,
            repairedSelectors,
            threadUrl: snap.url,
            reply: snap.last,
          };
          if (sessionPollState[sessionKey]?.[siteKey]) {
            sessionPollState[sessionKey][siteKey].completedResult = doneRes;
          }
          return doneRes;
        }
      } else {
        lastText = snap.last;
        stableTicks = 0;
      }
    }
    await sleep(pollIntervalMs);
  }

  return {
    ok: Boolean(lastText),
    status: sawStreaming ? "streaming" : (lastText ? "done" : "failed"),
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier,
    frontierVerified: prep.frontierVerified,
    repairedSelectors,
    reply: lastText || "",
    error: lastText ? "" : `Timed out waiting for ${siteCfg.name} reply (pageId=${tabId}): the answer started but did not finish before the deadline; the model may still be thinking in the tab.`,
  };
}

let councilDeadStreak = 0;
const IMAGE_RE = /\.(png|jpe?g|webp|gif)$/i;

// Attach screenshots to a judge's composer, so a model that cannot see gets
// eyes: the judges read the picture, not a description of it.
async function attachImagesToJudge(tabId, images, opts, extCall, siteCfg = {}) {
  // Per-site method lives in mentor-boxes.json (attachMethod / attachButton / fileInput):
  // ChatGPT keeps an input[type=file] in the DOM; Gemini only creates one behind its upload menu,
  // so it takes the image as a paste into the composer, the way a user pastes a screenshot.
  const notes = [];
  const files = [];
  for (const p0 of images) {
    let p = String(p0);
    if (/^\/[a-z]\//i.test(p) && process.platform === "win32") p = p[1] + ":" + p.slice(2);
    try {
      const buf = fs.readFileSync(path.resolve(p));
      if (buf.length > 15 * 1024 * 1024) { notes.push(`${path.basename(p)}: too large`); continue; }
      const ext = path.extname(p).toLowerCase();
      const mime = { ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif" }[ext];
      files.push({ name: path.basename(p), mime, b64: buf.toString("base64") });
    } catch (e) {
      notes.push(`${path.basename(p)}: ${e.message}`);
    }
  }
  if (!files.length) return notes;
  let res = null;
  try {
    res = await mentorAction(tabId, "attach", siteCfg, JSON.stringify(files), false, 45000, extCall);
  } catch (e) {
    notes.push(`attach: ${e.message}`);
  }
  if (!res?.ok) {
    // Older extension (no attach op) or no file input: fall back to the generic upload_file, one file at a time.
    if (res) notes.push(`attach: ${res.reason || "failed"}`);
    for (const f of files) {
      try {
        const up = await extCall("upload_file", { pageId: tabId, groupKey: opts.groupKey || COUNCIL_KEY, fileName: f.name, mime: f.mime, b64: f.b64 }, 30000);
        if (process.env.AXON_COUNCIL_DEBUG) notes.push(`${f.name}: ${JSON.stringify(up).slice(0, 300)}`);
      } catch (e) {
        notes.push(`${f.name}: ${e.message}`);
      }
    }
  } else if (process.env.AXON_COUNCIL_DEBUG) {
    notes.push(`attached ${files.length} via ${res.method}`);
  }
  // The composer uploads in the background; sending before it finishes drops the image.
  await sleep(1800 + 900 * files.length);
  return notes;
}

function packArtifacts(brief, artifactPaths = []) {
  const parts = [String(brief || "").trim()];
  for (const p of artifactPaths || []) {
    try {
      const abs = path.resolve(String(p));
      const st = fs.statSync(abs);
      if (IMAGE_RE.test(abs)) continue; // images go to the judges as attachments
      if (st.isFile() && st.size <= 120000) {
        parts.push(`\n--- Artifact: ${p} ---\n${fs.readFileSync(abs, "utf8")}`);
      }
    } catch { /* skip */ }
  }
  return parts.filter(Boolean).join("\n");
}

function buildMentorEnvelope(phase, brief, artifacts) {
  if (phase === "chat") return packArtifacts(brief, artifacts);
  const header = phase === "direction"
    ? "[AXON PERSISTENT ARCHITECTURAL THREAD — PHASE 1: NORTH-STAR DIRECTION]\nYou are the persistent Frontier Architect & Reviewer for a fast coding executor. Hold the ideal architecture for this session. Reply concisely with:\n1. NORTH STAR (1-2 sentences, plain language)\n2. DIRECTION CHECKPOINTS (3-5 high-level milestones, plain language, zero code walls)\n3. TRAPS TO AVOID (key edge cases & exact verification check)\n\n"
    : phase === "verify"
      ? "[AXON PERSISTENT ARCHITECTURAL THREAD — FINAL GATE VERIFICATION]\nAudit the executor's completed work and test proof against our agreed North Star. Do NOT rubber-stamp. Reply with:\n1. VERDICT: APPROVED or NEEDS_CHANGES\n2. GAPS / RISKS (if any, exact flaw)\n3. CONFIDENCE (0-100%)\n\n"
      : "[AXON PERSISTENT ARCHITECTURAL THREAD — MILESTONE CHECK-IN]\nSteer the executor concisely against our North Star:\n\n";
  return header + packArtifacts(brief, artifacts);
}

function synthesizeMaximizer(results, mode = "ask") {
  const ok = results.filter((r) => r.ok && r.reply);
  const submitted = results.filter((r) => r.status === "submitted");
  const streamingNoReply = results.filter((r) => !r.reply && (r.status === "streaming" || r.status === "waiting"));
  const failed = results.filter((r) => !r.ok && r.status !== "submitted" && r.status !== "streaming" && r.status !== "waiting");

  if (mode === "send" || (submitted.length && ok.length === 0)) {
    const lines = [`# Frontier Council — ${submitted.length}/${results.length} Submitted`, ""];
    for (const s of submitted) {
      lines.push(`## ${s.siteName} (${s.tier || "default"}) — Submitted (pageId=${s.tabId})`);
    }
    for (const f of failed) {
      lines.push(`## ${f.site} — Unavailable${f.tabId ? ` (pageId=${f.tabId})` : ""}`, f.error || "No reply", "");
    }
    if (submitted.length) {
      lines.push("", `*(Call \`council({ action: "poll" })\` to collect responses without re-sending.)*`);
    }
    return lines.join("\n");
  }

  const lines = [`# Frontier Council — ${ok.length}/${results.length} Brothers Responded`, ""];
  for (const r of ok) {
    const statusSuffix = r.status === "streaming" ? ` · Partial: still writing when the wait ran out (pageId=${r.tabId}); do not re-send or rephrase, that interrupts it; call the same tool with action "poll" to collect it` : "";
    lines.push(`## ${r.siteName} (${r.tier}${r.frontierVerified ? " · Frontier Verified" : " · WARNING: Unverified Tier"}${statusSuffix})`);
    if (r.repairedSelectors?.length) lines.push(`*(Backfirer auto-repaired: ${r.repairedSelectors.join(", ")})*`);
    lines.push(r.reply, "");
  }
  for (const s of streamingNoReply) {
    lines.push(s.status === "waiting" && !s.tabId
      ? `## ${s.site} — Skipped (another judge already answered — proceed with the review above, do not re-call council to poll)`
      : `## ${s.siteName || s.site} — Timed out after 120s${s.tabId ? ` (pageId=${s.tabId})` : ""}`, s.tabId ? `Did not finish within 120s.` : "", "");
  }
  for (const f of failed) {
    lines.push(`## ${f.site} — Unavailable${f.tabId ? ` (pageId=${f.tabId})` : ""}`, f.error || "No reply", "");
  }
  if (failed.length || streamingNoReply.length) {
    lines.push(`*(Note: ${ok.length} judge(s) succeeded. Only inspect a failed/timed-out pageId above with browser tools if you actually need to debug that judge; otherwise proceed with the answers above.)*`);
  }
  return lines.join("\n");
}

// ---------------------------------------------------------------------------
// MCP Tool Schemas (Unified Council Mode + Surfing Browser Mode)
// ---------------------------------------------------------------------------

const MENTOR_TOOLS = [
  {
    name: "brother",
    description: "Your brother: ChatGPT, and it IS the user (their memory, taste, email and connected accounts; web search, deep research, image generation, code execution). One persistent chat for the whole task. Use it for: (1) visual/taste specs & YES/NOT YET review, (2) fast architectural ideas, direction, or root-cause help when a multi-file task or stubborn bug approaches your limit, (3) anything needing the user's memory, taste, or web research. Runs in parallel with council and read tools when called in the same reply. For single-file dense logic (parsers, RFCs, algorithms, concurrency), prefer delegate_file.",
    inputSchema: {
      type: "object",
      properties: {
        prompt: { type: "string", description: "What you need from your brother." },
        artifacts: { type: "array", items: { type: "string" }, description: "Local file paths: text inlined, screenshots attached as images." },
        new_chat: { type: "boolean", description: "true = this question gets its own fresh ChatGPT chat and its answer comes back from there; several new_chat calls in one reply run in parallel, one chat each. Use it for each independent job (one item, batch or session per chat). Default false: your one ongoing chat." },
      },
      required: ["prompt"],
    },
  },
  {
    name: "council_status",
    description: "Cheap health check: whether the council can be reached (hub up, Chrome extension connected). Fails when it cannot.",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "council",
    description: "Pragmatic reasoners (Claude + Gemini; ChatGPT too unless judges is narrowed), no memory of the user: use them for hard reasoning (specs, edge cases, which approach works, what will break) and to judge results; taste and direction belong to brother. Asks them simultaneously in parallel ($0 cost, 100% background tabs with background wake/scroll keepalive, waiting up to 2 minutes max so deep-thinking/web-search judges finish reliably). Automatically appends 'Answer in 3 strong sentences, condense as much as you can.' for high factual density. Supports TWO modes via continue_thread: (1) Disposable temporary judges (continue_thread=false, default) — fresh clean chat per question; (2) Long-context iterative threads (continue_thread=true) — multi-turn persistent architectural collaboration in the same live thread.",
    inputSchema: {
      type: "object",
      properties: {
        prompt: { type: "string", description: "Your targeted, concise prompt (<120 words) sent to all 3 judges." },
        artifacts: { type: "array", items: { type: "string" }, description: "Optional local file paths: text files are inlined below your prompt; screenshots (.png/.jpg/.webp) are attached as images the judges can see, so for anything visual send a screenshot and ask what is wrong with it" },
        continue_thread: { type: "boolean", description: "false (default) = temporary disposable chat (fresh clean slate). true = long-context iterative mode (continues the active multi-turn conversation thread across turns)." },
        judges: { type: "array", items: { type: "string", enum: ["chatgpt", "claude", "gemini"] }, description: "Defaults to all 3 ['chatgpt', 'claude', 'gemini']. Narrow only if the user explicitly asked for one specific AI." },
      },
      required: ["prompt"],
    },
  },
  {
    name: "direction_checkpoint",
    description: "Publish clean, plain-language High-Level Direction Checkpoints & Comparison Artifacts to axon UI (no code dumps or raw logs).",
    inputSchema: {
      type: "object",
      properties: {
        intent: { type: "string", description: "One-line plain-language North Star" },
        lane: { type: "string", enum: ["fast", "frontier", "maximizer"] },
        confidence: { type: "integer", description: "Current confidence 0-100" },
        reviewer_tier: { type: "string" },
        checkpoints: {
          type: "array",
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              title: { type: "string" },
              status: { type: "string", enum: ["pending", "active", "done", "redirected"] },
              note: { type: "string" },
            },
            required: ["id", "title", "status"],
          },
        },
        comparison: {
          type: "object",
          properties: {
            question: { type: "string" },
            options: {
              type: "array",
              items: {
                type: "object",
                properties: {
                  label: { type: "string" },
                  summary: { type: "string" },
                  recommended: { type: "boolean" },
                },
                required: ["label", "summary"],
              },
            },
          },
        },
      },
      required: ["intent", "checkpoints"],
    },
  },
];

const BROWSER_TOOLS = [
  {
    name: "new_page",
    description: "Open a URL in a new tab inside Axon's isolated Tab Group in the user's existing Chrome.",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string", description: "URL to open" },
        background: { type: "boolean", description: "Open without stealing active tab focus" },
      },
      required: ["url"],
    },
  },
  {
    name: "navigate_page",
    description: "Navigate the selected Axon Tab Group page to a URL, back, forward, or reload.",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string" },
        type: { type: "string", enum: ["url", "back", "forward", "reload"] },
        ignoreCache: { type: "boolean" },
      },
    },
  },
  {
    name: "list_pages",
    description: "List tabs inside Axon's isolated Tab Group (personal tabs outside the group are never listed).",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "select_page",
    description: "Select a tab inside Axon's Tab Group by pageId (background only, never steals focus).",
    inputSchema: {
      type: "object",
      properties: {
        pageId: { type: "number" },
      },
      required: ["pageId"],
    },
  },
  {
    name: "focus_tab",
    description: "Bring a tab inside Axon's Tab Group to the foreground and focus its window, mimicking a human actively opening/viewing the tab. Use when a page pauses, throttles, or refuses to load/render in the background (e.g. visibility-gated WebGL/video, lazy-loaded apps, or sites that require an active focused tab). Unlike select_page (background-only), this visibly activates the tab.",
    inputSchema: {
      type: "object",
      properties: {
        pageId: { type: "number", description: "Optional tab pageId (defaults to the currently selected Axon tab)" },
        waitMs: { type: "number", description: "Optional ms to let visibility/focus handlers settle after focusing (default 400, max 3000)" },
      },
    },
  },
  {
    name: "play_media",
    description: "Start the page's music/video for real and VERIFY it plays (time advancing, unmuted, tab audible). Opens url first if given. Works in a background tab (renders it, starts with a trusted user gesture; never takes focus). Say \"playing\" to the user ONLY if the result says media: PLAYING. Also: click/new_page/navigate_page add a media: line when the page has media that should be playing.",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string", description: "Optional URL to open in the selected tab first" },
        pageId: { type: "number", description: "Optional tab pageId (defaults to the selected tab)" },
      },
    },
  },
  {
    name: "close_page",
    description: "Close a tab inside Axon's Tab Group by pageId.",
    inputSchema: {
      type: "object",
      properties: { pageId: { type: "number" } },
      required: ["pageId"],
    },
  },
  {
    name: "take_snapshot",
    description: "Read the page: interactive elements with [eN] UIDs (fields show value=) plus visible text. If a dialog is open, ONLY that dialog is listed. Pass selector to read one region (a list, a message). Snapshot once before acting on an unfamiliar page; never re-snapshot just to verify an action, since click/fill/press_key already report their result.",
    inputSchema: { type: "object", properties: { selector: { type: "string", description: "CSS selector of the region to read" }, full: { type: "boolean", description: "Whole page, ignore open dialog (bigger output)" } } },
  },
  {
    name: "take_screenshot",
    description: "Capture a live PNG screenshot of the selected Axon Tab Group page (no debugger banner).",
    inputSchema: {
      type: "object",
      properties: {
        filePath: { type: "string", description: "Optional destination path for the PNG screenshot" },
      },
    },
  },
  {
    name: "click",
    description: "Click (button:\"right\" = right-click/context menu) by UID, CSS selector, or just the visible label (e.g. \"Issue refund\", \"Settings\") - no snapshot needed when you know the label. Waits up to 2.5s and returns what changed: dialog opened/closed, page alerts/toasts (e.g. 'Message sent' or an error), URL change. Trust this report as verification.",
    inputSchema: {
      type: "object",
      properties: {
        uid: { type: "string", description: "Element UID like 'e4' or CSS selector" },
        dblClick: { type: "boolean" },
        button: { type: "string", enum: ["left", "right"], description: "\"right\" = right-click / context menu (oncontextmenu handlers fire). Use it whenever the task says right-click." },
        dialog: { type: "string", enum: ["accept", "dismiss"], description: "How to answer a native alert/confirm/prompt this action opens (default accept). The result names the dialog." },
      },
      required: ["uid"],
    },
  },
  {
    name: "hover",
    description: "Hover over an element by UID, CSS selector or label; returns what it revealed (new text, menus).",
    inputSchema: {
      type: "object",
      properties: { uid: { type: "string" } },
      required: ["uid"],
    },
  },
  {
    name: "drag",
    description: "Drag one element onto another (UID, CSS selector or label): HTML5 drag-and-drop and pointer drags (sortable lists, boards, handles). Returns what changed.",
    inputSchema: {
      type: "object",
      properties: { from: { type: "string" }, to: { type: "string" } },
      required: ["from", "to"],
    },
  },
  {
    name: "fill",
    description: "Fill one input/textarea/select/contenteditable by UID, CSS selector, or its label (e.g. \"Amount\"); selects accept option text. Returns the value actually in the field; MISMATCH means it was rejected.",
    inputSchema: {
      type: "object",
      properties: {
        uid: { type: "string" },
        value: { type: "string" },
        submitKey: { type: "string", description: "Optional key to press after filling, e.g. 'Enter'" },
      },
      required: ["uid", "value"],
    },
  },
  {
    name: "upload_file",
    description: "Attach a local file (resume, image, doc) to a file input. uid = the file input, or its button/label text (e.g. \"Upload resume\"), or omit to use the only/first file input in the open dialog or page. Works on hidden inputs; no OS file picker opens.",
    inputSchema: { type: "object", properties: { uid: { type: "string" }, path: { type: "string", description: "Absolute local path" }, pageId: { type: "number" } }, required: ["path"] },
  },
  {"name":"form_autopilot","description":"Fastest way through any form or multi-step application. Give ALL answers up front; it runs every screen itself (matches questions by label, fills text/dropdowns/choices, uploads files, checks consent boxes, clicks Next/Continue/Submit) until the confirmation. It returns early only for questions it has no answer for, page errors, or a stuck screen: then call it again with just the missing answers (filled fields are kept). Draft the answers from the user facts BEFORE the page loads. Keys are short question phrases (\"first name\", \"last name\", \"email\", \"phone\", \"country\", \"city\", \"current job title\", \"years of experience\", \"highest degree\", \"authorized to work\", \"sponsorship\", \"notice period\", \"salary\", \"how did you hear\", \"linkedin\", \"gender\"...); values are the answer or option text.","inputSchema":{"type":"object","properties":{"answers":{"type":"object","description":"{question phrase: answer}. Use specific phrases (\"first name\", not \"name\")."},"files":{"type":"object","description":"{file field phrase: absolute path}, e.g. {\"resume\": \"C:/.../cv.pdf\"}"},"submit":{"type":"boolean","description":"Allow the final Submit/Apply click (default true; the user authorized it)."},"pageId":{"type":"number"}},"required":["answers"]}},
  {
    name: "batch",
    description: "Run several browser actions in ONE call, in order, stopping at the first error (e.g. fill_form all fields + upload_file + click \"Next\"). Plan the whole step first, then send it as one batch. Returns each action's short result and the final screen in full.",
    inputSchema: {
      type: "object",
      properties: {
        actions: {
          type: "array",
          items: {
            type: "object",
            properties: { tool: { type: "string", description: "Any browser tool name, e.g. fill_form, click, upload_file, press_key, navigate_page" }, args: { type: "object" } },
            required: ["tool"],
          },
        },
      },
      required: ["actions"],
    },
  },
  {
    name: "fill_form",
    description: "Fill a whole form screen in ONE call: text fields, native selects, custom dropdowns/comboboxes (the \"Select One\" buttons; value = option text, it opens, searches, picks and verifies), multiselect/autocomplete, radio/checkbox questions (uid=question text, value=option text). uid may be the field label or snapshot uid. Never click dropdown options yourself. Returns each field's actual value; MISMATCH means it was rejected.",
    inputSchema: {
      type: "object",
      properties: {
        elements: {
          type: "array",
          items: {
            type: "object",
            properties: { uid: { type: "string" }, value: { type: "string" } },
            required: ["uid", "value"],
          },
        },
      },
      required: ["elements"],
    },
  },
  {
    name: "type_text",
    description: "Type text into the focused element or specified UID.",
    inputSchema: {
      type: "object",
      properties: {
        text: { type: "string" },
        uid: { type: "string" },
        submitKey: { type: "string" },
      },
      required: ["text"],
    },
  },
  {
    name: "press_key",
    description: "Press a key or combo on the focused element: 'Enter', 'Escape', 'Tab', 'Control+Enter'. Returns what changed (dialog/alert/URL).",
    inputSchema: {
      type: "object",
      properties: { key: { type: "string" }, dialog: { type: "string", enum: ["accept", "dismiss"], description: "How to answer a native alert/confirm/prompt this action opens (default accept). The result names the dialog." }, },
      required: ["key"],
    },
  },
  {
    name: "wait_for",
    description: "Wait until specific text appears on the selected Axon page.",
    inputSchema: {
      type: "object",
      properties: {
        text: { type: "string" },
        timeout: { type: "number" },
      },
      required: ["text"],
    },
  },
  {
    name: "evaluate_script",
    description: "Run JavaScript in the page. Returns BLOCKED on CSP/Trusted-Types sites (Gmail, Google Docs, GitHub); then do not retry, use take_snapshot/click/fill. With filePath the result is written to that local file instead of returned (for bulk data: scrapers, exports), and the script may run up to timeout seconds.",
    inputSchema: {
      type: "object",
      properties: {
        function: { type: "string", description: "JS function or expression, e.g. '() => document.title'" },
        filePath: { type: "string", description: "Optional: save the result (a string as-is, anything else as JSON) to this local file; only its size is returned." },
        timeout: { type: "number", description: "Optional, with filePath: seconds the script may run (default 300)." },
      },
      required: ["function"],
    },
  },
  {
    name: "list_console_messages",
    description: "List captured console logs and errors from the selected Axon Tab Group page.",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "list_network_requests",
    description: "List recent network requests from the selected Axon Tab Group page.",
    inputSchema: { type: "object", properties: {} },
  },
];
const PC_AND_LAB = ["pc", "lab"].every((n) => HUBS.some((h) => h.name === n));
// With more than one Chrome, the tools that open or pick a tab also pick the browser.
if (HUBS.length > 1) for (const t of BROWSER_TOOLS) if (/^(new_page|select_page|focus_tab|list_pages)$/.test(t.name)) {
  t.inputSchema.properties.browser = { type: "string", enum: HUBS.map((h) => h.name), description: `Which Chrome.${PC_AND_LAB ? " Is this a site or app the user makes, changed or deployed (their own site, a page to check, test or debug)? Then lab, even at a public address. Anything else, or it needs the user's sign-in: pc." : ""} Later calls stay in it until you pick another.` };
  // Asked for on every new page, so the choice is made and not skipped; a call without it still gets the default.
  if (t.name === "new_page") t.inputSchema.required = [...(t.inputSchema.required || []), "browser"];
}
// batch actions name a real tool: a free-form name invites invented ones.
{ const b = BROWSER_TOOLS.find((t) => t.name === "batch"); const it = b && b.inputSchema.properties.actions.items; if (it) { it.properties.tool.enum = BROWSER_TOOLS.map((t) => t.name).filter((n) => n !== "batch"); it.required = ["tool", "args"]; } }

async function handleMentorTool(name, args = {}, opts = {}) {
  // brother has its own key and tab group: council's throwaway ChatGPT chats
  // used to reload brother's tab and overwrite its saved thread URL.
  const sessionKey = opts.brother ? brotherThreadKey() : (process.env.AXON_SESSION_KEY || process.cwd());
  if (name === "council_status") {
    const st = await ensureHubRunning();
    if (!st || !st.extensionConnected) throw new Error("council unreachable: Chrome extension is not connected (is Chrome running?)");
    return "council reachable: extension " + (st.extensionVersion || "connected");
  }
  if (name === "direction_checkpoint") {
    return JSON.stringify({ recorded: true, checkpoint: args });
  }
  if (name === "brother") {
    // Speed contract: brother is on the agent's critical path, so it answers
    // fast and short, strongest take first (bench: docs/plans/bridge-shared-group-prewarm.md).
    const knowMe = "Hey brother, it's me. You know me from our chats and your memory: my taste, how high I set the bar and the mistakes I keep sending back. I need you fast: answer right away, no long deliberation. Your strongest take goes in the first line, then only what backs it; skip caveats, recaps and alternatives you would not pick. Keep the prose under " + (Number(process.env.AXON_BROTHER_MAX_WORDS) || 250) + " words. Be candid, and when one of my own principles is behind a call, say which. Answer what this message asks, in the shape it asks for; earlier formats don't carry over. When I ask for a plan or a first version of something to build, write the important code yourself, in full, ready to paste and run, not a spec or numbers: the one building it is a small model and its code won't come close to yours. Paste the code right in your reply as code blocks; never as files, downloads or links, because I only get the text of your message.\n\n";
    // A new_chat job is self-contained: its prompt goes as written, with no "answer fast" preamble.
    const prompt = (args.prompt || "").startsWith("You are my brother") || args.new_chat === true ? args.prompt : knowMe + (args.prompt || "");
    const site = process.env.MENTOR_BROTHER || "chatgpt";
    if (site === "chatgpt") {
      if (args.action !== "poll" && !String(args.prompt || "").trim()) throw new Error("prompt is required for brother");
      const r = await askBrother(args.action || "ask", packArtifacts(prompt, args.artifacts || []), {
        ...opts, newChat: args.new_chat === true, callStartMs: Date.now(), images: (args.artifacts || []).filter((p) => IMAGE_RE.test(String(p))),
      });
      const text = synthesizeMaximizer([r], args.action || "ask");
      if (!r.ok) throw new Error(`HARD FAIL: brother did not answer. Do not proceed on this.\n\n${text}`);
      return text;
    }
    const key = brotherThreadKey();
    // One brother chat per workspace, kept across runs: the same chat every time.
    let saved = {};
    try { saved = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8")); } catch { /* none yet */ }
    sessionLastUrls[key] = sessionLastUrls[key] || {};
    if (!sessionLastUrls[key][site] && saved[key]) sessionLastUrls[key][site] = saved[key];
    const bopts = { ...opts, brother: true, groupKey: BROTHER_KEY, groupTitle: BROTHER_TITLE, groupColor: "blue" };
    let out = await handleMentorTool("council", { ...args, prompt, judges: [site], continue_thread: true, full: true }, bopts);
    // brother thinks long on first versions: collect a cut-off reply from the
    // same chat instead of letting the agent re-send into it (judge t6).
    if (args.action !== "poll" && /Partial: still writing/.test(out)) {
      out = await handleMentorTool("council", { action: "poll", judges: [site], continue_thread: true, full: true }, bopts).catch(() => out);
    }
    if (sessionLastUrls[key][site] && sessionLastUrls[key][site] !== saved[key]) {
      saved[key] = sessionLastUrls[key][site];
      try { fs.writeFileSync(BROTHER_PATH, JSON.stringify(saved, null, 2) + "\n"); } catch { /* best effort */ }
    }
    return out;
  }
  if (name === "council" || name === "ideal_maximizer" || name === "mentor_consult") {
    const action = args.action || "ask";
    const rawTargets = args.judges || args.providers || (args.provider ? [args.provider] : null);
    const targets = Array.isArray(rawTargets) && rawTargets.length ? rawTargets : ["chatgpt", "claude", "gemini"];
    const rawPrompt = String(args.prompt || args.brief || "").trim();
    const condensedPrompt = rawPrompt && !args.full && !/\b(sentences?|words?|paragraphs?|bullets?|one line|brief(ly)?|concise(ly)?)\b/i.test(rawPrompt)
      ? `${rawPrompt}\n\nAnswer right away, no long deliberation. Lead with your single strongest take, then only what backs it; under ${Number(process.env.AXON_COUNCIL_MAX_WORDS) || 150} words.`
      : rawPrompt;
    const textBody = packArtifacts(condensedPrompt, args.artifacts || []);
    if (action !== "poll" && !textBody) {
      throw new Error(`prompt is required for council action='${action}'`);
    }
    const continueThread = Boolean(args.continue_thread);
    const images = (args.artifacts || []).filter((p) => IMAGE_RE.test(String(p)));
    const mergedOpts = {
      ...opts,
      images,
      continueThread,
      timeoutMs: args.wait_ms || opts.timeoutMs,
      prompt: textBody,
    };

    if (action === "send") {
      const results = await Promise.all(targets.map((site) =>
        submitPromptViaExtension(site, textBody, sessionKey, mergedOpts)
          .catch((err) => ({ ok: false, status: "failed", site, error: err.message }))
      ));
      return synthesizeMaximizer(results, "send");
    }

    if (action === "poll") {
      const results = await Promise.all(targets.map((site) =>
        pollJudgeViaExtension(site, sessionKey, mergedOpts)
          .catch((err) => ({ ok: false, status: "failed", site, error: err.message }))
      ));
      if (!opts.brother && !continueThread) {
        await Promise.all(results.filter((r) => r && r.tabId != null && r.status !== "streaming" && r.status !== "waiting")
          .map((r) => closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts)));
      }
      return synthesizeMaximizer(results, "poll");
    }

    // Circuit breaker: two asks in a row with no judge answering means the
    // council is down; fail fast instead of costing the agent minutes each call.
    if (councilDeadStreak >= 2 && !opts.callExtension) {
      return "# Frontier Council — unavailable\n\nThe last two council calls got no answer from any judge, so council is treated as down for this session. Do not call it again; say in your report what was not reviewed, and use your own checks.";
    }
    // No cross-axon lock: each session owns its own tabs, so asks run in parallel.
    return await (async () => {
      // Quorum & wall-clock guard:
      // - For 2-judge council (Claude + Gemini), wait for both while healthy,
      //   but once 1 gives a strong answer start a 25s grace window so one slow
      //   or rate-limited tab never freezes the agent for 4-8 minutes.
      // - Never exceed councilMaxMs total for non-brother council calls.
      const councilStartMs = Date.now();
      const councilMaxMs = opts.brother ? 0 : Number(process.env.AXON_COUNCIL_MAX_MS || 135000);
      const maxRetries = opts.brother ? 2 : 1;
      const results = await new Promise((resolve) => {
        const out = targets.map((site) => ({ ok: false, status: "waiting", site }));
        const quorum = targets.length >= 3 ? 2 : 1;
        const graceMs = targets.length >= 3
          ? Number(process.env.AXON_COUNCIL_GRACE_MS || 10000)
          : Number(process.env.AXON_COUNCIL_PAIR_GRACE_MS || 15000);
        let settled = 0, answered = 0, grace = null, hardTimer = null, done = false;
        const finish = () => {
          if (done) return;
          done = true;
          clearTimeout(grace);
          clearTimeout(hardTimer);
          resolve(out.slice());
        };
        if (councilMaxMs > 0) hardTimer = setTimeout(finish, councilMaxMs);
        // 20 s cutoff: judges still thinking by then are ignored; answers so far are the verdict.
        let cutoff = false;
        const cutoffMs = opts.brother ? 0 : Number(process.env.AXON_COUNCIL_CUTOFF_MS || 20000);
        const cutoffTimer = cutoffMs > 0 ? setTimeout(() => { cutoff = true; if (answered >= 1) finish(); }, cutoffMs) : null;
        cutoffTimer?.unref?.();
        const attempt = async (site, n) => {
          const remaining = councilMaxMs > 0 ? (councilMaxMs - (Date.now() - councilStartMs)) : 0;
          const callOpts = councilMaxMs > 0
            ? { ...mergedOpts, timeoutMs: Math.min(mergedOpts.timeoutMs || 120000, Math.max(15000, remaining - 2000)) }
            : mergedOpts;
          let r = await sendPromptViaExtension(site, textBody, sessionKey, callOpts)
            .catch((err) => ({ ok: false, status: "failed", site, error: err.message }));
          if (r && r.ok && !isStrongReply(r.reply)) r = { ...r, ok: false, status: "failed", error: `weak/error reply: ${String(r.reply || "").slice(0, 120)}` };
          const leftMs = councilMaxMs > 0 ? (councilMaxMs - (Date.now() - councilStartMs)) : 999999;
          if ((!r || !r.ok) && n < maxRetries && !done && leftMs > 25000) {
            trace("retry", site, n + 1, r?.error);
            return attempt(site, n + 1);
          }
          return { ...r, attempts: n + 1 };
        };
        targets.forEach((site, i) => {
          attempt(site, 0)
            .then((r) => {
              out[i] = r;
              settled++;
              if (r && r.ok && r.reply) answered++;
              if (done && !opts.brother && !continueThread && r && r.tabId != null && r.status !== "streaming") {
                closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts);
              }
              if (settled === targets.length || (cutoff && answered >= 1)) finish();
              else if (answered >= quorum && !grace) grace = setTimeout(finish, graceMs);
            });
        });
      });
      if (!opts.brother && !continueThread) {
        await Promise.all(results.filter((r) => r && r.tabId != null && r.status !== "streaming")
          .map((r) => closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts)));
      }
      councilDeadStreak = results.some((r) => r && r.ok && r.reply) ? 0 : councilDeadStreak + 1;
      const strong = results.filter((r) => r && r.ok && isStrongReply(r.reply)).length;
      const minStrong = 1;
      const text = synthesizeMaximizer(results, "ask");
      if (strong < minStrong) throw new Error(`HARD FAIL: ${strong}/${targets.length} strong reviews after retries. Do not proceed on this.

${text}`);
      return text;
    })();
  }
  throw new Error(`Unknown council tool: ${name}`);
}


const __m = { start: 0, n: 0, fails: 0, seen: new Map(), last: Date.now() };
function __meter(name, args, t0, text, failed) {
  const now = Date.now(); if (!__m.start || now - __m.last > 600000) { __m.start = t0; __m.n = 0; __m.fails = 0; __m.seen.clear(); }
  __m.last = now; __m.n++; if (failed) __m.fails++;
  const dt = ((now - t0) / 1000).toFixed(1), total = Math.round((now - __m.start) / 1000);
  const key = name + JSON.stringify(args); const rep = (__m.seen.get(key) || 0) + 1; __m.seen.set(key, rep);
  const w = [];
  if (rep >= 2) w.push(`identical call #${rep}: same input gives the same result; change approach or stop`);
  if (now - t0 > 8000) w.push("slow page: avoid extra snapshots/screenshots here");
  if (__m.fails >= 3) w.push(`${__m.fails} failures so far: stop retrying, report what blocks you`);
  const __B = Number(process.env.AXON_BROWSER_BUDGET || 400);
  if (__m.n >= __B - 10) w.push(`${__B - __m.n} calls left before hard stop: finish`);
  return String(text) + `
[clock: this call ${dt}s · task ${total}s · call ${__m.n}${w.length ? " · " + w.join(" · ") : ""}]`;
}

// The Chrome this agent picked by name; null is the default one.
let pickedHub = null;
const usedHubs = new Set();
const hubsInUse = () => usedHubs.size ? [...usedHubs] : [null];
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

async function handleBrowserTool(name, { browser, ...args } = {}) {
  globalThis.__cxUsedBrowser = true;
  if (name !== "batch") {
    const hub = await pickHub(browser);
    if (hub !== pickedHub) { await confirmHub(hub); pickedHub = hub; }
    if (!usedHubs.has(hub)) {
      usedHubs.add(hub);
      if (leaseTimer && hub) callExtension("lease", { owner: SESSION_TAG }, 5000, hub).catch(() => {});
    }
  }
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

  if (name === "form_autopilot") return formAutopilot(args);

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
  const where = HUBS.length > 1 && /^(new_page|select_page|list_pages)$/.test(name) ? () => `[${(hub || defaultHub).name || "this machine's"} browser] ` : () => "";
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

// ---- form_autopilot: one model decision, the bridge drives every screen ----
const AP_STOP = new Set("a an the of to in for your you are is do does will what how did we us our please enter select choose this that at on with or and be any if have has who which".split(" "));
const apNorm = (x) => String(x || "").toLowerCase().normalize("NFKD").replace(/[̀-ͯ]/g, "").replace(/[’']/g, "").replace(/[^a-z0-9+]+/g, " ").trim();
const apTok = (x) => apNorm(x).split(" ").filter((t) => t && !AP_STOP.has(t));
const apTm = (a, b) => a === b || (a.length >= 4 && b.length >= 4 && (a.startsWith(b.slice(0, 5)) || b.startsWith(a.slice(0, 5))));
function apScore(key, q) {
  const kt = apTok(key), qt = apTok(q);
  if (!kt.length || !qt.length) return 0;
  const hits = kt.filter((k) => qt.some((t) => apTm(k, t))).length;
  const cov = qt.filter((t) => kt.some((k) => apTm(k, t))).length / qt.length;
  return hits / kt.length + 0.2 * cov;
}
function apBestS(answers, q) {
  let best = null, bs = 0;
  for (const k of Object.keys(answers)) { const sc = apScore(k, q); if (sc > bs) { bs = sc; best = k; } }
  return bs >= 0.75 ? { k: best, s: bs } : { k: null, s: 0 };
}
const apBest = (answers, q) => apBestS(answers, q).k;
// A field may be named by its label, its placeholder, or the question text around it: use whichever matches an answer best.
function apBestOf(answers, ...qs) {
  let r = { k: null, s: 0, q: "" };
  for (const q of qs) { if (!q) continue; const m = apBestS(answers, q); if (m.s > r.s) r = { ...m, q }; }
  return r;
}
function apFormHint(name, text) {
  if (!/^(click|navigate_page|new_page|batch|take_snapshot|press_key)$/.test(name)) return text;
  const t = String(text);
  if (/FORM SCREEN/.test(t)) return t;
  const { els } = apParse(t);
  const fields = els.filter((e) => AP_FIELD.test(e.kind) || e.kind === "radio" || e.kind === "checkbox").length;
  const btn = els.some((e) => e.kind === "button" && AP_SUBMIT.some((re) => re.test(e.label)));
  if (fields < 1 || !btn) return t;
  return t + "\n\nFORM SCREEN: hand the whole form to form_autopilot now: ONE call with an answer for every question this kind of form is likely to ask (drafted from the user facts) + files + submit:true. It fills and advances every screen itself.";
}
function apParse(text) {
  const els = [];
  const re = /^\s*\[(e\d+)\]\s+(\S+)(?:\s+\((checked)\))?(?:\s+"((?:[^"\\]|\\.)*)")?(?:\s+value="((?:[^"\\]|\\.)*)")?(?:\s+in\s+"((?:[^"\\]|\\.)*)")?/gm;
  for (const m of String(text).matchAll(re))
    els.push({ uid: m[1], kind: m[2].toLowerCase(), checked: !!m[3], label: m[4] || "", value: m[5] || "", group: m[6] || "" });
  const screen = (String(text).match(/Visible Content[^\n]*\n+([^\n]+)/) || [])[1] || "";
  return { els, screen: screen.trim().slice(0, 80) };
}
const AP_SUBMIT = [/^(next|continue|save (and|&) continue|next step|proceed)\b/i, /^(review|review application)\b/i, /^(submit|submit application|apply|apply now|send|send application|finish|complete)\b/i];
const AP_CONSENT = /\b(agree|confirm|accept|acknowledge|certify|consent|attest|accurate|true and correct|read and understood)\b/i;
const AP_NOCONSENT = /\b(marketing|newsletter|promot|sms|text messages?|offers|updates by)\b/i;
const AP_DONE = /\b(thank you|thanks for (submitting|your|registering|signing)|thanks for applying|application (was )?(submitted|received|sent|complete)|successfully (submitted|applied)|we have received|you('ve| have) applied)\b/i;
const AP_FIELD = /^(input|textarea|select|dropdown|combobox|textbox|searchbox)$/;

async function formAutopilot(args) {
  const answers = { ...(args.answers || {}) };
  const files = { ...(args.files || {}) };
  const allowSubmit = args.submit !== false;
  const pg = args.pageId != null ? { pageId: args.pageId } : {};
  const log = [];
  const uploaded = new Set();
  const out = (tail) => log.join("\n") + (tail ? "\n\n" + tail : "");
  let text = String(await handleBrowserTool("take_snapshot", pg));
  let lastSig = "", same = 0, refills = 0, retried = false;
  for (let n = 1; n <= 15; n++) {
    const { els, screen } = apParse(text);
    if (AP_DONE.test(text) && !els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind))) { log.push("DONE: " + screen); return out(text.slice(0, 1500)); }
    const sig = screen + "|" + els.map((e) => e.kind + e.label + e.group).join(",");
    same = sig === lastSig ? same + 1 : 0; lastSig = sig;
    if (same >= 2) { log.push("STUCK on the same screen; act on it yourself."); return out(text); }
    const fill = [], unknown = [], doneQ = new Set();
    for (const e of els) {
      if (/^(radio|checkbox)$/.test(e.kind) && e.group) {
        if (doneQ.has(e.group)) continue; doneQ.add(e.group);
        const opts = els.filter((o) => o.group === e.group && o.kind === e.kind);
        if (opts.some((o) => o.checked)) continue;
        const k = apBest(answers, e.group);
        const list = " [" + opts.map((o) => o.label).join(" | ") + "]";
        if (!k) { unknown.push(e.group + list); continue; }
        const want = String(answers[k]).split(/\s*[,;]\s*/).map(apNorm).filter(Boolean);
        const exact = opts.filter((o) => want.includes(apNorm(o.label)));
        const loose = opts.filter((o) => want.some((w) => apNorm(o.label).startsWith(w) || w.startsWith(apNorm(o.label))));
        const pick = exact.length ? exact : loose;
        const chosen = e.kind === "radio" ? pick.slice(0, 1) : pick;
        if (!chosen.length) { unknown.push(e.group + list + " (answer " + JSON.stringify(answers[k]) + " matches no option)"); continue; }
        for (const o of chosen) fill.push({ uid: o.uid, value: "true" });
      } else if (e.kind === "checkbox") {
        if (e.checked) continue;
        const k = apBest(answers, e.label);
        const yes = k ? /^(y|yes|true|1|agree|accept|checked)$/i.test(String(answers[k]).trim()) : AP_CONSENT.test(e.label) && !AP_NOCONSENT.test(e.label);
        if (yes) fill.push({ uid: e.uid, value: "true" });
      } else if (AP_FIELD.test(e.kind)) {
        const dd = e.kind === "dropdown" || e.kind === "combobox" || e.kind === "select";
        const q0 = dd ? (e.group || e.label) : (e.label || e.group);
        if (!q0 && !e.group) continue;
        const m = apBestOf(answers, e.group, e.label);
        const k = m.k, q = m.q || q0 || e.group;
        const shown = e.kind === "select" ? e.value : dd ? e.label : e.value;
        const filled = dd ? !!shown && !/^(select|choose|please|--|none selected|search)/i.test(shown) && apNorm(shown) !== apNorm(e.group) : !!shown;
        if (!k) { if (!filled && /\*|required/i.test(q)) unknown.push(q.replace(/\s*\*\s*$/, "")); continue; }
        if (filled && (dd || apNorm(shown) === apNorm(answers[k]))) continue;
        fill.push({ uid: e.uid, value: String(answers[k]) });
      }
    }
    const parts = [];
    if (fill.length) {
      let r; try { r = String(await handleBrowserTool("fill_form", { ...pg, elements: fill })); } catch (e) { r = "fill failed: " + (e instanceof Error ? e.message : String(e)); }
      parts.push("filled " + fill.length);
      // Filling revealed dependent fields (e.g. City after State): fill those too before moving on.
      if (/new controls:/.test(r.split("\n")[0]) && refills < 3) { refills++; log.push(screen + ": filled " + fill.length + " (more fields appeared)"); text = String(await handleBrowserTool("take_snapshot", pg)); n--; lastSig = ""; continue; }
      if (/MISMATCH|fill failed/.test(r)) log.push(screen + ": " + r.split("\n")[0].slice(0, 300));
    }
    for (const [k, p] of Object.entries(files)) {
      if (uploaded.has(k)) continue;
      if (!/type=file|Select file|Upload|Resume|CV|Cover Letter|Attach/i.test(text)) continue;
      try { await handleBrowserTool("upload_file", { ...pg, uid: k, path: p }); uploaded.add(k); parts.push("uploaded " + k); continue; } catch { /* try generic */ }
      if (Object.keys(files).length === 1) { try { await handleBrowserTool("upload_file", { ...pg, path: p }); uploaded.add(k); parts.push("uploaded " + k); } catch { /* no file input here */ } }
    }
    if (unknown.length) {
      log.push(screen + ": " + (parts.join(", ") || "nothing filled"));
      log.push("NEED ANSWERS for: " + unknown.map((u) => JSON.stringify(u)).join("; ") + ". Call form_autopilot again with only these answers.");
      return out();
    }
    const formy = els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind)) || /type=file|Select file|Upload/i.test(text);
    if (n === 1 && !formy) { log.push("No form is open on this page (no fields). Open the form first (e.g. click its Apply/Start button), then call form_autopilot."); return out(); }
    const buttons = els.filter((e) => /^(button|link|a|input)$/.test(e.kind));
    let btn = null;
    for (const re of AP_SUBMIT) { btn = buttons.find((b) => re.test(b.label)); if (btn) break; }
    if (!btn && !parts.length && !retried) { retried = true; await new Promise((r) => setTimeout(r, 1200)); text = String(await handleBrowserTool("take_snapshot", pg)); n--; lastSig = ""; continue; }
    if (!btn) { log.push(screen + ": " + (parts.join(", ") || "nothing to fill") + "; no Next/Submit button found."); return out(text); }
    if (!allowSubmit && AP_SUBMIT[2].test(btn.label)) { log.push(screen + ": ready to submit (not clicked)."); return out(); }
    refills = 0; retried = false;
    const c = String(await handleBrowserTool("click", { ...pg, uid: btn.uid }));
    const head = c.split("\n")[0];
    parts.push("clicked " + JSON.stringify(btn.label));
    log.push(screen + ": " + parts.join(", ") + " -> " + head.replace(/^Clicked \[[^\]]*\] \([^)]*\)\s*->\s*/, "").slice(0, 200));
    if (/PAGE SHOWS ERRORS/i.test(c)) { if (same >= 1) { log.push("Errors persist: fix those fields (call form_autopilot again with corrected answers)."); return out(c); } text = String(await handleBrowserTool("take_snapshot", pg)); continue; }
    text = /Interactive Elements:/.test(c) ? c : String(await handleBrowserTool("take_snapshot", pg));
    const gone = !apParse(text).els.some((e) => AP_FIELD.test(e.kind) || /^(radio|checkbox)$/.test(e.kind));
    if (gone && AP_SUBMIT[2].test(btn.label) && !/PAGE SHOWS ERRORS/i.test(c)) { log.push("DONE: submitted (\"" + btn.label + "\" closed the form)"); return out(text.slice(0, 800)); }
    if (AP_DONE.test(text) && gone) { log.push("DONE: " + (apParse(text).screen || "confirmation shown")); return out(text.slice(0, 1500)); }
  }
  log.push("Stopped after 15 screens.");
  return out(text);
}

function startStdioServer(mode) {
  ensureHubRunning().catch(() => {});
  // AXON_COUNCIL=0: council is off, brother stays.
  const councilOff = process.env.AXON_COUNCIL === "0";
  const tools = mode === "browser" ? BROWSER_TOOLS
    : councilOff ? MENTOR_TOOLS.filter((t) => !t.name.startsWith("council")) : MENTOR_TOOLS;
  const serverName = mode === "browser" ? "axon-chrome-tabgroup" : "axon-mentor-bridge";
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  // Session over: close its tabs except the one it ended on, so no model turn is spent on cleanup.
  if (mode === "browser") rl.on("close", () => {
    if (!globalThis.__cxUsedBrowser) return;
    const sk = process.env.AXON_SESSION_KEY || process.cwd();
    setTimeout(() => process.exit(0), 3500).unref();
    Promise.all(hubsInUse().map((hub) => callExtension("release_tabs", { groupKey: `axon-surf:${SESSION_TAG}`, all: true }, 3000, hub).catch(() => {}))).finally(() => process.exit(0));
  });
  // Each agent warms its own brother and council tabs at start.
  if (mode === "mentor" && PREWARM) warmBoot = prewarmAll().catch(() => {});
  // Mentor session over: close this agent's tabs, brother's too (its thread
  // URL is saved, and the next agent opens its own warm tab).
  if (mode === "mentor") {
    let leaving = false;
    const leave = () => {
      if (leaving) return; leaving = true;
      setTimeout(() => process.exit(0), 3500).unref();
      releaseAll().finally(() => process.exit(0));
    };
    rl.on("close", leave);
    process.on("SIGINT", leave);
    process.on("SIGTERM", leave);
  }
  startLease();
  const write = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");

  rl.on("line", async (line) => {
    if (!line.trim()) return;
    let req;
    try { req = JSON.parse(line); } catch { return; }
    if (!req.id) return;
    let __t0 = Date.now();
    try {
      if (req.method === "initialize") {
        write({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            protocolVersion: "2024-11-05",
            capabilities: { tools: {} },
            serverInfo: { name: serverName, version: "1.16.0" },
          },
        });
      } else if (req.method === "tools/list") {
        write({ jsonrpc: "2.0", id: req.id, result: { tools } });
      } else if (req.method === "tools/call") {
        const p = req.params || {};
        __t0 = Date.now();
        if (mode === "browser") { const __k = p.name + JSON.stringify(p.arguments || {}); const __busy = Date.now() - __m.last < 600000;
          let __no = "";
          if (__busy && __m.n >= Number(process.env.AXON_BROWSER_BUDGET || 400) && !/close_page|list_pages/.test(p.name)) __no = "BUDGET SPENT (" + (process.env.AXON_BROWSER_BUDGET || 400) + " browser calls). No more browser actions. Write your final answer now from the action reports you already have; mark anything unconfirmed as unconfirmed.";
          else if (__busy && __m.lastOk === __k && !/close_page|list_pages|take_snapshot|click|press_key/.test(p.name)) __no = "Refused: identical to the call just before, which succeeded, same input gives the same result. Use what you got, or finish.";
          if (__no) { __m.last = Date.now(); write({ jsonrpc: "2.0", id: req.id, result: { isError: true, content: [{ type: "text", text: __no }] } }); return; } }
        let text = mode === "browser"
          ? await handleBrowserTool(p.name, p.arguments || {})
          : await handleMentorTool(p.name, p.arguments || {});
        if (mode === "browser") { __m.lastOk = /^(mcp tool error|Error|Timed out)/i.test(text) ? "" : p.name + JSON.stringify(p.arguments || {}); text = __meter(p.name, p.arguments || {}, __t0, apFormHint(p.name, text), false); }
        write({ jsonrpc: "2.0", id: req.id, result: { content: [{ type: "text", text }] } });
      } else {
        write({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: `Method not found: ${req.method}` } });
      }
    } catch (err) { __m.lastOk = "";
      write({
        jsonrpc: "2.0",
        id: req.id,
        result: { isError: true, content: [{ type: "text", text: mode === "browser" ? __meter(req.params?.name, req.params?.arguments || {}, __t0, err instanceof Error ? err.message : String(err), true) : (err instanceof Error ? err.message : String(err)) }] },
      });
    }
  });
}

async function openMentorTabsInExistingChrome() {
  const st = await ensureHubRunning();
  if (st && st.extensionConnected) {
    const sessionKey = process.env.AXON_SESSION_KEY || "mentor-login";
    for (const [idx, site] of ["chatgpt", "claude", "gemini"].entries()) {
      const cfg = DEFAULT_BOXES.sites[site];
      await callExtension("mentor_ensure_tab", {
        mentorGroupKey: `axon-mentor:${sessionKey}`,
        hostMatch: cfg.host,
        targetUrl: cfg.newUrl,
        focusTab: idx === 0,
      }, 15000).catch(() => {});
    }
    return { mode: "tabgroup" };
  }
  return { mode: "needs_extension", extensionPath: EXT_DIR };
}

if (require.main === module) {
  if (process.argv.includes("--hub")) {
    runHubDaemon();
  } else if (process.argv.includes("--status")) {
    ensureHubRunning().then((st) => {
      console.log(JSON.stringify(st || { ok: false, extensionConnected: false, extensionPath: EXT_DIR }));
      process.exit(0);
    });
  } else if (process.argv.includes("--open-login")) {
    openMentorTabsInExistingChrome()
      .then((res) => { console.log(JSON.stringify(res)); process.exit(0); })
      .catch((err) => { console.error(err.message); process.exit(1); });
  } else {
    const isBrowserMode = process.argv.includes("--mode=browser");
    startStdioServer(isBrowserMode ? "browser" : "mentor");
  }
}

module.exports = {
  brotherThreadKey,
  DEFAULT_BOXES,
  TOOLS: MENTOR_TOOLS,
  MENTOR_TOOLS,
  BROWSER_TOOLS,
  classifyTier,
  packArtifacts,
  buildMentorEnvelope,
  synthesizeMaximizer,
  loadBoxes,
  saveBoxes,
  handleMentorTool,
  askBrother,
  loadBrotherThread,
  sendPromptViaExtension,
  submitPromptViaExtension,
  pollJudgeViaExtension,
  ensureHubRunning,
  discoverHubs,
  neighborAddresses,
  hubGetStatus,
  callExtension,
  handleBrowserTool,
  startDownloadWatch,
  downloadNote,
  withDownloadNote,
  prewarmAll,
  warmPromises,
  warmState,
  metrics,
  releaseAll,
};
