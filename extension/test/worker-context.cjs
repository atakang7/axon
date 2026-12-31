const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const WORKER = path.join(__dirname, '..', '..', 'chrome-extension');

// Runs the Chrome extension's service worker, with every script it imports, against fake globals.
function workerContext(globals) {
  const ctx = vm.createContext(globals);
  const run = (file) => vm.runInContext(fs.readFileSync(path.join(WORKER, file), 'utf8'), ctx, { filename: file });
  ctx.importScripts = (...files) => files.forEach(run);
  run('service-worker.js');
  return ctx;
}

// The worker driving one real page: executeScript -> page.evaluate, chrome.debugger -> CDP.
function workerOnPage(page, cdp, { cdpWorks = true } = {}) {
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
  const ctx = workerContext({
    chrome: new Proxy({}, { get: (_, k) => real[k] || chrome[k] }),
    setInterval() {}, clearInterval() {}, clearTimeout, console,
    setTimeout: (f, ms, ...a) => { const h = setTimeout(f, ms, ...a); if (ms > 5000) h.unref(); return h; }, // the worker's long timers (screencast stop) must not hold the test open
    WebSocket: class { constructor() { this.readyState = 0; } send() {} close() {} },
    URL, Date, Promise, JSON, Math,
  });
  ctx.assertOwnedTab = ctx.resolveTargetTab = async () => ({ id: 1, windowId: 1, url: page.url() });
  ctx.withAutoSnapshot = async (text) => ({ text });
  return ctx;
}

async function launchChromium() {
  let chromium;
  try { ({ chromium } = require('@playwright/test')); } catch { return null; }
  for (const options of [{}, { channel: 'chrome' }]) {
    try { return await chromium.launch(options); } catch { /* not installed */ }
  }
  return null;
}

module.exports = { workerContext, workerOnPage, launchChromium };
