// Regression: media in a tab the agent opened in the background never really played.
// Chrome defers media in a tab that was never shown: play() stays pending, the player
// says "Pause" (paused=false) but currentTime stays 0. Runs the real service-worker code
// against real Chrome over plain CDP (Playwright fakes every page as visible).
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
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
  // CDP over a pipe (no port, no socket left behind). Autoplay is allowed, as on a site
  // the user plays media on often (YouTube): only the hidden-tab deferral is in the way.
  const proc = spawn(CHROME, ['--remote-debugging-pipe', `--user-data-dir=${path.join(dir, 'u')}`, '--no-first-run', '--no-default-browser-check', '--window-position=-2400,0', '--autoplay-policy=no-user-gesture-required', 'about:blank'], { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'] });
  const out = proc.stdio[3], inp = proc.stdio[4];
  let id = 0, buf = ''; const wait = {};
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
  const ctx = vm.createContext({
    chrome: new Proxy({}, { get: (_, k) => real[k] || chrome[k] }),
    importScripts() {}, setInterval() {}, clearInterval() {}, clearTimeout, console,
    setTimeout: (f, ms, ...a) => { const h = setTimeout(f, ms, ...a); if (ms > 5000) h.unref(); return h; }, // the worker's long timers (screencast stop) must not hold the test open
    WebSocket: class { constructor() { this.readyState = 0; } send() {} close() {} },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, '..', '..', 'chrome-extension', 'service-worker.js'), 'utf8'), ctx);
  return ctx;
}

test('media in a never-shown background tab really plays, verified, without stealing focus', { skip: !CHROME && 'no Chrome', timeout: 40000 }, async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'axon-media-'));
  fs.writeFileSync(path.join(dir, 'a.wav'), wav());
  fs.writeFileSync(path.join(dir, 'autoplay.html'), '<audio id=a loop src="a.wav"></audio><script>a.play()</script>' /* like YouTube: the player calls play() */);
  fs.writeFileSync(path.join(dir, 'player.html'), '<audio id=a loop src="a.wav"></audio>');
  fs.writeFileSync(path.join(dir, 'none.html'), '<h1>no media</h1>');
  const cr = await startChrome(dir); lap('chrome');
  if (!cr) { t.skip('Chrome did not start'); return; }
  try {
    const tabs = {};
    let n = 0;
    for (const f of ['autoplay', 'player', 'none']) {
      const { targetId } = await cr.send('Target.createTarget', { url: 'file:///' + path.join(dir, f + '.html').replace(/\\/g, '/'), background: true });
      const { sessionId } = await cr.send('Target.attachToTarget', { targetId, flatten: true });
      tabs[++n] = { targetId, sessionId, f };
    }
    const state = async (tabId) => (await cr.send('Runtime.evaluate', { returnByValue: true, expression: '({vis:document.visibilityState,paused:a.paused,t:a.currentTime})' }, tabs[tabId].sessionId)).result.value;
    await sleep(1200);
    // The bug: the page "plays" (paused=false) but time never moves in a hidden tab.
    const stuck = await state(1);
    assert.equal(stuck.vis, 'hidden'); assert.equal(stuck.paused, false); assert.equal(stuck.t, 0);

    lap('stuck'); const activated = [];
    const sw = loadWorker(cr, tabs, activated);
    // Auto path (after new_page/navigate/click): rescues media the page wants playing.
    const auto = await sw.withMedia({ text: 'Navigated' }, 1);
    assert.match(auto.text, /media: PLAYING \(verified: currentTime/);
    lap('auto'); const t1 = (await state(1)).t; await sleep(600); assert.ok((await state(1)).t !== t1, 'autoplay media is not advancing');

    // play_media starts a paused player in the background and verifies it.
    sw.resolveTargetTab = async () => ({ id: 2, windowId: 1 });
    const pm = await sw.handleCommand('play_media', {});
    assert.match(pm.text, /media: PLAYING \(verified/);
    lap('pm'); const p1 = (await state(2)).t; await sleep(600); assert.ok((await state(2)).t > p1, 'player is not advancing');
    assert.deepEqual(activated, [], 'should not need to steal focus');

    lap('pm-ok');
    // Never a false "playing": a page without media says NOT PLAYING.
    sw.resolveTargetTab = async () => ({ id: 3, windowId: 1 });
    const none = await sw.handleCommand('play_media', {});
    assert.match(none.text, /media: NOT PLAYING \(no audio\/video element/);
    assert.match(none.text, /Do not tell the user it is playing/);
  } finally { cr.close(); }
});
