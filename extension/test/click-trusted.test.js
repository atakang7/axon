// Regression: the click tool on a press-handling widget (Spotify's Play button).
// Such widgets ignore a synthetic pointer/mouse sequence (no real pointer, detail=1)
// but act on a real click; and the player bar lives outside <main>, so the page-level
// diff alone reported "no visible change". Runs the real service-worker click code
// against headless Chromium: executeScript -> page.evaluate, chrome.debugger -> CDP.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

let chromium;
try { ({ chromium } = require('@playwright/test')); } catch { /* not installed */ }

const PAGE = `<!doctype html><main><h1>Album</h1><p>Tracks</p></main>
<footer><button id="play" aria-label="Play" style="width:40px;height:40px"><span><svg width="20" height="20"><rect width="20" height="20"/></svg></span></button><span id="pos">0:30</span></footer>
<script>
  // react-aria style press: pointerdown captures the pointer; click acts only when it is
  // real (trusted) or a virtual click (element.click(), detail 0).
  const b = document.getElementById('play');
  b.addEventListener('pointerdown', (e) => { b.setPointerCapture(e.pointerId); });
  b.addEventListener('click', (e) => {
    if (!e.isTrusted && e.detail !== 0) return;
    b.setAttribute('aria-label', b.getAttribute('aria-label') === 'Play' ? 'Pause' : 'Play');
    window.clicks = (window.clicks || 0) + 1;
  });
</script>`;

function loadWorker(page, cdp, { cdpWorks = true } = {}) {
  const stub = () => new Proxy(function () {}, {
    get: (t, k) => (k === 'then' ? undefined : stub()),
    apply: () => Promise.resolve({}),
  });
  const chrome = stub();
  const real = {
    scripting: { executeScript: async ({ func, args = [] }) => [{ result: await page.evaluate(([src, a]) => (0, eval)('(' + src + ')')(...a), [func.toString(), args]) }] },
    debugger: {
      attach: async () => { if (!cdpWorks) throw new Error('debugger refused'); },
      sendCommand: async (_t, method, params) => { if (!cdpWorks) throw new Error('debugger refused'); return cdp.send(method, params); },
      onDetach: { addListener() {} }, onEvent: { addListener() {} },
    },
    tabs: new Proxy({ get: async (id) => ({ id, status: 'complete', windowId: 1, url: page.url() }), query: async () => [] }, { get: (t, k) => t[k] || stub() }),
  };
  const ctx = vm.createContext({
    chrome: new Proxy({}, { get: (_, k) => real[k] || chrome[k] }),
    importScripts() {}, setInterval() {}, clearInterval() {}, clearTimeout, console,
    setTimeout: (f, ms, ...a) => { const h = setTimeout(f, ms, ...a); if (ms > 5000) h.unref(); return h; }, // the worker's long timers (screencast stop) must not hold the test open
    WebSocket: class { constructor() { this.readyState = 0; } send() {} close() {} },
    URL, Date, Promise, JSON, Math,
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, '..', '..', 'chrome-extension', 'service-worker.js'), 'utf8'), ctx);
  ctx.resolveTargetTab = async () => ({ id: 1, windowId: 1, url: page.url() });
  ctx.withAutoSnapshot = async (text) => ({ text });
  return ctx;
}

test('click by ref activates a press-handling Play button and reports its new state', { skip: !chromium, timeout: 30000 }, async (t) => {
  let browser;
  try { browser = await chromium.launch(); } catch { try { browser = await chromium.launch({ channel: 'chrome' }); } catch (e) { t.skip('no Chromium: ' + e.message); return; } }
  try {
    const page = await browser.newPage();
    await page.setContent(PAGE);
    await page.evaluate(() => document.getElementById('play').setAttribute('data-cortex-uid', 'e20'));
    const cdp = await page.context().newCDPSession(page);

    const sw = loadWorker(page, cdp);
    const out = await sw.handleCommand('click', { uid: 'e20' });
    assert.equal(await page.getAttribute('#play', 'aria-label'), 'Pause', 'the Play button did not react to the click');
    assert.equal(await page.evaluate(() => window.clicks), 1, 'clicked more than once');
    assert.doesNotMatch(out.text, /no visible change/);
    assert.match(out.text, /element now: "Pause"/);

    // Without the debugger (no trusted input), the element's own activation still works.
    const sw2 = loadWorker(page, cdp, { cdpWorks: false });
    const out2 = await sw2.handleCommand('click', { uid: 'e20' });
    assert.equal(await page.getAttribute('#play', 'aria-label'), 'Play');
    assert.equal(await page.evaluate(() => window.clicks), 2);
    assert.match(out2.text, /element now: "Play"/);
  } finally { await browser.close(); }
});
