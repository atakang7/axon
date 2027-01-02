// Regression: the click tool on a press-handling widget (Spotify's Play button).
// Such widgets ignore a synthetic pointer/mouse sequence (no real pointer, detail=1)
// but act on a real click; and the player bar lives outside <main>, so the page-level
// diff alone reported "no visible change". Runs the real service-worker click code
// against headless Chromium: executeScript -> page.evaluate, chrome.debugger -> CDP.
const test = require('node:test');
const assert = require('node:assert/strict');
const { workerOnPage, launchChromium } = require('./worker-context.cjs');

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

test('click by ref activates a press-handling Play button and reports its new state', { timeout: 30000 }, async (t) => {
  const browser = await launchChromium();
  if (!browser) return t.skip('no Chromium');
  try {
    const page = await browser.newPage();
    await page.setContent(PAGE);
    await page.evaluate(() => document.getElementById('play').setAttribute('data-axon-uid', 'e20'));
    const cdp = await page.context().newCDPSession(page);

    const sw = workerOnPage(page, cdp);
    const out = await sw.handleCommand('click', { uid: 'e20' });
    assert.equal(await page.getAttribute('#play', 'aria-label'), 'Pause', 'the Play button did not react to the click');
    assert.equal(await page.evaluate(() => window.clicks), 1, 'clicked more than once');
    assert.doesNotMatch(out.text, /no visible change/);
    assert.match(out.text, /element now: "Pause"/);

    // Without the debugger (no trusted input), the element's own activation still works.
    const sw2 = workerOnPage(page, cdp, { cdpWorks: false });
    const out2 = await sw2.handleCommand('click', { uid: 'e20' });
    assert.equal(await page.getAttribute('#play', 'aria-label'), 'Play');
    assert.equal(await page.evaluate(() => window.clicks), 2);
    assert.match(out2.text, /element now: "Play"/);
  } finally { await browser.close(); }
});
