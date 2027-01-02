const test = require('node:test');
const assert = require('node:assert');
const cp = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

const BRIDGE = path.join(__dirname, '..', 'mentor-bridge.cjs');

const freePort = () => new Promise((resolve) => {
  const s = net.createServer().listen(0, '127.0.0.1', () => { const { port } = s.address(); s.close(() => resolve(port)); });
});

// Opens the extension's socket as `origin` and returns the hub's first words.
const knock = (port, origin) => new Promise((resolve) => {
  const s = net.connect(port, '127.0.0.1', () => s.write(
    `GET /extension HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: a\r\nSec-WebSocket-Version: 13\r\n${origin ? `Origin: ${origin}\r\n` : ''}\r\n`));
  let said = '';
  s.on('data', (d) => { said += d; s.destroy(); });
  s.on('error', () => {});
  s.on('close', () => resolve(said.split('\r\n')[0]));
});

test('the Chrome hub answers only who holds its key, and takes only an extension as its Chrome', async () => {
  const config = fs.mkdtempSync(path.join(os.tmpdir(), 'axon-hub-'));
  const port = await freePort();
  const env = { ...process.env, XDG_CONFIG_HOME: config, AXON_CHROME_HUB_PORT: String(port), AXON_CHROME_HUB_KEY: '' };
  const hub = cp.spawn(process.execPath, [BRIDGE, '--hub'], { env, stdio: 'ignore' });
  const url = `http://127.0.0.1:${port}`;
  try {
    for (let i = 0; i < 100; i++) {
      if (await fetch(`${url}/status`).then((r) => r.ok, () => false)) break;
      await new Promise((r) => setTimeout(r, 50));
    }
    const unlock = (key) => fetch(`${url}/council-unlock`, { method: 'POST', body: '{}', headers: key ? { Authorization: `Bearer ${key}` } : {} }).then((r) => r.status);
    const key = fs.readFileSync(path.join(config, 'axon', 'hub.key'), 'utf8');
    assert.strictEqual(await unlock(), 401);
    assert.strictEqual(await unlock('guess'), 401);
    assert.strictEqual(await unlock(key), 200);
    assert.strictEqual((await fetch(`${url}/call`, { method: 'POST', body: '{"command":"list_pages"}' })).status, 401);

    assert.strictEqual(await knock(port), '');
    assert.strictEqual(await knock(port, 'https://evil.example'), '');
    assert.match(await knock(port, 'chrome-extension://abcdef'), /^HTTP\/1.1 101/);
  } finally {
    hub.kill();
    fs.rmSync(config, { recursive: true, force: true });
  }
});
