const test = require('node:test');
const assert = require('node:assert');
const cp = require('node:child_process');
const http = require('node:http');
const path = require('node:path');

const BRIDGE = path.join(__dirname, '..', 'mentor-bridge.cjs');

// A stand-in Chrome hub that records the commands it gets.
async function hub(connected = true) {
  const calls = [];
  const server = http.createServer((req, res) => {
    if (req.url === '/status') return res.end(JSON.stringify({ ok: true, hubVersion: 99, extensionConnected: connected }));
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => {
      const { command } = JSON.parse(body);
      calls.push(command);
      res.end(JSON.stringify({ ok: true, result: { text: command } }));
    });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  return { calls, port: server.address().port, close: () => { server.closeAllConnections(); server.close(); } };
}

// Runs the steps in one bridge process and returns each reply or error.
async function run(hubs, steps, localPort = 1) {
  const code = `const b = require(${JSON.stringify(BRIDGE)});
    (async () => { const out = []; for (const [n, a] of ${JSON.stringify(steps)}) { try { out.push(await b.handleBrowserTool(n, a)); } catch (e) { out.push('ERR ' + e.message); } }
    console.log(JSON.stringify({ out, enum: (b.BROWSER_TOOLS.find((t) => t.name === 'new_page').inputSchema.properties.browser || {}).enum, required: b.BROWSER_TOOLS.find((t) => t.name === 'new_page').inputSchema.required || [] })); process.exit(0); })();`;
  const env = { ...process.env, CORTEX_CHROME_HUB: hubs, CORTEX_CHROME_HUB_PORT: String(localPort), CORTEX_AGENT_ID: '' };
  const { stdout } = await new Promise((resolve, reject) => cp.execFile(process.execPath, ['-e', code], { env, timeout: 15000 }, (e, stdout) => (e ? reject(e) : resolve({ stdout }))));
  return JSON.parse(stdout);
}

test('pc is the default, lab is used when asked for, and the choice sticks', async () => {
  const pc = await hub(), lab = await hub();
  try {
    const r = await run(`pc=127.0.0.1:${pc.port},lab=127.0.0.1:${lab.port}`, [
      ['new_page', { url: 'https://a.test' }],
      ['new_page', { url: 'https://b.test', browser: 'lab' }],
      ['click', { uid: 'e1' }],
      ['batch', { actions: [{ tool: 'select_page', args: { browser: 'pc', pageId: 1 } }, { tool: 'hover', args: { uid: 'e2' } }] }],
      ['new_page', { url: 'https://c.test', browser: 'phone' }],
    ]);
    assert.deepStrictEqual(r.enum, ['pc', 'lab']);
    assert.ok(r.required.includes('browser'));
    assert.deepStrictEqual(pc.calls, ['new_page', 'select_page', 'hover']);
    assert.deepStrictEqual(lab.calls, ['new_page', 'click']);
    assert.match(r.out[0], /^\[pc browser\]/);
    assert.match(r.out[1], /^\[lab browser\]/);
    assert.match(r.out[4], /ERR Unknown browser "phone"/);
  } finally { pc.close(); lab.close(); }
});

test('a browser that was asked for is never swapped for another', async () => {
  const pc = await hub(), lab = await hub(false);
  try {
    const r = await run(`pc=local,lab=127.0.0.1:${lab.port}`, [['new_page', { url: 'https://a.test', browser: 'lab' }], ['list_pages', {}]], pc.port);
    assert.match(r.out[0], /ERR The lab browser is not reachable/);
    assert.match(r.out[1], /^\[pc browser\]/);
    assert.deepStrictEqual(pc.calls, ['list_pages']);
  } finally { pc.close(); lab.close(); }
});

test('unnamed hubs keep working: the first that has a Chrome is the default', async () => {
  const pc = await hub(false), lab = await hub();
  try {
    const r = await run(`127.0.0.1:${pc.port},127.0.0.1:${lab.port}`, [['new_page', { url: 'https://a.test' }]]);
    assert.match(r.out[0], /^\[lab browser\]/);
    assert.deepStrictEqual(lab.calls, ['new_page']);
  } finally { pc.close(); lab.close(); }
});

test('with one browser there is nothing to choose', async () => {
  const only = await hub();
  try {
    const r = await run('', [['new_page', { url: 'https://a.test' }]], only.port);
    assert.strictEqual(r.enum, undefined);
    assert.ok(!r.required.includes('browser'));
    assert.strictEqual(r.out[0], 'new_page');
  } finally { only.close(); }
});
