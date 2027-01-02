// The worker's page commands against a real page: each one runs its own function
// inside the page, so only a real browser shows that nothing it needs was left out.
const test = require('node:test');
const assert = require('node:assert/strict');
const { workerOnPage, launchChromium } = require('./worker-context.cjs');

const FORM = `<!doctype html><title>Form</title><main>
<label>Name <input id="name"></label>
<label>City <select id="city"><option>Ankara</option><option>Izmir</option></select></label>
<input id="file" type="file" aria-label="Photo">
<div id="card" draggable="true" style="width:80px;height:30px">Card</div>
<div id="done" style="width:80px;height:60px">Done list</div></main>
<script>
  done.addEventListener('dragover', (e) => e.preventDefault());
  done.addEventListener('drop', (e) => { e.preventDefault(); done.dataset.dropped = 'yes'; });
  document.addEventListener('keydown', (e) => { window.lastKey = e.key; });
</script>`;

const JUDGE = `<!doctype html><title>Judge</title><main>
<div class="user">old question</div><div class="reply">old answer</div>
<div id="log"></div>
<div id="box" contenteditable="true" style="width:300px;height:40px"></div>
<input type="file" style="display:none"><button id="send" aria-label="Send">Send</button></main>
<script>
  send.addEventListener('click', () => {
    log.innerHTML += '<div class="user"></div><div class="reply">new answer</div>';
    log.querySelector('.user:last-of-type, .user').textContent = box.innerText;
    box.innerHTML = '';
  });
</script>`;

async function onPage(t, html, run) {
  const browser = await launchChromium();
  if (!browser) return t.skip('no Chromium');
  try {
    const page = await browser.newPage();
    await page.setContent(html);
    await run(page, workerOnPage(page, await page.context().newCDPSession(page)));
  } finally { await browser.close(); }
}

test('page commands fill, upload, drag, press keys and read a page', { timeout: 30000 }, (t) => onPage(t, FORM, async (page, worker) => {
  const snapshot = await worker.handleCommand('take_snapshot', {});
  assert.match(snapshot.text, /\[e\d+\][\s\S]*Name/);

  await worker.handleCommand('fill_form', { elements: [{ uid: '#name', value: 'Ada' }, { uid: '#city', value: 'Izmir' }] });
  assert.equal(await page.inputValue('#name'), 'Ada');
  assert.equal(await page.inputValue('#city'), 'Izmir');

  await worker.handleCommand('upload_file', { uid: '#file', fileName: 'a.txt', mime: 'text/plain', b64: 'aGk=' });
  assert.equal(await page.evaluate(() => document.getElementById('file').files[0].name), 'a.txt');

  await worker.handleCommand('drag', { from: 'text=Card', to: '#done' });
  assert.equal(await page.getAttribute('#done', 'data-dropped'), 'yes');

  await worker.handleCommand('press_key', { key: 'Escape' });
  assert.equal(await page.evaluate(() => window.lastKey), 'Escape');

  assert.match((await worker.handleCommand('wait_for', { text: ['Done list'] })).text, /Found/);
  assert.match((await worker.handleCommand('evaluate_script', { function: '() => 6 * 7' })).text, /42/);
}));

test('judge operations read the page, send a prompt and read the reply', { timeout: 30000 }, (t) => onPage(t, JUDGE, async (page, worker) => {
  const cfg = { composer: '#box', sendButton: '#send', assistantTurn: '.reply', userMarker: '.user' };
  const run = async (op, extra = {}) => (await worker.handleCommand('mentor_action', { tabId: 1, op, cfg, ...extra })).result;

  const status = await run('status');
  assert.equal(status.hasComposer, true);
  assert.equal(status.lastTurn, 'old answer');

  assert.equal((await run('inject', { text: 'a new question' })).ok, true);
  const reply = await run('poll', { text: 'a new question' });
  assert.equal(reply.last, 'new answer');
  assert.equal(reply.promptSeen, true);

  const gone = await run('poll', { cfg: { ...cfg, turnKey: 'closed-chat' } });
  assert.equal(gone.missing, true);
}));

test('an unknown command is refused by name', async (t) => onPage(t, FORM, async (_page, worker) => {
  await assert.rejects(worker.handleCommand('no_such_command'), /Unknown extension command: no_such_command/);
}));
