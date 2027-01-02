// Turns the axon.* settings into the axon binary to run and its flags.
const fs = require("fs");
const os = require("os");
const path = require("path");

function configArgs(config) {
  const args = [];
  const configPath = expandHome(config.get("configPath", ""));
  if (configPath) args.push("-config", configPath);
  const agent = expandHome(config.get("agent", ""));
  if (agent) args.push("-agent", agent);
  // -1 means "not set here", so the flag is left off and axon falls back to
  // axon.yaml, then to axon's model.context_limit. 0 is a real request for
  // no ceiling at all and must be passed through.
  const limit = Number(config.get("contextLimit", -1));
  if (Number.isFinite(limit) && limit >= 0) args.push("-context-limit", String(Math.floor(limit)));
  const mode = String(config.get("mode", "default") || "default");
  if (mode !== "default") args.push("-mode", mode);
  return args;
}

// resolveExecutable turns axon.executablePath into something spawnable. A
// configured path that does not exist falls back to the usual install places
// and PATH instead of failing every start with ENOENT; warn says so.
function resolveExecutable(value, warn = () => {}) {
  let expanded = expandHome(value || "axon");
  if (process.platform === "win32" && !path.extname(expanded)) expanded += ".exe";
  const hasDir = expanded.includes(path.sep) || expanded.includes("/");
  if (hasDir && fs.existsSync(expanded)) return expanded;
  const name = path.basename(expanded);
  const realHome = process.env.SNAP_REAL_HOME || os.homedir();
  const candidates = [path.join(realHome, ".local", "bin", name), path.join(realHome, "go", "bin", name)];
  const found = candidates.find(fs.existsSync) || onPath(name);
  if (hasDir) warn(found ? `axon.executablePath ${expanded} does not exist; using ${found}.` : `axon.executablePath ${expanded} does not exist and ${name} was not found on PATH.`);
  return found || (hasDir ? expanded : name);
}

function onPath(name) {
  for (const dir of (process.env.PATH || "").split(path.delimiter)) {
    if (dir && fs.existsSync(path.join(dir, name))) return path.join(dir, name);
  }
  return "";
}

function expandHome(value, home = process.env.SNAP_REAL_HOME || os.homedir()) {
  if (!value) return "";
  return value === "~" ? home : value.startsWith("~/") ? path.join(home, value.slice(2)) : value;
}

function shellQuote(value) {
  if (process.platform === "win32") return "'" + String(value).replace(/'/g, "''") + "'";
  return `'${String(value).replace(/'/g, `'"'"'`)}'`;
}

module.exports = { configArgs, expandHome, onPath, resolveExecutable, shellQuote };
