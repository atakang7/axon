// Files the bridge keeps in the axon config folder.

"use strict";

const crypto = require("node:crypto");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const HOME = process.env.SNAP_REAL_HOME || os.homedir();
const CONFIG_DIR = path.join(HOME, ".config", "axon");
const BOXES_PATH = path.join(CONFIG_DIR, "mentor-boxes.json");
const THREADS_PATH = path.join(CONFIG_DIR, "mentor-threads.json");
const BROTHER_PATH = path.join(CONFIG_DIR, "brother-threads.json");

const EXT_DIR = path.join(CONFIG_DIR, "chrome-extension");

// hubKey is what opens a Chrome hub: AXON_CHROME_HUB_KEY, or the one in this user's
// own folder, made by whoever needs it first.
function hubKey() {
  if (process.env.AXON_CHROME_HUB_KEY) return process.env.AXON_CHROME_HUB_KEY.trim();
  const dir = process.env.XDG_CONFIG_HOME ? path.join(process.env.XDG_CONFIG_HOME, "axon") : CONFIG_DIR;
  const file = path.join(dir, "hub.key");
  try {
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(file, crypto.randomBytes(32).toString("hex"), { flag: "wx", mode: 0o600 });
  } catch (e) { if (e.code !== "EEXIST") throw e; }
  return fs.readFileSync(file, "utf8").trim();
}

module.exports = { hubKey, CONFIG_DIR, BOXES_PATH, THREADS_PATH, BROTHER_PATH, EXT_DIR };
