// Installs the bridge script and the Chrome extension where axon looks for
// them, and gives browser child processes a minimal environment.
const fs = require("fs");
const os = require("os");
const path = require("path");

const configDir = () => path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "axon");

const filesIn = (dir) => fs.readdirSync(dir, { withFileTypes: true, recursive: true }).filter((entry) => entry.isFile()).map((entry) => path.relative(dir, path.join(entry.parentPath, entry.name)));

function copyChanged(from, to) {
  const content = fs.readFileSync(from);
  if (fs.existsSync(to) && fs.readFileSync(to).equals(content)) return;
  fs.mkdirSync(path.dirname(to), { recursive: true });
  fs.writeFileSync(to, content);
}

function manifestVersion(dir) {
  try { return JSON.parse(fs.readFileSync(path.join(dir, "manifest.json"), "utf8")).version.split(".").map(Number); }
  catch { return [0]; }
}

function isOlder(a, b) {
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    if ((a[i] || 0) !== (b[i] || 0)) return (a[i] || 0) < (b[i] || 0);
  }
  return false;
}

// Never downgrade: a newer copy installed by scripts/sync.ps1 wins over this bundle.
function syncChromeExtension() {
  const from = path.join(__dirname, "chrome-extension");
  const to = path.join(configDir(), "chrome-extension");
  if (!fs.existsSync(from) || isOlder(manifestVersion(from), manifestVersion(to))) return;
  for (const file of filesIn(from)) copyChanged(path.join(from, file), path.join(to, file));
}

// The bridge is its entry script and the modules beside it: they are copied as
// one set, the entry last, so a copy never mixes two versions.
function syncBridge(entry) {
  const files = [...filesIn(path.join(__dirname, "mentor-bridge")).map((file) => path.join("mentor-bridge", file)), entry];
  const newest = (root) => Math.max(0, ...files.map((file) => path.join(root, file)).filter((file) => fs.existsSync(file)).map((file) => fs.statSync(file).mtimeMs));
  const missing = files.some((file) => !fs.existsSync(path.join(configDir(), file)));
  if (!missing && newest(__dirname) < newest(configDir())) return;
  for (const file of files) copyChanged(path.join(__dirname, file), path.join(configDir(), file));
}

// Returns the script to run: the installed copy, or the bundled one if it can't be installed.
function syncMentorBridgeScript() {
  const entry = "mentor-bridge.cjs";
  try {
    syncChromeExtension();
    syncBridge(entry);
    return path.join(configDir(), entry);
  } catch { return path.join(__dirname, entry); }
}

function cleanBrowserEnv() {
  const ALLOWED = new Set([
    "PATH", "PATHEXT", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH",
    "APPDATA", "LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMDATA",
    "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP", "TMPDIR",
    "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME",
    "DBUS_SESSION_BUS_ADDRESS", "LANG", "LC_ALL", "TERM", "USER", "LOGNAME", "OS"
  ]);
  const out = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (ALLOWED.has(k.toUpperCase()) && v !== undefined) out[k] = v;
  }
  return out;
}

module.exports = { cleanBrowserEnv, syncMentorBridgeScript };
