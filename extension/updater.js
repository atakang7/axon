const childProcess = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");

const RELEASES = "https://api.github.com/repos/atakang7/axon/releases?per_page=100";
const LATEST = "https://github.com/atakang7/axon/releases/latest";
const ARCH = { x64: "amd64", ia32: "386", ppc64: "ppc64le" };

function assetName(platform = process.platform, arch = process.arch) {
  const system = platform === "win32" ? "windows" : platform;
  return `axon_${system}_${ARCH[arch] || arch}${platform === "win32" ? ".exe" : ""}`;
}

// The same order as olderThan in cmd/axon/version.go: a build of an untagged
// commit (v2.17.19-0.<date>-<commit>) comes before release v2.17.19.
function olderThan(a, b) {
  const parse = (v) => /^v?(\d+)\.(\d+)\.(\d+)(-[^+]+)?/.exec(String(v || ""));
  const x = parse(a), y = parse(b);
  if (!x || !y) return String(a || "") !== String(b || "");
  for (let i = 1; i <= 3; i++) if (Number(x[i]) !== Number(y[i])) return Number(x[i]) < Number(y[i]);
  return Boolean(x[4]) && !y[4];
}

// Updater owns which axon release the UI runs. It finds releases, says when a
// newer one exists, and installs the one the user picks, newer or older. It
// does this itself rather than through `axon update`, so that going back to a
// release that knows nothing about picking versions is never a dead end.
class Updater {
  constructor({ executable, extensionVersion, memory, storageDir, installExtension, onChange, onInstalled, fetch: get }) {
    Object.assign(this, { executable, extensionVersion, memory, storageDir, installExtension, onChange, onInstalled });
    this.fetch = get || globalThis.fetch;
    this.found = new Map();
    // What the webview shows. The object is shared with every chat's meta.
    this.state = { current: "", latest: "", offer: false, releases: [], loading: false, installing: "", error: "", reload: false };
  }

  set(change) {
    Object.assign(this.state, change);
    const { current, latest } = this.state;
    const behind = olderThan(current, latest) || olderThan(this.extensionVersion, latest);
    this.state.offer = Boolean(current && latest && behind && !this.state.reload && this.memory.get("axon.skippedVersion") !== latest);
    this.onChange();
  }

  run(file) {
    return new Promise((resolve, reject) => {
      childProcess.execFile(file, ["-version"], { windowsHide: true, timeout: 10000, env: { ...process.env, AXON_NO_AUTO_UPDATE: "1" } },
        (error, out) => (error ? reject(error) : resolve((/\bv?\d+\.\d+\.\d+\S*/.exec(String(out)) || [""])[0])));
    });
  }

  async download(url) {
    const response = await this.fetch(url, { headers: { "User-Agent": "cortex-agent" }, signal: AbortSignal.timeout(120000) });
    if (!response.ok) throw new Error(`GitHub answered ${response.status}`);
    return response;
  }

  // check refreshes the installed version and the release list. Only releases
  // with a binary for this machine are listed.
  async check() {
    if (this.state.loading || this.state.installing) return;
    this.set({ loading: true, error: "" });
    const current = await this.run(this.executable()).catch(() => "");
    try {
      const all = await (await this.download(RELEASES)).json();
      const usable = all.filter((r) => !r.draft && !r.prerelease && r.assets.some((a) => a.name === assetName()));
      usable.sort((a, b) => (olderThan(a.tag_name, b.tag_name) ? 1 : -1));
      this.found = new Map(usable.map((r) => [r.tag_name, r]));
      this.set({ loading: false, current, latest: usable[0]?.tag_name || "", releases: usable.map((r) => ({ tag: r.tag_name, date: r.published_at })) });
    } catch (error) {
      this.set({ loading: false, current, error: `Could not read the releases: ${error.message}` });
    }
  }

