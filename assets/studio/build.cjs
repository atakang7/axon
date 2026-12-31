// Draws the README images: node assets/studio/build.cjs [stills]
// Needs the extension's dev dependencies, Chrome, and ffmpeg for the moving hero.
const fs = require('node:fs'), os = require('node:os'), path = require('node:path');
const { execFileSync } = require('node:child_process');
const { pathToFileURL } = require('node:url');
const { chromium } = require('../../extension/node_modules/@playwright/test');
const harness = require('../../extension/test/harness.cjs');

const out = path.resolve(__dirname, '..');
const work = fs.mkdtempSync(path.join(os.tmpdir(), 'axon-studio-'));
const FRAMES = 72, FPS = 18;

// The real chat page, showing the story's session.
async function editorShot(browser) {
  const page = await browser.newPage({ viewport: { width: 520, height: 724 }, deviceScaleFactor: 2 });
  const tool = (id, name, args, more) => ({ id, kind: 'tool', name, args: JSON.stringify(args), status: 'done', ...more });
  const file = (name, added, removed) => ({ path: '/work/dune/' + name, name, relative: name, added, removed });
  const state = harness.fixture();
  Object.assign(state.meta, { cwd: '/work/dune', sessionTitle: 'Café page', model: 'deepseek-v3.2', provider: 'openrouter' });
  state.messages = [
    { id: 'u', role: 'user', content: 'Love it. Make it darker.' },
    { id: 'a', role: 'assistant', status: 'done', content: 'The page is darker now: espresso background, cream text, and the same orange sun.', events: [
      tool('1', 'read', { path: '/work/dune/styles.css' }, { reply: 1, result: 'x\n'.repeat(64) }),
      tool('2', 'write', { path: '/work/dune/styles.css', mode: 'edit', old: 'a', new: 'b' }, { reply: 2, result: 'ok', change: file('styles.css', 8, 8) }),
      tool('3', 'screenshot', { target: 'index.html' }, { reply: 3, result: '', images: [{ path: '/shots/desktop.png', name: 'desktop.png', key: 'd' }] }),
    ] }];
  await page.evaluate(() => { window.acquireVsCodeApi = () => ({ postMessage() {}, getState: () => ({}), setState() {} }); });
  await page.setContent(harness.html());
  const preview = 'data:image/png;base64,' + fs.readFileSync(path.join(work, 'cafe-dark.png'), 'base64');
  for (const message of [{ type: 'hydrate', state }, { type: 'image', key: 'd', preview }]) {
    await page.evaluate((m) => window.postMessage(m, '*'), message);
    await page.waitForTimeout(300);
  }
  await page.waitForFunction(() => { const i = document.querySelector('.shots img'); return i && i.naturalWidth > 0; });
  await page.waitForTimeout(500); // the picture fades in
  await page.screenshot({ path: path.join(work, 'ui.png') });
  await page.close();
}

(async () => {
  for (const name of fs.readdirSync(__dirname)) if (name.endsWith('.html')) fs.copyFileSync(path.join(__dirname, name), path.join(work, name));
  const browser = await chromium.launch({ channel: process.env.AXON_TEST_CHANNEL || 'chrome' });
  const open = async (name, width, height, scale) => {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: scale });
    await page.goto(pathToFileURL(path.join(work, name + '.html')).href);
    await page.evaluate(() => document.fonts.ready);
    return page;
  };
  try {
    const cafe = await open('cafe', 1200, 760, 1);
    await cafe.screenshot({ path: path.join(work, 'cafe-light.png') });
    await cafe.evaluate(() => document.documentElement.classList.add('dark'));
    await cafe.screenshot({ path: path.join(work, 'cafe-dark.png') });
    await editorShot(browser);
    for (const [name, height] of [['hero', 600], ['story', 720], ['editor', 720], ['ecosystem', 760]]) {
      const page = await open(name, 1280, height, 2);
      await page.screenshot({ path: path.join(out, name + '.png') });
      await page.close();
    }
    if (process.argv[2] === 'stills') return;
    const hero = await open('hero', 1280, 600, 1.25);
    for (let i = 0; i < FRAMES; i++) {
      await hero.evaluate((t) => window.draw(t), i / FRAMES);
      await hero.screenshot({ path: path.join(work, `f${String(i).padStart(3, '0')}.png`) });
    }
    execFileSync('ffmpeg', ['-y', '-loglevel', 'error', '-framerate', String(FPS), '-i', path.join(work, 'f%03d.png'),
      '-c:v', 'libwebp_anim', '-quality', '62', '-compression_level', '4', '-loop', '0', path.join(out, 'hero.webp')], { stdio: 'inherit' });
  } finally {
    await browser.close();
    fs.rmSync(work, { recursive: true, force: true });
  }
})();
