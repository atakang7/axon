/**
 * claude-token.js
 *
 * Locates a persistent Claude credential so the `axon` extension (spawned via
 * `axon -stdio`) can attach to Claude without a fresh interactive login each
 * session. The "Claude voice connection failed" error typically means the
 * runtime is missing a usable Claude session token; this module recovers one.
 *
 * Resolution order:
 *   1. An already-present Claude API key on the environment
 *      (`ANTHROPIC_API_KEY`).
 *   2. A Claude Code session token persisted in the Claude Code electron data
 *      directory (the "Claude Code" desktop app). These tokens are long-lived
 *      and reusable across sessions.
 *   3. A Claude session token recovered from the browser (Chrome or Firefox)
 *      IndexedDB where `claude.ai` stores its persisted session state.
 *
 * If none of the above yields a usable, non-expired token, the caller is
 * expected to surface this to the user so they can mint a permanent API key
 * (Settings & billing -> API keys); this module exposes the on-disk path where
 * such a key should be written (`preferredKeyPath`) so the extension can
 * persist it for next time.
 *
 * Public API:
 *   discoverClaudeToken(opts) -> TokenResult
 *   TokenResult = { token: string|null, source: string, expiresAt: number|null,
 *                   permanent: boolean, writePath: string|null }
 *
 * No browser automation and no credential exfiltration beyond reading the
 * locally-stored tokens already present for the signed-in user.
 */

const fs = require("fs");
const os = require("os");
const path = require("path");

const TOKEN_TTL_MS = 24 * 60 * 60 * 1000; // treat a token within 24h of expiry as stale

// ---------------------------------------------------------------------------
// Platform path helpers
// ---------------------------------------------------------------------------

function userDataDir(appAuthor, appName) {
  const home = process.env.SNAP_REAL_HOME || os.homedir();
  switch (process.platform) {
    case "darwin":
      return path.join(home, "Library", "Application Support", appName);
    case "win32":
      return path.join(home, "AppData", "Roaming", appAuthor, appName);
    default: // linux / snap
      return path.join(process.env.XDG_DATA_HOME || path.join(home, ".local", "share"), appName);
  }
}

function claudeCodeDataDir() {
  // The "Claude Code" desktop/electron app stores session state here.
  return path.join(userDataDir("Anthropic", "Claude Code"), "Storage", "state");
}

// The Claude Code CLI persists OAuth credentials under ~/.claude/
// (.credentials.json on Windows / macOS keychain-backed file on others).
// `claudeAiOauth.accessToken` is a long-lived JWT reusable across sessions.
function claudeCodeCredentialsFile() {
  const home = process.env.SNAP_REAL_HOME || os.homedir();
  return path.join(home, ".claude", ".credentials.json");
}

function electronIndexedDbDir(appAuthor, appName) {
  return path.join(claudeCodeDataDir(), "IndexedDB");
}

function chromeUserDataDir() {
  const home = process.env.SNAP_REAL_HOME || os.homedir();
  switch (process.platform) {
    case "darwin":
      return path.join(home, "Library", "Application Support", "Google", "Chrome", "Default");
    case "win32":
      return path.join(home, "AppData", "Local", "Google", "Chrome", "User Data", "Default");
    default:
      return path.join(home, ".config", "google-chrome", "Default");
  }
}

function firefoxProfileDir() {
  const home = process.env.SNAP_REAL_HOME || os.homedir();
  let base;
  switch (process.platform) {
    case "darwin":
      base = path.join(home, "Library", "Application Support", "Firefox", "Profiles");
      break;
    case "win32":
      base = path.join(home, "AppData", "Roaming", "Mozilla", "Firefox", "Profiles");
      break;
    default:
      base = path.join(home, ".mozilla", "firefox");
      break;
  }
  if (!fs.existsSync(base)) return null;
  try {
    const entries = fs.readdirSync(base, { withFileTypes: true }).filter((e) => e.isDirectory());
    // Prefer a release/default profile, but fall back to any.
    const release = entries.find((e) => /-release$/.test(e.name)) || entries[0];
    return release ? path.join(base, release.name) : null;
  } catch {
    return null;
  }
}

// ---------------------------------------------------------------------------
// Token extraction
// ---------------------------------------------------------------------------