  // poll runs every minute. It reads where the release page redirects to, because
  // GitHub allows only 60 API calls an hour; the list is read when that changes.
  async poll() {
    if (this.state.loading || this.state.installing) return;
    try {
      const response = await this.fetch(LATEST, { method: "HEAD", headers: { "User-Agent": "cortex-agent" }, signal: AbortSignal.timeout(20000) });
      const tag = /\/releases\/tag\/([^/?#]+)/.exec(response.url)?.[1];
      if (response.ok && tag && olderThan(this.state.latest, tag)) await this.check();
    } catch { /* offline: the next minute tries again */ }
  }

  async skip() {
    await this.memory.update("axon.skippedVersion", this.state.latest);
    this.set({});
  }

  async install(tag) {
    const release = this.found.get(tag);
    if (!release || this.state.installing) return;
    this.set({ installing: tag, error: "" });
    try {
      if (this.state.current !== tag) {
        await this.installBinary(release);
        this.set({ current: tag });
      }
      const latest = tag === this.state.latest;
      // An older choice stays: do not offer the same newer release again.
      await this.memory.update("axon.skippedVersion", latest ? "" : this.state.latest);
      // The extension only moves forward, so this picker is always there.
      const reload = latest && olderThan(this.extensionVersion, tag) && await this.updateExtension(release);
      this.set({ installing: "", reload: this.state.reload || reload });
    } catch (error) {
      this.set({ installing: "", error: `Could not switch to ${tag}: ${error.message}` });
    }
    if (this.state.current === tag) this.onInstalled();
  }

  async updateExtension(release) {
    const asset = release.assets.find((a) => a.name === "cortex-agent.vsix");
    if (!asset) return false;
    const file = path.join(this.storageDir, `cortex-agent-${release.tag_name}.vsix`);
    fs.mkdirSync(this.storageDir, { recursive: true });
    fs.writeFileSync(file, Buffer.from(await (await this.download(asset.browser_download_url)).arrayBuffer()));
    await this.installExtension(file);
    return true;
  }

  async installBinary(release) {
    const name = assetName();
    const url = (n) => release.assets.find((a) => a.name === n)?.browser_download_url;
    const data = Buffer.from(await (await this.download(url(name))).arrayBuffer());
    if (url("checksums.txt")) {
      const sums = await (await this.download(url("checksums.txt"))).text();
      const want = sums.split(/\r?\n/).map((line) => line.trim().split(/\s+\*?/)).find((f) => f[1] === name)?.[0];
      if (want !== crypto.createHash("sha256").update(data).digest("hex")) throw new Error("the download does not match its checksum");
    }
    let target = this.executable();
    if (!path.isAbsolute(target)) target = path.join(os.homedir(), ".local", "bin", path.basename(target)); // not installed yet
    fs.mkdirSync(path.dirname(target), { recursive: true });
    if (fs.existsSync(target)) target = fs.realpathSync(target);
    // Keeps the .exe ending: Windows does not start a file without it.
    const candidate = `${target}.new.${process.pid}${path.extname(target)}`;
    try {
      fs.writeFileSync(candidate, data, { mode: 0o755 });
      await this.run(candidate);
      swap(target, candidate);
    } catch (error) {
      fs.rmSync(candidate, { force: true });
      throw error;
    }
    // axon reads this on start and leaves a deliberately older version alone.
    if (release.tag_name === this.state.latest) fs.rmSync(`${target}.hold`, { force: true });
    else fs.writeFileSync(`${target}.hold`, release.tag_name + "\n");
  }
}

// A running program cannot be overwritten on Windows, but it can be renamed.
function swap(target, candidate) {
  if (process.platform !== "win32" || !fs.existsSync(target)) return fs.renameSync(candidate, target);
  const old = `${target}.old.${Date.now()}`; // axon deletes these on start
  fs.renameSync(target, old);
  try { fs.renameSync(candidate, target); } catch (error) { fs.renameSync(old, target); throw error; }
  try { fs.unlinkSync(old); } catch { /* still running */ }
}

module.exports = { Updater, assetName, olderThan };
