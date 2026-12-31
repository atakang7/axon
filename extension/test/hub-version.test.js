const test = require('node:test');
const assert = require('node:assert');
const cp = require('node:child_process');
const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');

const BRIDGE = path.join(__dirname, '..', 'mentor-bridge.cjs');

// A running hub is only replaced when HUB_VERSION goes up. If this fails you changed the hub:
// raise HUB_VERSION in mentor-bridge/hub-config.cjs, then record the new pair here.
const RECORDED = { version: 2, hash: '549af72c273d4e11' };

test('a change to the hub raises HUB_VERSION', () => {
  const read = (name) => fs.readFileSync(path.join(__dirname, '..', 'mentor-bridge', name), 'utf8').replace(/\r\n/g, '\n');
  const hub = read('ws-frames.cjs') + read('hub-daemon.cjs');
  const hash = crypto.createHash('sha256').update(hub).digest('hex').slice(0, 16);
  const version = Number(/const HUB_VERSION = (\d+)/.exec(read('hub-config.cjs'))[1]);
  assert.deepStrictEqual({ version, hash }, RECORDED);
});

const status = (port) => new Promise((resolve) => {
  http.get({ host: '127.0.0.1', port, path: '/status' }, (res) => {
    let d = ''; res.on('data', (c) => { d += c; }); res.on('end', () => resolve(JSON.parse(d)));
  }).on('error', () => resolve(null));
});

// Starts a stand-in hub that reports `version`, then a bridge, and returns who answers afterwards.
async function afterStart(version) {
  const old = cp.spawn(process.execPath, ['-e', `
    const s = require('http').createServer((q, r) => r.end(JSON.stringify({ ok: true, hubPid: process.pid, hubVersion: ${version} })));
    s.listen(0, '127.0.0.1', () => console.log(s.address().port));`], { stdio: ['ignore', 'pipe', 'inherit'] });
  const port = Number(await new Promise((r) => old.stdout.once('data', r)));
  let now;
  try {
    const env = { ...process.env, AXON_CHROME_HUB_PORT: String(port), AXON_CHROME_HUB: '' };
    cp.execFileSync(process.execPath, ['-e', `require(${JSON.stringify(BRIDGE)}).ensureHubRunning().then(() => process.exit(0))`], { env, timeout: 20000 });
    now = await status(port);
    return { oldPid: old.pid, now };
  } finally {
    old.kill();
    if (now && now.hubPid !== old.pid) process.kill(now.hubPid);
  }
}

test('a start replaces a hub older than itself', async () => {
  const { oldPid, now } = await afterStart(undefined);
  assert.notStrictEqual(now.hubPid, oldPid);
  assert.strictEqual(now.hubVersion, RECORDED.version);
});

test('a start keeps a hub that is as new or newer', async () => {
  const { oldPid, now } = await afterStart(RECORDED.version + 1);
  assert.strictEqual(now.hubPid, oldPid);
});
