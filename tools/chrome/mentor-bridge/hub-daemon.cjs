// The hub: a loopback server that passes commands from every axon session to the one
// Chrome extension connected to it. It outlives the bridge that started it.

"use strict";

const http = require("node:http");
const crypto = require("node:crypto");

const { EXT_DIR, hubKey } = require("./paths.cjs");
const { HUB_NAME, HUB_VERSION, LOCAL_HUB_HOST, LOCAL_HUB_PORT } = require("./hub-config.cjs");
const { WS_GUID, attachWsDecoder, encodeWsFrame } = require("./ws-frames.cjs");

const digest = (s) => crypto.createHash("sha256").update(String(s)).digest();

function runHubDaemon() {
  const key = digest(`Bearer ${hubKey()}`);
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

    if (!crypto.timingSafeEqual(digest(req.headers.authorization), key)) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: `The Chrome hub on ${HUB_NAME} needs its key: hub.key in that user's axon config folder, or AXON_CHROME_HUB_KEY.` }));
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
    // Chrome names who opens the socket, and a web page cannot lie about it.
    if (req.url !== "/extension" || !String(req.headers.origin).startsWith("chrome-extension://")) {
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

module.exports = { runHubDaemon };
