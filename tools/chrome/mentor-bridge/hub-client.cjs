// Finds or starts a hub and sends it commands.

"use strict";

const fs = require("node:fs");
const os = require("node:os");
const http = require("node:http");
const cp = require("node:child_process");

const { hubKey } = require("./paths.cjs");
const { sleep } = require("./trace.cjs");
const { BRIDGE_ENTRY, HUBS, HUB_VERSION, LOCAL_HUB, LOCAL_HUB_PORT } = require("./hub-config.cjs");

let defaultHub = HUBS[0] || LOCAL_HUB;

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
  const child = cp.spawn(process.execPath, [BRIDGE_ENTRY, "--hub"], {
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
        Authorization: `Bearer ${hubKey()}`,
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

module.exports = {
  hubGetStatus,
  ensureHubRunning,
  neighborAddresses,
  discoverHubs,
  confirmHub,
  callExtension,
  discovered,
  get defaultHub() { return defaultHub; },
};
