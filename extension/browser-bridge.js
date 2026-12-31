// Installs the bridge script and the Chrome extension where axon looks for
// them, and gives browser child processes a minimal environment.
const fs = require("fs");
const os = require("os");
const path = require("path");

function syncMentorBridgeScript() {
  const bundled = path.join(__dirname, "mentor-bridge.cjs");
  const bundledExt = path.join(__dirname, "chrome-extension");
  const realHome = process.env.SNAP_REAL_HOME || os.homedir();
  const destDir = path.join(realHome, ".config", "axon");
  const dest = path.join(destDir, "mentor-bridge.cjs");
  const destExt = path.join(destDir, "chrome-extension");
  try {
    // Never downgrade: a newer copy installed by scripts/sync.ps1 wins over this bundle.
    const ver = (dir) => { try { return JSON.parse(fs.readFileSync(path.join(dir, "manifest.json"), "utf8")).version.split(".").map(Number); } catch { return [0]; } };
    const older = (a, b) => { for (let i = 0; i < Math.max(a.length, b.length); i++) { if ((a[i] || 0) !== (b[i] || 0)) return (a[i] || 0) < (b[i] || 0); } return false; };
    if (fs.existsSync(bundledExt) && !older(ver(bundledExt), ver(destExt))) {
      fs.mkdirSync(destExt, { recursive: true });
      for (const file of fs.readdirSync(bundledExt)) {
        const s = path.join(bundledExt, file);
        const d = path.join(destExt, file);
        if (fs.statSync(s).isFile()) {
          const buf = fs.readFileSync(s);
          if (!fs.existsSync(d) || !fs.readFileSync(d).equals(buf)) fs.writeFileSync(d, buf);
        }
      }
    }
    if (fs.existsSync(bundled)) {
      fs.mkdirSync(destDir, { recursive: true });
      const srcBuf = fs.readFileSync(bundled);
      if (!fs.existsSync(dest) || (!fs.readFileSync(dest).equals(srcBuf) && fs.statSync(bundled).mtimeMs >= fs.statSync(dest).mtimeMs)) {
        fs.writeFileSync(dest, srcBuf);
      }
      return dest;
    }
  } catch { /* fallback to bundled */ }
  return bundled;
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