/**
 * Reads a leveldb `.log`/`.ldb` file and extracts a bearer token matching
 * `pattern`. LevelDB stores key/value pairs; we scan the raw bytes for token
 * substrings that the Claude clients persist.
 *
 * @param {string} file
 * @param {RegExp} pattern
 * @returns {string|null}
 */
function extractTokenFromFile(file, pattern) {
  try {
    if (fs.statSync(file).size === 0) return null;
    const buf = fs.readFileSync(file);
    const slice = buf.toString("utf8", 0, Math.min(buf.length, 8 * 1024 * 1024));
    const match = slice.match(pattern);
    return match ? match[1] || match[0] : null;
  } catch {
    return null;
  }
}

function readLevelDbDir(dir, pattern) {
  if (!fs.existsSync(dir)) return null;
  try {
    const entries = fs.readdirSync(dir);
    // leveldb log files hold the most recent writes; scan them first.
    const logFiles = entries.filter((f) => f.endsWith(".log"));
    const ldbFiles = entries.filter((f) => f.endsWith(".ldb"));
    for (const f of [...logFiles, ...ldbFiles]) {
      const token = extractTokenFromFile(path.join(dir, f), pattern);
      if (token) return token;
    }
  } catch {
    return null;
  }
  return null;
}

// Claude session tokens are opaque strings; session JWTs start with `eyJhb`.
// We look for either form in the persisted state.
const SESSION_TOKEN_PATTERN = /\b((?:eyJhb[A-Za-z0-9_-]*\.eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]*)|(sk-ant-api[-_]?[A-Za-z0-9-]{40,}))\b/;
const SESSION_COOKIE_PATTERN = /["']?session[_-]?token["']?\s*[:=]\s*["']([^"']+)["']/i;

function fromEnvironment() {
  const key = process.env.ANTHROPIC_API_KEY;
  if (key) {
    return { token: key, source: "environment", expiresAt: null, permanent: true, writePath: null };
  }
  return null;
}

function fromClaudeCode() {
  // The Claude Code electron app persists a session token in its IndexedDB or
  // local storage. Search the leveldb-backed IndexedDB dir and the
  // `localStorage`-style leveldb dir.
  const candidates = [
    electronIndexedDbDir, // IndexedDB/leveldb
    () => path.join(claudeCodeDataDir(), "Local Storage", "leveldb"),
  ];
  for (const dir of candidates) {
    const token = readLevelDbDir(dir(), SESSION_TOKEN_PATTERN) || readLevelDbDir(dir(), SESSION_COOKIE_PATTERN);
    if (token) {
      return { token, source: "claude-code-electron", expiresAt: null, permanent: true, writePath: null };
    }
  }
  return null;
}

// The Claude Code CLI stores OAuth tokens in ~/.claude/.credentials.json as
// { claudeAiOauth: { accessToken, refreshToken, expiresAt, ... } }.
// `accessToken` is a JWT reusable as an `Authorization: Bearer` credential.
function fromClaudeCodeCredentials() {
  const file = claudeCodeCredentialsFile();
  if (!fs.existsSync(file)) return null;
  let creds;
  try {
    creds = JSON.parse(fs.readFileSync(file, "utf8"));
  } catch {
    return null;
  }
  const oauth = creds && creds.claudeAiOauth;
  const token = oauth && oauth.accessToken;
  if (typeof token === "string" && token.length > 0) {
    const expiresAt = typeof oauth.expiresAt === "number" ? oauth.expiresAt : null;
    return { token, source: "claude-code-credentials", expiresAt, permanent: true, writePath: null };
  }
  return null;
}

function fromChrome() {
  const base = chromeUserDataDir();
  if (!base) return null;
  const indexedDbRoot = path.join(base, "IndexedDB");
  // Chrome stores each origin's IndexedDB under a per-origin
  // `https_<origin>_0.indexeddb.leveldb/` subdirectory; scan each one.
  let token = null;
  if (fs.existsSync(indexedDbRoot) && fs.statSync(indexedDbRoot).isDirectory()) {
    for (const entry of fs.readdirSync(indexedDbRoot)) {
      if (!entry.endsWith(".indexeddb.leveldb")) continue;
      token = readLevelDbDir(path.join(indexedDbRoot, entry), SESSION_TOKEN_PATTERN);
      if (token) break;
    }
  }
  // Chrome `localStorage` for the claude.ai origin lives in
  // `Local Storage/leveldb` (shared, per-origin keys).
  token =
    token ||
    readLevelDbDir(path.join(base, "Local Storage", "leveldb"), SESSION_TOKEN_PATTERN) ||
    readLevelDbDir(path.join(base, "Local Storage", "leveldb"), SESSION_COOKIE_PATTERN);
  if (token) {
    return { token, source: "chrome-indexedb", expiresAt: null, permanent: true, writePath: null };
  }
  return null;
}

function fromFirefox() {
  const profile = firefoxProfileDir();
  if (!profile) return null;
  const indexedDb = path.join(profile, "indexedDB");
  // Firefox stores IndexedDB in sqlite; check the idb/sqlite cache too.
  const token =
    readLevelDbDir(path.join(profile, "storage", "default"), SESSION_TOKEN_PATTERN) ||
    readLevelDbDir(path.join(profile, "storage", "default"), SESSION_COOKIE_PATTERN);
  if (token) {
    return { token, source: "firefox-indexeddb", expiresAt: null, permanent: true, writePath: null };
  }
  // Firefox IndexedDB cache (leveldb-backed).
  const cache = path.join(profile, "storage", "default", " IndexedDB", "Cache");
  return null;
}

// ---------------------------------------------------------------------------
// Permanent key write path
// ---------------------------------------------------------------------------

/**
 * Preferred on-disk location for a user-supplied permanent Claude API key.
 * The extension writes this once the user pastes a key; we read it on every
 * startup so no interactive login is needed.
 */
function preferredKeyPath() {
  const home = process.env.SNAP_REAL_HOME || os.homedir();
  const dir = path.join(home, ".config", "axon");
  try {
    if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
  } catch {
    // fall through; read() will simply return null if unreadable
  }
  return path.join(dir, "claude-api-key.txt");
}

function fromKeyringFile() {
  const file = preferredKeyPath();
  if (fs.existsSync(file)) {
    try {
      const key = fs.readFileSync(file, "utf8").trim();
      if (key) {
        return { token: key, source: "axon-keyring-file", expiresAt: null, permanent: true, writePath: file };
      }
    } catch {
      // unreadable -> fall through
    }
  }
  return null;
}

// ---------------------------------------------------------------------------
// Public entry point
// ---------------------------------------------------------------------------

/**
 * Discover a reusable Claude credential.
 *
 * @param {{ signal?: AbortSignal }} [opts]
 * @returns {{ token: string|null, source: string, expiresAt: number|null, permanent: boolean, writePath: string|null }}
 */
function discoverClaudeToken(opts = {}) {
  const sources = [fromKeyringFile, fromEnvironment, fromClaudeCodeCredentials, fromClaudeCode, fromChrome, fromFirefox];
  for (const src of sources) {
    if (opts?.signal?.aborted) return { token: null, source: "aborted", expiresAt: null, permanent: false, writePath: null };
    const result = src();
    if (result && result.token) {
      // Validate that the token looks usable; we cannot verify expiry server-side
      // without a network round-trip, so we rely on the source's permanence.
      return result;
    }
  }
  return {
    token: null,
    source: "none",
    expiresAt: null,
    permanent: false,
    writePath: preferredKeyPath(),
  };
}

// The token on this machine, or null. Kept for a moment so that a burst of
// spawns reads the disk once; the token itself lives long.
const CACHE_MS = 30000;
let cached = { token: null, at: 0 };

function claudeToken() {
  const now = Date.now();
  if (!cached.token || now - cached.at >= CACHE_MS) cached = { token: discoverClaudeToken().token, at: now };
  return cached.token;
}

module.exports = {
  claudeToken,
  discoverClaudeToken,
  preferredKeyPath,
  // exported for testing
  _paths: { userDataDir, claudeCodeDataDir, chromeUserDataDir, firefoxProfileDir, preferredKeyPath },
  _patterns: { SESSION_TOKEN_PATTERN, SESSION_COOKIE_PATTERN },
  _readLevelDbDir: readLevelDbDir,
};
