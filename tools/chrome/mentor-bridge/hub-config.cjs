// Which Chrome hubs exist: this machine's own and the ones AXON_CHROME_HUB names.

"use strict";

const os = require("node:os");
const path = require("node:path");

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

// The hub outlives axon updates, so a start replaces one that runs older code than this file.
// Raise it with every change to the hub or the frame decoder (hub-version.test.js checks).
const HUB_VERSION = 3;

// The script a detached hub is started from.
const BRIDGE_ENTRY = path.join(__dirname, "..", "mentor-bridge.cjs");

module.exports = { LOCAL_HUB_HOST, LOCAL_HUB_PORT, HUB_NAME, LOCAL_HUB, HUBS, HUB_VERSION, BRIDGE_ENTRY };
