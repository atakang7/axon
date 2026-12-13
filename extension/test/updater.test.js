const test = require("node:test");
const assert = require("node:assert");
const crypto = require("node:crypto");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { Updater, assetName, olderThan } = require("../updater");

const release = (tag, extra = {}) => ({
  tag_name: tag, published_at: "2026-12-01T00:00:00Z", draft: false, prerelease: false,
  assets: [assetName(), "checksums.txt", "cortex-agent.vsix"].map((name) => ({ name, browser_download_url: `x:/${tag}/${name}` })), ...extra
});

// A GitHub with three releases for this machine; a file's content is its tag.
function setup(t, { installed = "v1.1.0", extension = "1.2.0", badSum = false } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "axon-updater-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const exe = path.join(dir, "axon.exe");
  fs.writeFileSync(exe, installed);
  const releases = [release("v1.2.0"), release("v1.10.0"), release("v1.1.0"), release("v9.0.0", { draft: true }), release("v8.0.0", { assets: [] })];
  const store = new Map(), calls = { installed: 0, vsix: [] };
  const updater = new Updater({
    executable: () => exe, extensionVersion: extension, storageDir: path.join(dir, "store"),
    memory: { get: (k) => store.get(k), update: async (k, v) => { store.set(k, v); } },
    installExtension: async (file) => { calls.vsix.push(path.basename(file)); },
    onChange: () => {}, onInstalled: () => { calls.installed++; },
    fetch: async (url, options = {}) => {
      if (options.method === "HEAD") return { ok: true, url: `https://github.com/atakang7/axon/releases/tag/${releases.newest}` };
      releases.api = (releases.api || 0) + url.startsWith("https://api.github.com/");
      if (url.startsWith("https://api.github.com/")) return Response.json(releases);
      const [, tag, name] = url.split("/");
      if (name !== "checksums.txt") return new Response(tag);
      return new Response(`${crypto.createHash("sha256").update(badSum ? "other" : tag).digest("hex")}  ${assetName()}\n`);
    }
  });
  updater.run = async (file) => fs.readFileSync(file, "utf8");
  return { updater, releases, calls, exe, read: () => fs.readFileSync(exe, "utf8"), held: () => fs.existsSync(`${exe}.hold`) && fs.readFileSync(`${exe}.hold`, "utf8").trim() };
}

test("versions order by number, and a build from main comes before its release", () => {
  assert.ok(olderThan("v1.2.0", "v1.10.0"));
  assert.ok(olderThan("v2.17.19-0.20261213-abc", "v2.17.19"));
  assert.ok(!olderThan("v2.17.19-0.20261213-abc", "v2.17.18"));
  assert.ok(!olderThan("2.0.0", "v2.0.0"));
});

test("asset names match the release workflow", () => {
  assert.equal(assetName("win32", "x64"), "axon_windows_amd64.exe");
  assert.equal(assetName("linux", "arm64"), "axon_linux_arm64");
  assert.equal(assetName("linux", "ia32"), "axon_linux_386");
});

test("a newer release is offered and nothing is installed until it is picked", async (t) => {
  const { updater, read } = setup(t);
  await updater.check();
  assert.deepEqual(updater.state.releases.map((r) => r.tag), ["v1.10.0", "v1.2.0", "v1.1.0"]);
  assert.equal(updater.state.offer, true);
  assert.equal(read(), "v1.1.0");
});

test("updating installs axon and the extension, then asks for a reload", async (t) => {
  const { updater, calls, read, held } = setup(t);
  await updater.check();
  await updater.install("v1.10.0");
  assert.equal(read(), "v1.10.0");
  assert.equal(held(), false);
  assert.deepEqual(calls, { installed: 1, vsix: ["cortex-agent-v1.10.0.vsix"] });
  assert.equal(updater.state.reload, true);
  assert.equal(updater.state.offer, false);
});

test("an older pick is held, keeps the extension, and is not nagged about", async (t) => {
  const { updater, calls, read, held } = setup(t, { installed: "v1.10.0", extension: "1.10.0" });
  await updater.check();
  assert.equal(updater.state.offer, false);
  await updater.install("v1.1.0");
  assert.equal(read(), "v1.1.0");
  assert.equal(held(), "v1.1.0");
  assert.deepEqual(calls.vsix, []);
  await updater.check();
  assert.equal(updater.state.offer, false);
  await updater.install("v1.10.0");
  assert.equal(held(), false);
});

test("a skipped version is not offered again", async (t) => {
  const { updater } = setup(t);
  await updater.check();
  await updater.skip();
  await updater.check();
  assert.equal(updater.state.offer, false);
});

test("a bad download leaves the installed axon alone and says why", async (t) => {
  const { updater, calls, exe, read } = setup(t, { badSum: true });
  await updater.check();
  await updater.install("v1.10.0");
  assert.equal(read(), "v1.1.0");
  assert.match(updater.state.error, /checksum/);
  assert.equal(calls.installed, 0);
  assert.deepEqual(fs.readdirSync(path.dirname(exe)), ["axon.exe"]);
});

test("the check every minute only reads the list when a newer release is out, and only asks", async (t) => {
  const { updater, releases, read } = setup(t, { installed: "v1.10.0", extension: "1.10.0" });
  await updater.check();
  releases.newest = "v1.10.0";
  await updater.poll();
  assert.equal(releases.api, 1);
  assert.equal(updater.state.offer, false);
  releases.push(release("v1.11.0"));
  releases.newest = "v1.11.0";
  await updater.poll();
  assert.equal(updater.state.offer, true);
  assert.equal(updater.state.latest, "v1.11.0");
  assert.equal(read(), "v1.10.0");
});
