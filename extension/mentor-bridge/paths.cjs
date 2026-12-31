// Files the bridge keeps in the axon config folder.

"use strict";

const os = require("node:os");
const path = require("node:path");

const HOME = process.env.SNAP_REAL_HOME || os.homedir();
const CONFIG_DIR = path.join(HOME, ".config", "axon");
const BOXES_PATH = path.join(CONFIG_DIR, "mentor-boxes.json");
const THREADS_PATH = path.join(CONFIG_DIR, "mentor-threads.json");
const BROTHER_PATH = path.join(CONFIG_DIR, "brother-threads.json");

const EXT_DIR = path.join(CONFIG_DIR, "chrome-extension");

module.exports = { CONFIG_DIR, BOXES_PATH, THREADS_PATH, BROTHER_PATH, EXT_DIR };
