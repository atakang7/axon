// Regression: a tab the agent opens in the background must behave as if a person opened
// it, without taking focus. Unprimed, Chrome treats it as hidden and never activated:
// play() is refused (NotAllowedError) or deferred, so the player never plays. primeTab
// (run by new_page/navigate_page) renders it, emulates focus and gives it user activation.
// Runs the real service-worker code against real Chrome over plain CDP (Playwright fakes
// every page as visible).
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { workerContext } = require('./worker-context.cjs');
const { spawn } = require('node:child_process');

const CHROME = ['C:/Program Files/Google/Chrome/Application/chrome.exe', '/usr/bin/google-chrome', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'].find((p) => fs.existsSync(p));
const T0 = Date.now(); const lap = (s) => process.env.LAP && console.log('LAP', s, Date.now() - T0);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function wav(sec = 2, rate = 8000) {
  const n = sec * rate, b = Buffer.alloc(44 + n * 2);
  b.write('RIFF', 0); b.writeUInt32LE(36 + n * 2, 4); b.write('WAVEfmt ', 8); b.writeUInt32LE(16, 16); b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22);
  b.writeUInt32LE(rate, 24); b.writeUInt32LE(rate * 2, 28); b.writeUInt16LE(2, 32); b.writeUInt16LE(16, 34); b.write('data', 36); b.writeUInt32LE(n * 2, 40);
  for (let i = 0; i < n; i++) b.writeInt16LE(Math.round(8000 * Math.sin(i / 8)), 44 + i * 2);
  return b;
}

