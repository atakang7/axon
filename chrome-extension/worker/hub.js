// The WebSocket to the hub: connects, reconnects, and answers its commands. Loaded
// last, because it starts the worker.

const HUB_WS_URL = "ws://127.0.0.1:19335/extension";
let ws = null;
let connecting = false;
let keepaliveTimer = null;

function connectHub() {
  if (connecting || (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING))) {
    return;
  }
  connecting = true;
  try {
    const socket = new WebSocket(HUB_WS_URL);
    ws = socket;
    socket.onopen = async () => {
      connecting = false;
      await loadState();
      socket.send(JSON.stringify({
        type: "hello",
        extensionVersion: chrome.runtime.getManifest().version,
        ownedCount: Object.keys(mem.ownedTabs).length,
      }));
      clearInterval(keepaliveTimer);
      keepaliveTimer = setInterval(() => {
        if (ws === socket && socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "ping", ts: Date.now() }));
        }
      }, 20000);
    };
    socket.onmessage = async (event) => {
      let msg;
      try { msg = JSON.parse(event.data); } catch { return; }
      if (!msg || msg.type !== "request" || !msg.id) return;
      try {
        const result = await handleCommand(msg.command, msg.params || {});
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "response", id: msg.id, ok: true, result }));
        }
      } catch (err) {
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "response", id: msg.id, ok: false, error: String(err && err.message ? err.message : err) }));
        }
      }
    };
    socket.onclose = () => {
      connecting = false;
      if (ws === socket) {
        ws = null;
        clearInterval(keepaliveTimer);
      }
      setTimeout(connectHub, 2500);
    };
    socket.onerror = () => {
      connecting = false;
    };
  } catch {
    connecting = false;
  }
}

chrome.alarms.create("axon-hub-keepalive", { periodInMinutes: 0.4 });
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "axon-hub-keepalive") connectHub();
});

chrome.runtime.onInstalled.addListener(() => connectHub());
chrome.runtime.onStartup.addListener(() => connectHub());

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg && msg.type === "axon_status") {
    loadState().then(() => {
      sendResponse({
        connected: Boolean(ws && ws.readyState === WebSocket.OPEN),
        ownedCount: Object.keys(mem.ownedTabs).length,
      });
    });
    return true;
  }
  if (msg && msg.type === "axon_reconnect") {
    if (ws) { try { ws.close(); } catch { /* ignore */ } ws = null; }
    connectHub();
    sendResponse({ ok: true });
    return false;
  }
  return false;
});

connectHub();