async function startChrome(dir) {
  // CDP over a pipe (no port, no socket left behind). Chrome's real autoplay rule: a
  // document needs user activation to play() with sound.
  const proc = spawn(CHROME, ['--remote-debugging-pipe', `--user-data-dir=${path.join(dir, 'u')}`, '--no-first-run', '--no-default-browser-check', '--window-position=-2400,0', '--autoplay-policy=document-user-activation-required', 'about:blank'], { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'] });
  const out = proc.stdio[3], inp = proc.stdio[4];
  let id = 0, buf = ''; const wait = {};
  // Chrome that cannot start (e.g. no display on a CI runner) closes the pipe: answer every
  // pending call with an error so the test skips instead of dying on ECONNRESET.
  const fail = () => { for (const k of Object.keys(wait)) { wait[k]({ error: 'chrome exited' }); delete wait[k]; } };
  out.on('error', fail); inp.on('error', fail); proc.on('error', fail); proc.on('exit', fail);
  inp.on('data', (d) => {
    buf += d.toString();
    let i;
    while ((i = buf.indexOf('\0')) >= 0) { const m = JSON.parse(buf.slice(0, i)); buf = buf.slice(i + 1); if (wait[m.id]) { wait[m.id](m); delete wait[m.id]; } }
  });
  const send = (method, params = {}, sessionId) => new Promise((r) => { const i = ++id; wait[i] = (d) => r(d.result || { error: d.error }); out.write(JSON.stringify({ id: i, method, params, sessionId }) + '\0'); });
  const ok = await Promise.race([send('Browser.getVersion'), new Promise((r) => setTimeout(r, 15000).unref())]);
  const close = () => { proc.kill(); proc.unref(); out.destroy(); inp.destroy(); };
  if (!ok || ok.error) { close(); return null; }
  return { proc, send, close };
}

function loadWorker(cr, tabs, activated) {
  const stub = () => new Proxy(function () {}, { get: (t, k) => (k === 'then' ? undefined : stub()), apply: () => Promise.resolve({}) });
  const sid = (tabId) => tabs[tabId].sessionId;
  const real = {
    scripting: { executeScript: async ({ target, func, args = [] }) => {
      const r = await cr.send('Runtime.evaluate', { expression: `(${func})(...${JSON.stringify(args)})`, awaitPromise: true, returnByValue: true }, sid(target.tabId));
      return [{ result: r.result?.value }];
    } },
    debugger: {
      attach: async () => {}, onDetach: { addListener() {} }, onEvent: { addListener() {} },
      sendCommand: async ({ tabId }, method, params) => cr.send(method, params, sid(tabId)),
    },
    tabs: new Proxy({
      get: async (id) => ({ id, windowId: 1, status: 'complete', audible: false, url: 'file:///' }),
      update: async (id, p) => { if (p.active) { activated.push(id); await cr.send('Target.activateTarget', { targetId: tabs[id].targetId }); } return { id }; },
      query: async () => [],
    }, { get: (t, k) => t[k] || stub() }),
    windows: { update: async () => ({}) },
  };
  const chrome = stub();
  const ctx = workerContext({
    chrome: new Proxy({}, { get: (_, k) => real[k] || chrome[k] }),
    setInterval() {}, clearInterval() {}, clearTimeout, console,
    setTimeout: (f, ms, ...a) => { const h = setTimeout(f, ms, ...a); if (ms > 5000) h.unref(); return h; }, // the worker's long timers (screencast stop) must not hold the test open
    WebSocket: class { constructor() { this.readyState = 0; } send() {} close() {} },
  });
  return ctx;
}

test('a background tab axon opens plays media like a human-opened tab, without taking focus', { skip: !CHROME && 'no Chrome', timeout: 30000 }, async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'axon-media-'));
  fs.writeFileSync(path.join(dir, 'a.wav'), wav());
  // Like YouTube/Spotify: the player loads, then calls play(), here when the test says so.
  fs.writeFileSync(path.join(dir, 'p.html'), '<audio id=a loop src="a.wav"></audio><script>window.go = () => { a.play().catch((e) => window.err = e.name) }</script>');
  const cr = await startChrome(dir); lap('chrome');
  if (!cr) { t.skip('Chrome did not start'); return; }
  try {
    const tabs = {};
    for (const n of [1, 2]) {
      const { targetId } = await cr.send('Target.createTarget', { url: 'file:///' + path.join(dir, 'p.html').replace(/\\/g, '/'), background: true });
      const { sessionId } = await cr.send('Target.attachToTarget', { targetId, flatten: true });
      tabs[n] = { targetId, sessionId };
    }
    // A page that loads after it was primed has lost it.
    const loaded = async (n) => (await cr.send('Runtime.evaluate', { returnByValue: true, expression: 'document.readyState === "complete" && typeof a === "object"' }, tabs[n].sessionId)).result?.value;
    for (const n of [1, 2]) for (let i = 0; i < 100 && !(await loaded(n)); i++) await sleep(50);
    const activated = [];
    const sw = loadWorker(cr, tabs, activated);
    await sw.primeTab(1); // tab 2 stays as Chrome left it: the bug
    const state = async (n) => (await cr.send('Runtime.evaluate', { returnByValue: true, expression: '({paused:a.paused,t:a.currentTime,err:window.err||"",act:navigator.userActivation.hasBeenActive})' }, tabs[n].sessionId)).result.value;
    for (const n of [1, 2]) await cr.send('Runtime.evaluate', { expression: 'go()', userGesture: false }, tabs[n].sessionId);
    await sleep(300);
    const a1 = await state(1), b1 = await state(2); await sleep(500);
    let a2 = await state(1);
    for (let i = 0; i < 50 && a2.t <= 0.3; i++) { await sleep(100); a2 = await state(1); } // a busy machine starts playback late
    const b2 = await state(2);
    lap('measured');
    assert.ok(!(b2.t > b1.t), `unprimed tab should be stuck (the bug): ${JSON.stringify(b2)}`);
    assert.equal(a2.act, true, 'primed tab has user activation');
    assert.equal(a2.err, '', 'play() not refused');
    assert.ok(a2.t > a1.t && a2.t > 0.3, `primed tab media must advance: ${a1.t} -> ${a2.t}`);
    assert.deepEqual(activated, [], 'must not take focus');
  } finally { cr.close(); }
});
