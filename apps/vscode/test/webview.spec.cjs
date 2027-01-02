const { test, expect } = require('@playwright/test');
const fs = require('node:fs');
const { html, fixture } = require('./harness.cjs');

async function mount(page, state = fixture(), saved = {}) {
  await page.evaluate(saved => {
    window.sent = []; window.saved = saved;
    window.acquireVsCodeApi = () => ({ postMessage: m => window.sent.push(m), getState: () => window.saved, setState: s => { window.saved = s; } });
  }, saved);
  await page.setContent(html());
  await emit(page, { type: 'hydrate', state });
}
async function emit(page, message) {
  await page.evaluate(m => window.postMessage(m, '*'), message);
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
}
const sent = (page, type) => page.evaluate(t => window.sent.filter(m => m.type === t), type);
const prompt = page => page.getByRole('textbox', { name: 'Message Axon' });
async function openControls(page, tab) {
  await page.getByRole('button', { name: 'Axon controls', exact: true }).click();
  if (tab) await page.getByRole('tab', { name: tab, exact: true }).click();
}
async function openMore(page) {
  await page.getByRole('button', { name: 'More tools', exact: true }).click();
}

test('past conversations open from the title, filter, and switch the session', async ({ page }) => {
  await mount(page);
  const title = page.getByRole('button', { name: 'Past conversations' });
  await title.click();
  const dialog = page.getByRole('dialog', { name: 'Past conversations' });
  await expect(dialog.locator('.chat-row')).toHaveCount(4);
  const search = page.getByRole('searchbox', { name: 'Search saved conversations' });
  await expect(search).toBeFocused();
  await search.fill('test');
  await emit(page, { type: 'meta', meta: fixture().meta, busy: false });
  await expect(search).toBeFocused(); await expect(search).toHaveValue('test');
  await expect(dialog.locator('.chat-row')).toHaveCount(1);
  await dialog.getByRole('button', { name: 'Fix a failing test' }).click();
  expect((await sent(page, 'selectSession'))[0].path).toBe('session-1');
  await expect(dialog).toBeHidden();
  await title.click(); await page.keyboard.press('Escape');
  await expect(title).toBeFocused();
});

test('the composer stays reachable at narrow widths and short heights', async ({ page }) => {
  await mount(page);
  for (const size of [{ width: 320, height: 640 }, { width: 474, height: 400 }, { width: 474, height: 940 }]) {
    await page.setViewportSize(size);
    await expect(prompt(page)).toBeVisible();
    const box = await page.locator('#composerWrap').boundingBox();
    expect(box.y + box.height).toBeLessThanOrEqual(size.height + 1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  }
  await page.screenshot({ path: 'test-results/welcome.png' });
});

test('send, IME composition, stop, streaming and the final response', async ({ page }) => {
  const state = fixture(); await mount(page, state);
  await prompt(page).fill('Explain this project');
  await prompt(page).dispatchEvent('keydown', { key: 'Enter', isComposing: true });
  expect((await sent(page, 'ask')).length).toBe(0);
  await prompt(page).press('Enter');
  expect((await sent(page, 'ask'))[0].prompt).toBe('Explain this project');
  await expect(prompt(page)).toHaveValue('');
  await emit(page, { type: 'message', message: { id: 'user-1', role: 'user', content: 'Explain this project' } });
  await emit(page, { type: 'message', message: { id: 'assistant-1', role: 'assistant', content: '', status: 'running', events: [] } });
  await emit(page, { type: 'meta', meta: { ...state.meta, status: 'Running read' }, busy: true });
  await expect(page.locator('.status-line')).toContainText('Reading…');
  await expect(page.locator('.status-line')).toContainText('esc to interrupt');
  await expect(prompt(page)).toHaveAttribute('placeholder', /Esc to stop/);
  await prompt(page).press('Escape');
  expect((await sent(page, 'cancel')).length).toBe(1);
  await page.getByRole('button', { name: 'Stop current turn' }).click();
  expect((await sent(page, 'cancel')).length).toBe(2);
  await emit(page, { type: 'assistantDelta', id: 'assistant-1', text: 'The project uses a small runtime.' });
  await expect(page.locator('.turn.assistant')).toContainText('small runtime');
  await expect(page.locator('.user-box')).toHaveText('Explain this project');
  await emit(page, { type: 'messageUpdate', message: { id: 'assistant-1', role: 'assistant', content: 'The project uses a small runtime.', status: 'done', events: [] } });
  await emit(page, { type: 'meta', meta: state.meta, busy: false });
  await expect(page.getByRole('button', { name: 'Send message' })).toBeVisible();
  await expect(page.locator('.status-line')).toBeHidden();
});

test('completed messages keep their DOM identity while a response streams', async ({ page }) => {
  const state = fixture();
  state.messages = [{ id: 'previous', role: 'assistant', content: 'Previous answer.', status: 'done', events: [] }, { id: 'current', role: 'assistant', content: 'New', status: 'running', events: [] }];
  await mount(page, state);
  await page.evaluate(() => { window.previousNode = document.querySelector('[data-message-id="previous"]'); });
  await emit(page, { type: 'assistantDelta', id: 'current', text: ' answer.' });
  expect(await page.evaluate(() => window.previousNode === document.querySelector('[data-message-id="previous"]'))).toBe(true);
});

test('a session restored while Activity is open returns to the conversation', async ({ page }) => {
  await mount(page);
  await openMore(page);
  await page.getByRole('button', { name: /^Activity/ }).click();
  await expect(page.locator('#activity')).toBeVisible();
  await emit(page, { type: 'sessionHistory', messages: [{ id: 'restored', role: 'assistant', content: 'Restored conversation', status: 'done', events: [] }] });
  await expect(page.locator('.turn.assistant')).toContainText('Restored conversation');
  await expect(prompt(page)).toBeVisible();
});

test('drafts survive reloads and the controls dialog keeps focus inside', async ({ page }) => {
  await mount(page, fixture(), { draft: 'Unsent draft' });
  await expect(prompt(page)).toHaveValue('Unsent draft');
  await prompt(page).fill('Changed draft');
  expect(await page.evaluate(() => window.saved.draft)).toBe('Changed draft');
  await page.getByRole('button', { name: 'Axon controls', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Axon controls' })).toBeVisible();
  for (let i = 0; i < 3; i++) await page.keyboard.press('Shift+Tab');
  expect(await page.locator('.panel').evaluate(e => e.contains(document.activeElement))).toBe(true);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Axon controls', exact: true })).toBeFocused();
});

test('runtime errors are visible and offer an actual reconnect action', async ({ page }) => {
  const state = fixture(); state.meta.error = 'Runtime could not start.'; await mount(page, state);
  await expect(page.getByRole('alert')).toContainText('Runtime could not start.');
  await page.getByRole('button', { name: 'Reconnect', exact: true }).click();
  expect((await sent(page, 'restart')).length).toBe(1);
});

test('markdown, tool rows and runtime events are readable and inspectable', async ({ page }) => {
  const state = fixture();
  state.messages = [{ id: 'code', role: 'assistant', content: 'Use this command:\n\n```sh\ngo test ./...\n```', status: 'done', reasoning: 'Look at the tests first.', events: [
    { id: 'run', kind: 'tool', name: 'exec', args: { command: 'go test ./...' }, result: 'exit_code: 0\nok', status: 'done' },
    { id: 'ex', kind: 'tool', name: 'explore', args: { question: 'who calls Refresh?' }, result: 'auth/token.go:5', status: 'done' },
    { id: 'cp', kind: 'tool', name: 'checkpoint', args: { keep: [{ id: 'm3' }], notes: [{ id: 'm4', note: 'x' }] }, result: 'Checkpoint applied', status: 'done' },
    { id: 'pr', kind: 'prune', name: 'Checkpoint', detail: '41000 to 12000 tokens', status: 'done' },
    { id: 'bad', kind: 'tool', name: 'read', args: { path: 'missing.go' }, result: 'no such file', status: 'error' }]}];
  state.events = [{ id: 'event', kind: 'future_kind', time: new Date().toISOString(), text: 'preserved event' }];
  await mount(page, state);
  await expect(page.locator('.text pre code')).toHaveText('go test ./...');
  await expect(page.getByRole('button', { name: 'Copy code block' })).toBeAttached();
  await expect(page.locator('.thinking .thinking-body')).toHaveText('Look at the tests first.');
  const steps = page.locator('.step');
  await expect(steps.nth(0).locator('.step-name')).toHaveText('Bash');
  await expect(steps.nth(0).locator('.step-arg')).toHaveText('go test ./...');
  await expect(steps.nth(1).locator('.step-name')).toHaveText('Explore');
  await expect(steps.nth(1).locator('.step-arg')).toHaveText('who calls Refresh?');
  await expect(steps.nth(2).locator('.step-arg')).toHaveText('keep 1, 1 note');
  await expect(page.locator('.note-row')).toContainText('Checkpoint · 41000 to 12000 tokens');
  await expect(page.locator('.step.error .step-name')).toHaveText('Read');
  await steps.nth(0).locator('summary').click();
  await expect(steps.nth(0).locator('.io').first()).toContainText('Command');
  await expect(steps.nth(0).locator('.io').last()).toContainText('ok');
  await openMore(page);
  await page.getByRole('button', { name: /^Activity/ }).click();
  await expect(page.getByText('future kind', { exact: true })).toBeVisible();
  await page.getByText('future kind', { exact: true }).click();
  await expect(page.locator('.event[open] pre')).toContainText('future_kind');
  await page.screenshot({ path: 'test-results/activity.png' });
});

test('copy reaches the host clipboard, and a refusal says so', async ({ page }) => {
  // A VS Code webview is a subframe: navigator.clipboard is refused there, so
  // copy has to go through the host, which answers copyToClipboard with
  // copyResult. A test that stubs the clipboard would never see that.
  const state = fixture();
  state.messages = [
    { id: 'u', role: 'user', content: 'copy this prompt' },
    { id: 'a', role: 'assistant', content: 'Use this:\n\n```sh\ngo test ./...\n```', status: 'done', events: [] }];
  await page.evaluate(() => {
    window.sent = []; window.hostClipboard = { text: null, fail: false };
    // The condition the bug was: a webview's own document is a subframe, so
    // the local clipboard is refused with NotAllowedError.
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: () => Promise.reject(new DOMException('Document is not focused.', 'NotAllowedError')) },
      configurable: true,
    });
    window.acquireVsCodeApi = () => ({
      postMessage: m => {
        window.sent.push(m);
        if (m.type !== 'copyToClipboard') return;
        if (window.hostClipboard.fail) window.postMessage({ type: 'copyResult', id: m.id, ok: false, error: 'host refused' }, '*');
        else { window.hostClipboard.text = m.text; window.postMessage({ type: 'copyResult', id: m.id, ok: true }, '*'); }
      },
      getState: () => ({}), setState: () => {} });
  });
  await page.setContent(html());
  await emit(page, { type: 'hydrate', state });

  await page.getByRole('button', { name: 'Copy response' }).click();
  await expect(page.getByRole('button', { name: 'Copy response' })).toHaveText('Copied');
  expect((await sent(page, 'copyToClipboard')).at(-1).text).toContain('go test ./...');

  await page.getByRole('button', { name: 'Copy prompt' }).click();
  await expect(page.getByRole('button', { name: 'Copy prompt' })).toHaveText('Copied');
  expect((await sent(page, 'copyToClipboard')).at(-1).text).toBe('copy this prompt');

  await page.getByRole('button', { name: 'Copy code block' }).click();
  await expect(page.getByRole('button', { name: 'Copy code block' })).toHaveText('Copied');
  expect((await sent(page, 'copyToClipboard')).at(-1).text).toBe('go test ./...');

  await page.evaluate(() => { window.hostClipboard.fail = true; });
  await page.getByRole('button', { name: 'Copy response' }).click();
  await expect(page.getByRole('button', { name: 'Copy response' })).toHaveText('Copy failed');
});

test('a local clipboard that throws or stalls still reaches the host', async ({ page }) => {
  // The frame-local route is only a cheap first try: a denied permission
  // throws before writeText ever returns a promise, and an unfocused document
  // can leave the promise pending forever. Neither may swallow the copy —
  // both must fall through to the host, which is the route that works.
  const state = fixture();
  state.messages = [{ id: 'a', role: 'assistant', content: 'hello world', status: 'done', events: [] }];
  await page.evaluate(() => {
    window.sent = []; window.hostClipboard = { text: null, mode: 'throw' };
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: () => {
        if (window.hostClipboard.mode === 'throw') throw new DOMException('Read permission denied.', 'NotAllowedError');
        return new Promise(() => {}); // never settles
      } },
      configurable: true,
    });
    window.acquireVsCodeApi = () => ({
      postMessage: m => {
        window.sent.push(m);
        if (m.type !== 'copyToClipboard') return;
        window.hostClipboard.text = m.text;
        window.postMessage({ type: 'copyResult', id: m.id, ok: true }, '*');
      },
      getState: () => ({}), setState: () => {} });
  });
  await page.setContent(html());
  await emit(page, { type: 'hydrate', state });

  await page.getByRole('button', { name: 'Copy response' }).click();
  await expect(page.getByRole('button', { name: 'Copy response' })).toHaveText('Copied');
  expect((await sent(page, 'copyToClipboard')).at(-1).text).toBe('hello world');

  // Let the label settle back before the second click, so "Copied" cannot be
  // left over from the first one and pass without a copy ever happening.
  await expect(page.getByRole('button', { name: 'Copy response' })).toHaveText('Copy');
  await page.evaluate(() => { window.hostClipboard.mode = 'stall'; window.hostClipboard.text = null; });
  await page.getByRole('button', { name: 'Copy response' }).click();
  await expect.poll(() => page.evaluate(() => window.hostClipboard.text)).toBe('hello world');
  await expect(page.getByRole('button', { name: 'Copy response' })).toHaveText('Copied');
});

test('edits show their size, open a diff and undo byte for byte', async ({ page }) => {
  const state = fixture();
  state.meta.edits = [{ Path: 'C:\\projects\\axon\\shop\\money.go' }];
  state.messages = [{ id: 'w', role: 'assistant', content: 'Fixed.', status: 'done', events: [
    { id: 'e1', kind: 'tool', name: 'write', args: { path: 'shop/money.go', mode: 'replace_string' }, result: 'ok', status: 'done',
      change: { path: 'C:\\projects\\axon\\shop\\money.go', name: 'money.go', relative: 'shop/money.go', added: 2, removed: 1, undoable: true } }]}];
  await mount(page, state);
  await expect(page.locator('.changes-title')).toHaveText('Edited 1 file');
  await expect(page.locator('.step .step-name')).toHaveText('Edit');
  await expect(page.locator('.step .step-meta')).toContainText('+2');
  await page.getByRole('button', { name: 'Open diff money.go' }).click();
  expect((await sent(page, 'openDiff'))[0].path).toContain('money.go');
  await page.locator('.step summary').click();
  await page.getByRole('button', { name: 'Undo money.go' }).click();
  expect((await sent(page, 'undo'))[0].path).toContain('money.go');
  await page.screenshot({ path: 'test-results/edits.png' });
});

test('slash commands are listed, navigable by keyboard and run on Enter', async ({ page }) => {
  await mount(page);
  await prompt(page).fill('/');
  const menu = page.getByRole('listbox', { name: 'Commands' });
  await expect(menu).toBeVisible();
  await prompt(page).fill('/ex');
  await expect(menu.getByRole('option')).toHaveCount(1);
  await expect(menu.getByRole('option')).toContainText('/explorer');
  await prompt(page).press('Enter');
  expect((await sent(page, 'ask'))[0].prompt).toBe('/explorer');
  await prompt(page).fill('/c');
  await expect(menu.getByRole('option')).toHaveCount(2);
  await prompt(page).press('ArrowDown');
  await expect(menu.getByRole('option').nth(1)).toHaveAttribute('aria-selected', 'true');
  await prompt(page).press('ArrowUp');
  await prompt(page).press('Tab');
  await expect(prompt(page)).toHaveValue('/cd ');
  await expect(menu).toBeHidden();
});

test('conversation, activity and controls have no serious accessibility violations', async ({ page }) => {
  const state = fixture();
  state.messages = [{ id: 'u', role: 'user', content: 'Fix it' }, { id: 'a', role: 'assistant', content: 'Done **now**.', status: 'done', events: [{ id: 't', kind: 'tool', name: 'read', args: { path: 'a.go' }, result: 'x', status: 'done' }] }];
  state.meta.goal = { goal: 'm1', intent: 'fix it', criteria: [{ id: 'K1', text: 'tests pass', state: 'open' }] };
  await mount(page, state);
  await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8'));
  const audit = () => page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } })).then(r => r.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) })));
  expect(await audit()).toEqual([]);
  await openMore(page);
  await page.getByRole('button', { name: /^Activity/ }).click();
  expect(await audit()).toEqual([]);
  await page.keyboard.press('Alt+1');
  for (const tab of ['Model', 'Context', 'Session', 'Workspace', 'Help']) {
    if (tab === 'Model') await openControls(page); else await page.getByRole('tab', { name: tab, exact: true }).click();
    expect(await audit()).toEqual([]);
  }
});

test('the goal bar shows each criterion and its proof state', async ({ page }) => {
  const state = fixture();
  state.meta.goal = { goal: 'm1', intent: 'send the apk to the phone', criteria: [{ id: 'K1', text: 'phone apk has the local size', state: 'met', evidence: 'm9', oracle: 'ssh phone stat' }, { id: 'K2', text: 'apk installs', state: 'failed', evidence: 'm12' }] };
  await mount(page, state);
  await expect(page.getByText('Goal: send the apk to the phone')).toBeVisible();
  await expect(page.getByLabel('K1 met: phone apk has the local size')).toHaveText('K1 ✓');
  await expect(page.getByLabel('K2 failed: apk installs')).toHaveText('K2 ✗');
  await mount(page, fixture());
  await expect(page.locator('#goal')).toBeHidden();
});

test('the plan shows progress and the current step', async ({ page }) => {
  const state = fixture();
  state.meta.task = { goal: 'fix totals', current_step: 1, steps: [{ description: 'find the bug', done: true }, { description: 'fix ApplyDiscount' }, { description: 'run tests' }] };
  await mount(page, state);
  await expect(page.locator('.plan summary')).toHaveText('☰ Plan · 1/3 · fix totals');
  await page.locator('.plan summary').click();
  await expect(page.locator('.plan-step.current')).toHaveText('› fix ApplyDiscount');
});

test('models: favorites, search, and providers with the remembered choice', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, { provider: 'openrouter', model: 'z-ai/glm-5.2', providers: { openrouter: ['z-ai/glm-5.2'], anthropic: ['claude-sonnet'] }, favorites: ['z-ai/glm-5.2'], route: 'baidu/fp8', routeChosen: true, openrouter: true });
  await mount(page, state);
  await page.getByRole('button', { name: 'Model', exact: true }).click();
  await expect(page.getByRole('tab', { name: 'Model', exact: true })).toHaveAttribute('aria-selected', 'true');
  expect((await sent(page, 'modelsSearch')).length).toBeGreaterThan(0);
  await expect(page.getByRole('combobox', { name: 'Model provider' })).toHaveValue('openrouter');
  await emit(page, { type: 'modelResults', data: { provider: 'openrouter', favorites: [{ id: 'z-ai/glm-5.2', name: 'Z.ai: GLM 5.2', prompt: 3.4e-8, completion: 7e-6 }], models: [{ id: 'qwen/qwen3-coder', name: 'Qwen3 Coder', prompt: 2e-7, completion: 8e-7 }] } });
  await emit(page, { type: 'endpointResults', data: { model: 'z-ai/glm-5.2', profile: { input: 30000, output: 1500, hit_rate: 0.6 }, endpoints: [
    { tag: 'wafer/us', prompt: 3.4e-8, completion: 7e-6, cache_read: 3.3e-8, cost_per_request: 0.0115, eligible: true, uptime: 100 },
    { tag: 'baidu/fp8', prompt: 1.9e-7, completion: 5.9e-7, cache_read: 3.5e-8, cost_per_request: 0.0038, eligible: true, uptime: 100 },
    { tag: 'tiny', prompt: 1e-8, completion: 1e-8, cache_read: 0, cost_per_request: 0.0001, eligible: false, uptime: -1 }] } });
  await expect(page.getByRole('button', { name: 'Remove from favorites: z-ai/glm-5.2' })).toBeVisible();
  await page.getByRole('button', { name: 'Use openrouter/qwen/qwen3-coder' }).click();
  expect((await sent(page, 'selectModel')).some(m => m.provider === 'openrouter' && m.model === 'qwen/qwen3-coder')).toBe(true);
  const search = page.getByRole('searchbox', { name: 'Search OpenRouter models' });
  await search.fill('qwen');
  await expect.poll(() => page.evaluate(() => window.sent.filter(m => m.type === 'modelsSearch').pop()?.query)).toBe('qwen');
  await page.screenshot({ path: 'test-results/models.png' });
  // OpenRouter routes live in the Inference tab: the remembered provider is pressed, and nothing offers to pick one for you.
  await page.getByRole('tab', { name: 'Inference', exact: true }).click();
  await expect(page.getByRole('button', { name: /^baidu\/fp8 / })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: /^Auto:/ })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^tiny / })).toBeDisabled();
  await page.getByRole('button', { name: /^wafer\/us / }).click();
  expect((await sent(page, 'selectRoute')).some(m => m.route === 'wafer/us')).toBe(true);
});

test('model provider is distinct from an OpenRouter route', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, { provider: 'openrouter', model: 'z-ai/glm-5.2', providers: { openrouter: ['z-ai/glm-5.2'], anthropic: ['claude-sonnet'] }, openrouter: true });
  await mount(page, state);
  await page.getByRole('button', { name: 'Model', exact: true }).click();
  const searches = (await sent(page, 'modelsSearch')).length;
  await page.getByRole('combobox', { name: 'Model provider' }).selectOption('anthropic');
  expect((await sent(page, 'modelsSearch')).length).toBe(searches);
  await page.getByRole('button', { name: 'Use anthropic/claude-sonnet' }).click();
  expect((await sent(page, 'selectModel')).at(-1)).toMatchObject({ provider: 'anthropic', model: 'claude-sonnet' });
  await expect(page.getByText('OpenRouter route', { exact: true })).toHaveCount(0);
});

test('plug-advertised model buttons render in Inference and Inspector without hardcoding', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, {
    provider: 'madeup',
    model: 'm1',
    modelControls: [
      { key: 'magic_turbo', kind: 'bool', label: 'Magic turbo', help: 'toggle magic', quick: true },
      { key: 'magic_tier', kind: 'choice', label: 'Magic tier', choices: [{ value: '', label: 'Auto' }, { value: 'ultra', label: 'Ultra' }] },
    ],
    modelOptions: {},
  });
  await mount(page, state);
  await openControls(page, 'Inference');
  const toggleBtn = page.getByRole('button', { name: 'Magic turbo: OFF' });
  await expect(toggleBtn).toBeVisible();
  await toggleBtn.click();
  expect((await sent(page, 'setModelOpts')).at(-1)).toMatchObject({ options: { magic_turbo: true } });
  await expect(page.getByRole('button', { name: 'Magic turbo: ON' })).toBeVisible();
  await page.getByRole('group', { name: 'Magic tier' }).getByRole('button', { name: 'Ultra' }).click();
  expect((await sent(page, 'setModelOpts')).at(-1)).toMatchObject({ options: { magic_tier: 'ultra' } });
});

test('context controls: checkpoint model, explorer, size and live numbers', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, { provider: 'openrouter', model: 'paid/main', pruner: '', explorer: '', pruneMode: 'moderate', checkpointTokens: 32000, checkpoints: 2,
    usage: { prompt: 90000, completion: 3000, cached: 45000, cost: 0.0123, explorer: 4100, lastPrompt: 28000 }, providers: { openrouter: ['paid/main', 'cheap/one'] } });
  await mount(page, state);
  await openControls(page, 'Context');
  await expect(page.getByRole('tab', { name: 'Context', exact: true })).toHaveAttribute('aria-selected', 'true');
  for (const text of ['28K', '32K', '50%', '4.1K', '$0.01']) await expect(page.locator('.stats')).toContainText(text);
  const pruner = page.getByRole('combobox', { name: 'Checkpoint model' });
  await expect(pruner.locator('option:checked')).toHaveText('Main model (default)');
  const explorer = page.getByRole('combobox', { name: 'Explorer (read-only)' });
  await expect(explorer.locator('option:checked')).toHaveText('Off');
  await explorer.selectOption({ label: 'cheap/one' });
  expect((await sent(page, 'selectExplorer'))[0]).toMatchObject({ provider: 'openrouter', model: 'cheap/one' });
  await expect(page.getByRole('button', { name: 'Balanced · 32K', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('button', { name: 'Aggressive · 20K', exact: true }).click();
  expect((await sent(page, 'setPruneMode'))[0].mode).toBe('extreme');
  await page.screenshot({ path: 'test-results/context.png' });
});

test('the free filter asks for free models and the explorer can use any of them', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, { provider: 'openrouter', model: 'z-ai/glm-5.2', favorites: [], openrouter: false, providers: { openrouter: ['z-ai/glm-5.2'] } });
  await mount(page, state);
  await openControls(page);
  const free = { free: [{ id: 'nvidia/nemotron-3.5-super-vl:free', name: 'Nemotron' }, { id: 'dots-studio/dots-3-note-preview:free', name: 'Dots' }] };
  await emit(page, { type: 'modelResults', data: { models: [{ id: 'a/x', name: 'A X', prompt: 1e-6, completion: 2e-6 }], ...free } });
  await page.getByRole('button', { name: 'Free', exact: true }).click();
  await expect.poll(() => page.evaluate(() => window.sent.filter(m => m.type === 'modelsSearch').pop()?.filter)).toBe('free');
  await emit(page, { type: 'modelResults', data: { models: [{ id: 'z/coder:free', name: 'Z Coder (free)', prompt: 0, completion: 0 }], ...free } });
  await expect(page.getByRole('button', { name: 'Use openrouter/z/coder:free' })).toBeVisible();
  await expect(page.getByText('z/coder:free · in free · out free/M')).toBeVisible();
  await page.getByRole('tab', { name: 'Context', exact: true }).click();
  await expect(page.getByRole('combobox', { name: 'Explorer (read-only)' }).locator('option', { hasText: 'dots-studio/dots-3-note-preview:free' })).toHaveCount(1);
});

test('session and workspace controls reach the runtime', async ({ page }) => {
  const state = fixture(); state.meta.edits = [{ Path: 'C:\\projects\\axon\\a.go' }];
  await mount(page, state);
  await openControls(page, 'Session');
  for (const [label, type] of [['Open session JSON', 'openSession'], ['Open trace', 'openTrace'], ['Open event log', 'openEventLog'], ['Undo last edit', 'undo']]) {
    await page.getByRole('button', { name: label, exact: true }).click();
    expect((await sent(page, type)).length).toBe(1);
  }
  await page.getByRole('tab', { name: 'Workspace', exact: true }).click();
  await page.getByRole('textbox', { name: 'Working directory path' }).fill('C:\\other');
  await page.getByRole('button', { name: 'Apply', exact: true }).click();
  expect((await sent(page, 'changeCwd'))[0].path).toBe('C:\\other');
  for (const [label, type] of [['Open configuration', 'openConfig'], ['Open Axon TUI', 'openTerminal'], ['Stop runtime', 'stopRuntime']]) {
    await page.getByRole('button', { name: label, exact: true }).click();
    expect((await sent(page, type)).length).toBe(1);
  }
  await emit(page, { type: 'showControls', section: 'pruner' });
  await expect(page.getByRole('tab', { name: 'Context', exact: true })).toHaveAttribute('aria-selected', 'true');
  await emit(page, { type: 'showChats' });
  await expect(page.getByRole('dialog', { name: 'Past conversations' })).toBeVisible();
});

test('new chat clears the composer and asks the runtime once', async ({ page }) => {
  await mount(page);
  await prompt(page).fill('half written');
  await page.getByRole('button', { name: 'New chat', exact: true }).click();
  await expect(prompt(page)).toHaveValue('');
  expect((await sent(page, 'newChat')).length).toBe(1);
});

test('dictation partials replace each other and a second dictation starts clean', async ({ page }) => {
  await mount(page);
  await prompt(page).fill('Fix');
  await prompt(page).evaluate(el => { el.selectionStart = el.selectionEnd = el.value.length; });
  await emit(page, { type: 'dictationState', recording: true, disabled: false, host: true });
  for (const text of ['the', 'the login', 'the login bug']) await emit(page, { type: 'dictationPartial', text });
  await expect(prompt(page)).toHaveValue('Fix the login bug');
  await emit(page, { type: 'dictationState', recording: false, disabled: false });
  await emit(page, { type: 'dictationFinal', text: 'the login bug.' });
  await expect(prompt(page)).toHaveValue('Fix the login bug.');
  await page.getByRole('button', { name: 'Dictate' }).click();
  expect((await sent(page, 'dictationStart')).length).toBe(1);
  await emit(page, { type: 'dictationState', recording: true, disabled: false, host: true });
  await emit(page, { type: 'dictationPartial', text: 'now' }); await emit(page, { type: 'dictationFinal', text: 'now.' });
  await expect(prompt(page)).toHaveValue('Fix the login bug. now.');
});

test('router models show variable pricing, not free', async ({ page }) => {
  const state = fixture();
  Object.assign(state.meta, { provider: 'openrouter', model: 'z-ai/glm-5.2', favorites: [], openrouter: false, providers: { openrouter: ['z-ai/glm-5.2'] } });
  await mount(page, state);
  await openControls(page);
  await emit(page, { type: 'modelResults', data: { models: [{ id: 'openrouter/auto', name: 'Auto Router', prompt: 0, completion: 0, variable: true }], free: [] } });
  await expect(page.getByText('openrouter/auto · variable pricing: bills the model it routes to')).toBeVisible();
});

test('a full conversation renders like the reference layout', async ({ page }) => {
  const state = fixture();
  state.meta.goal = { goal: 'm1', intent: 'coupon totals are right', criteria: [{ id: 'K1', text: 'go test passes', state: 'met', evidence: 'm9' }] };
  state.meta.usage = { prompt: 41000, completion: 2200, cost: 0.004, lastPrompt: 12000 }; state.meta.checkpointTokens = 32000;
  state.messages = [
    { id: 'u1', role: 'user', content: 'Kuponlu sepet toplamı yanlış çıkıyor; go test kırmızı. Düzelt.' },
    { id: 'a1', role: 'assistant', status: 'done', reasoning: 'Coupon is applied in Cart.Total.', content: 'The bug was in `ApplyDiscount`: it returned the discount instead of the discounted price.\n\n- `shop/money.go:11` now returns `price - price*pct/100`\n- `go test ./...` passes', events: [
      { id: 't1', kind: 'tool', name: 'explore', args: { question: 'where is the coupon applied?' }, result: 'shop/cart.go:30', status: 'done' },
      { id: 't2', kind: 'tool', name: 'read', args: { files: [{ path: 'shop/money.go' }, { path: 'shop/cart.go' }] }, result: '...', status: 'done' },
      { id: 't3', kind: 'tool', name: 'write', args: { path: 'shop/money.go', mode: 'replace_string' }, result: 'ok', status: 'done', change: { path: 'C:\\p\\shop\\money.go', name: 'money.go', relative: 'shop/money.go', added: 1, removed: 1, undoable: true } },
      { id: 't4', kind: 'tool', name: 'exec', args: { command: 'go test ./...' }, result: 'exit_code: 0\nok example.com/shop', status: 'done' },
      { id: 'p1', kind: 'prune', name: 'Checkpoint', detail: '41000 to 12000 tokens', status: 'done' }] }];
  await mount(page, state);
  await expect(page.locator('.turn')).toHaveCount(2);
  await page.screenshot({ path: 'test-results/conversation.png', fullPage: true });
});

const contextData = () => ({
  tokens: 11676, tools: 6890, trigger: 20000, limit: 70000,
  checkpoints: [{ at: 'm31', forced: true, before: 21000, after: 11600, kept: ['m12'], trimmed: ['m14'], dropped: ['m16', 'm18'] }],
  blocks: [
    { role: 'system', state: 'system', tokens: 900, text: 'You are axon, a coding agent.' },
    { id: 'm1', role: 'user', state: 'folded', tokens: 15, text: 'Explain the project' },
    { role: 'assistant', state: 'folded', tokens: 60, text: 'It is a small shop module.' },
    { role: 'user', state: 'history', tokens: 40, text: '[runtime note: work done on the requests above, folded; recall an id for the original]\n#m1 #m2..#m9: read 4 file(s)' },
    { id: 'm10', role: 'user', state: 'full', tokens: 20, text: 'Fix the coupon total' },
    { id: 'm12', role: 'tool', tool: 'read', state: 'full', tokens: 1200, text: '[#m12]\n1\tpackage shop' },
    { id: 'm14', role: 'tool', tool: 'read', state: 'trimmed', tokens: 300, text: '[#m14 trimmed: 5 of 200 lines kept; recall m14 for the rest]\n40\tfunc Total()' },
    { role: 'system', state: 'state', tokens: 120, text: '[goal] fix the coupon total\n\n[out of context; recall an id to read it again]\n#m16 exec go test ./... → exit 0 — all packages pass\n#m20 search coupon in . — older copy of #m24' }],
  outside: [
    { id: 'm16', role: 'tool', tool: 'exec', state: 'dropped', note: '#m16 exec go test ./... → exit 0 — all packages pass', reason: 'checkpoint', tokens: 900, text: 'exit_code: 0\nok shop' },
    { id: 'm20', role: 'tool', tool: 'search', state: 'stale', note: '#m20 search coupon in . — older copy of #m24', tokens: 30, text: 'cart.go:3:coupon' }],
});

test('the context view shows the next request block by block and why', async ({ page }) => {
  await mount(page);
  await openMore(page);
  await page.getByRole('button', { name: 'Context', exact: true }).click();
  expect((await sent(page, 'loadContext')).length).toBe(1);
  await expect(page.locator('#contextView')).toBeVisible();
  await expect(prompt(page)).toBeHidden();
  await emit(page, { type: 'contextResults', data: contextData(), busy: false });
  await expect(page.locator('.ctx-title')).toHaveText('Next request ~11.7K tokens');
  await expect(page.locator('.ctx-legend')).toContainText('Tool definitions 6.9K');
  await expect(page.locator('.ctx-legend')).toContainText('History 1');
  await expect(page.locator('.ctx-legend')).toContainText('Folded 2');
  await expect(page.getByText('Checkpoint at 20K · hard limit 70K · 8 blocks')).toBeVisible();
  await page.getByText('Checkpoints · 1').click();
  await expect(page.locator('.ctx-cp')).toContainText('#1 forced · 21K → 11.6K · at m31');
  await expect(page.locator('.ctx-cp')).toContainText('dropped m16, m18');
  await page.getByText('Out of context · 2 · 930 saved').click();
  const dropped = page.locator('.ctx-block').filter({ hasText: 'all packages pass' }).last();
  await dropped.locator('summary').click();
  await expect(dropped).toContainText('Taken out by checkpoint');
  await expect(dropped.locator('pre')).toHaveText('exit_code: 0\nok shop');
  await page.getByRole('button', { name: 'Trimmed', exact: true }).click();
  await expect(page.locator('.ctx-list .ctx-block')).toHaveCount(1);
  await page.getByRole('button', { name: 'All', exact: true }).click();
  await page.getByRole('searchbox', { name: 'Search context blocks' }).fill('coupon');
  await expect(page.locator('.ctx-list .ctx-block')).toHaveCount(2);
  await page.screenshot({ path: 'test-results/context-view.png' });
  await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8'));
  const result = await page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } }));
  expect(result.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) }))).toEqual([]);
});

test('the context view waits for the turn and refreshes when it ends', async ({ page }) => {
  const state = fixture(); await mount(page, state);
  await emit(page, { type: 'meta', meta: state.meta, busy: true });
  await page.keyboard.press('Alt+3');
  await emit(page, { type: 'contextResults', data: null, busy: true });
  await expect(page.getByText('The context is shown between turns; it refreshes when this turn ends.')).toBeVisible();
  const before = (await sent(page, 'loadContext')).length;
  await emit(page, { type: 'meta', meta: state.meta, busy: false });
  expect((await sent(page, 'loadContext')).length).toBe(before + 1);
  await emit(page, { type: 'contextResults', data: contextData(), busy: false });
  await expect(page.locator('.ctx-list .ctx-block')).toHaveCount(8);
  await page.keyboard.press('Alt+1');
  await expect(prompt(page)).toBeVisible();
});

test('an explore row shows the explorer working, then a count that opens to every step', async ({ page }) => {
  const state = fixture();
  state.messages = [{ id: 'u1', role: 'user', content: 'understand the code and come back' },
    { id: 'a1', role: 'assistant', content: '', events: [], status: 'running' }];
  await mount(page, state);
  const steps = ['free/a is exploring', 'Read README.md', 'Search "MainActivity" in app', 'Read app/build.gradle.kts', 'Read app/src/main/AndroidManifest.xml'];
  const explore = (status, n) => ({ id: 'a1', role: 'assistant', content: status === 'done' ? 'It is an Android app.' : '', status: status === 'done' ? 'done' : 'running',
    events: [{ id: 'scout-1', kind: 'tool', name: 'explore', args: '{"question":"q"}', status, result: status === 'done' ? '7 facts' : '', steps: steps.slice(0, n) }] });
  await emit(page, { type: 'messageUpdate', message: explore('running', 5) });
  const live = page.locator('.substeps');
  await expect(live.locator('.substep:not(.more)')).toHaveText(['Search "MainActivity" in app', 'Read app/build.gradle.kts', 'Read app/src/main/AndroidManifest.xml']);
  await expect(live.getByText('+2 earlier')).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Message Axon' })).toBeVisible();
  await emit(page, { type: 'messageUpdate', message: explore('done', 5) });
  await expect(page.getByText('It is an Android app.')).toBeVisible();
  await page.getByRole('button', { name: 'Show the 5 steps' }).click();
  await expect(page.getByRole('list', { name: 'Steps' }).locator('li')).toHaveCount(5);
  await expect(page.locator('.substeps')).toBeHidden();
  await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8'));
  const result = await page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } }));
  expect(result.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) }))).toEqual([]);
});

test('switching chats drops the old thread, open rows and context snapshot', async ({ page }) => {
  // Block ids (m1, m2...) repeat in every chat; nothing keyed by them may carry over.
  const chat = (answer) => [{ id: 'm1', role: 'user', content: 'q' },
    { id: 'm2', role: 'assistant', content: answer, status: 'done', events: [{ id: 't1', kind: 'tool', name: 'read', args: '{"path":"a.go"}', status: 'done', result: 'x' }] }];
  const state = fixture(); state.messages = chat('old answer'); await mount(page, state);
  await page.locator('details.step > summary').first().click();
  await expect(page.locator('details.step[open]')).toHaveCount(1);
  await emit(page, { type: 'sessionHistory', messages: chat('new answer') });
  await expect(page.getByText('new answer')).toBeVisible();
  await expect(page.getByText('old answer')).toHaveCount(0);
  await expect(page.locator('details.step[open]')).toHaveCount(0);
  await emit(page, { type: 'sessionHistory', messages: [] });
  await expect(page.locator('article.turn')).toHaveCount(0);
});

test('thinking effort dropdown reflects meta.reasoningEffort and posts setReasoningEffort', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 700 });
  const s = fixture();
  s.meta.reasoningEffort = 'low';
  await mount(page, s);
  await openMore(page);
  await page.getByRole('button', { name: 'Toggle inspector', exact: true }).click();
  const sel = page.getByRole('combobox', { name: 'Inspector: thinking effort' });
  await expect(sel).toHaveValue('low');
  await sel.selectOption('high');
  expect((await sent(page, 'setReasoningEffort'))[0].effort).toBe('high');
  s.meta.reasoningEffort = 'high';
  await emit(page, { type: 'hydrate', state: s });
  await expect(sel).toHaveValue('high');
});

test('attachments adapt to model vision capability, block unsupported images, or convert to file paths', async ({ page }) => {
  const pixel = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';
  const state = fixture();
  state.meta.vision = true;
  state.meta.model = 'anthropic/claude-sonnet-4.5';
  await mount(page, state);

  // Vision model: attaching an image + file enables Send even without text and sends both natively.
  await emit(page, { type: 'attachmentsAdded', items: [
    { path: 'C:\\p\\ui.png', name: 'ui.png', kind: 'image', isImageFile: true, size: 128, preview: pixel },
    { path: 'C:\\p\\notes.md', name: 'notes.md', kind: 'file', size: 64, preview: '' },
  ] });
  await expect(page.locator('.attach-chip')).toHaveCount(2);
  await expect(page.getByRole('button', { name: 'Send message' })).toBeEnabled();

  // Switching to a text-only model blocks raw image sending and offers conversion to file path.
  state.meta.vision = false;
  state.meta.model = 'deepseek/deepseek-v3';
  await emit(page, { type: 'meta', meta: state.meta, busy: false });
  await expect(page.locator('#attachWarn')).toContainText('does not support image input');
  await expect(page.getByRole('button', { name: 'Send message' })).toBeDisabled();

  // Accessibility check while attachment tray and capability warning are visible.
  await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8'));
  const a11y = await page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } }));
  expect(a11y.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) }))).toEqual([]);

  // Converting image to file path unblocks Send on text-only model and sends both in files[].
  await page.getByRole('button', { name: 'Send as file path' }).click();
  await expect(page.locator('#attachWarn')).toBeHidden();
  await page.getByRole('button', { name: 'Send message' }).click();
  expect((await sent(page, 'ask'))[0]).toMatchObject({
    prompt: '',
    images: [],
    files: ['C:\\p\\ui.png', 'C:\\p\\notes.md'],
  });
});

test('isolated Chrome browser toggle and browser tool steps render cleanly', async ({ page }) => {
  const state = fixture();
  state.meta.browser = true;
  state.meta.browserAvailable = true;
  state.messages = [
    { id: 'u1', role: 'user', content: 'Open example.com and click Sign in' },
    { id: 'a1', role: 'assistant', status: 'done', content: 'Clicked Sign in.', events: [
      { id: 'b1', kind: 'tool', name: 'new_page', args: { url: 'https://example.com' }, result: 'opened', status: 'done' },
      { id: 'b2', kind: 'tool', name: 'click', args: { uid: 'btn-login' }, result: 'clicked', status: 'done' },
    ] },
  ];
  await mount(page, state);
  await openMore(page);
  await expect(page.getByRole('button', { name: 'Isolated Chrome browser' })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.step-name').nth(0)).toHaveText('Open tab');
  await expect(page.locator('.step-arg').nth(0)).toHaveText('https://example.com');
  await expect(page.locator('.step-name').nth(1)).toHaveText('Click');
  await expect(page.locator('.step-arg').nth(1)).toHaveText('element btn-login');
  await page.getByRole('button', { name: 'Isolated Chrome browser' }).click();
  expect((await sent(page, 'setBrowser'))[0]).toMatchObject({ on: false });
});

test('direction checkpoints, comparison steering, and Ideal Maximizer controls pass WCAG AA', async ({ page }) => {
  await page.setViewportSize({ width: 680, height: 820 });
  const state = fixture();
  Object.assign(state.meta, {
    mentor: true,
    mentorSite: 'claude',
    maximizer: true,
    mentorAvailable: true,
    direction: {
      intent: 'Ship dual-browser Frontier harness with 3-judge sign-off',
      lane: 'maximizer',
      confidence: 95,
      reviewerTier: '3-Judge Maximizer',
      checkpoints: [
        { id: 'm1', title: 'Isolate Mentor Chrome', status: 'done', note: 'Port 9333 ready' },
        { id: 'm2', title: 'Enforce complexity gate', status: 'active', note: 'Checking 3+ files' },
        { id: 'm3', title: 'Verify with 3 judges', status: 'pending' },
      ],
      comparison: {
        question: 'Choose reviewer transport:',
        options: [
          { label: 'Persistent Web Bridge', summary: '$0 marginal cost across ChatGPT, Claude & Gemini Web', recommended: true },
          { label: 'Metered API Council', summary: 'Higher per-turn token spend', recommended: false },
        ],
      },
    },
  });
  state.messages = [
    { id: 'u1', role: 'user', content: 'Build the Frontier Mentor harness' },
    { id: 'a1', role: 'assistant', status: 'done', content: 'Aligned on North Star.', events: [
      { id: 'mc1', kind: 'tool', name: 'council', args: { prompt: 'Give me one brilliant sentence on reviewer transport.' }, result: '3/3 brothers aligned', status: 'done' },
      { id: 'dc1', kind: 'tool', name: 'direction_checkpoint', args: { intent: 'Ship dual-browser Frontier harness with 3-judge sign-off' }, result: '{"recorded":true}', status: 'done' },
    ] },
  ];
  await mount(page, state);

  await expect(page.locator('#directionBar')).toBeVisible();
  await expect(page.locator('.dir-intent')).toHaveText('Ship dual-browser Frontier harness with 3-judge sign-off');
  await expect(page.locator('.dir-tier')).toContainText('3-Judge Maximizer');
  await expect(page.locator('.dir-conf')).toHaveText('95%');
  await expect(page.locator('.dir-step')).toHaveCount(3);
  await expect(page.locator('.step-name').nth(0)).toHaveText('Frontier Council');
  await expect(page.locator('.step-name').nth(1)).toHaveText('Direction');

  // WCAG AA accessibility audit with Direction Checkpoints + Comparison Card + Open Inspector visible.
  await page.evaluate(fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8'));
  const a11y = await page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] } }));
  expect(a11y.violations.map(v => ({ id: v.id, nodes: v.nodes.map(n => n.target) }))).toEqual([]);

  // 1-click steering on comparison artifact sends redirect prompt immediately when idle.
  await page.getByRole('button', { name: 'Steer direction: Persistent Web Bridge' }).click();
  expect((await sent(page, 'ask'))[0].prompt).toContain('Direction choice: Persistent Web Bridge');

  // Minimal right inspector exposes Brother LLM selector; advanced Council controls live in Workspace tab.
  await openMore(page);
  await page.getByRole('button', { name: 'Toggle inspector', exact: true }).click();
  await page.getByRole('combobox', { name: 'Inspector: brother LLM' }).selectOption('claude');
  expect((await sent(page, 'setMentor'))[0]).toMatchObject({ on: true, provider: 'claude' });
  await openMore(page);
  await page.getByRole('button', { name: 'Axon controls' }).click();
  await page.getByRole('tab', { name: 'Workspace' }).click();
  await page.getByRole('button', { name: /Strict Always-Check/ }).click();
  expect((await sent(page, 'setMentor'))[1]).toMatchObject({ on: true, maximizer: false });
  await page.getByRole('button', { name: /Council tabs|Connect Ext/ }).click();
  expect((await sent(page, 'openMentorLogin')).length).toBe(1);
});

test('pictures appear under a running call and are fetched only once', async ({ page }) => {
  await mount(page);
  const shot = async (color, w, h) => page.evaluate(([color, w, h]) => {
    const c = document.createElement('canvas'); c.width = w; c.height = h;
    const g = c.getContext('2d'); g.fillStyle = color; g.fillRect(0, 0, w, h); return c.toDataURL();
  }, [color, w, h]);
  const message = content => ({ id: 'a', role: 'assistant', content, status: 'running', events: [{ id: 's', kind: 'tool', name: 'screenshot', args: { target: 'index.html' }, status: 'running', result: '',
    images: [{ path: 'C:\\t\\desktop.png', name: 'desktop.png', key: 'd1' }, { path: 'C:\\t\\phone.png', name: 'phone.png', key: 'p1' }] }] });
  await emit(page, { type: 'message', message: message('') });
  expect((await sent(page, 'loadImage')).map(m => m.key)).toEqual(['d1', 'p1']);
  const before = (await page.locator('.shots').boundingBox()).height;
  await emit(page, { type: 'image', key: 'd1', preview: await shot('teal', 1280, 800) });
  await emit(page, { type: 'image', key: 'p1', preview: await shot('tomato', 390, 844) });
  await emit(page, { type: 'messageUpdate', message: message('Looks right.') });
  await expect(page.locator('.shots img')).toHaveCount(2);
  expect(await page.locator('.shots img').evaluateAll(all => all.every(i => i.naturalWidth > 0))).toBe(true);
  expect((await sent(page, 'loadImage')).length).toBe(2);
  expect(before).toBeGreaterThan(200);
  await page.screenshot({ path: 'test-results/pictures.png' });
  await page.getByRole('button', { name: 'Open image phone.png' }).click();
  expect((await sent(page, 'openAttachment'))[0].path).toContain('phone.png');
});

test('a picture that never loads is fetched three times, then shows an error', async ({ page }) => {
  await mount(page);
  const message = { id: 'a', role: 'assistant', content: 'Shot taken.', status: 'done', events: [{ id: 's', kind: 'tool', name: 'screenshot', args: {}, status: 'done', result: '',
    images: [{ path: 'C:\\t\\gone.png', name: 'gone.png', key: 'g1' }] }] };
  await emit(page, { type: 'message', message });
  await expect(page.locator('.browser-shot.loading')).toHaveCount(1);
  expect((await sent(page, 'loadImage')).map(m => m.attempt)).toEqual([1]);
  // An empty preview (the file moved or was never written) asks again.
  await emit(page, { type: 'image', key: 'g1', preview: '' });
  await page.waitForTimeout(1000);
  expect((await sent(page, 'loadImage')).map(m => m.attempt)).toEqual([1, 2, 3]);
  await page.waitForTimeout(1200);
  await expect(page.locator('.browser-shot.failed')).toHaveCount(1);
  await expect(page.locator('.browser-shot.failed .shot-rect')).toContainText('Image failed to load');
  expect((await sent(page, 'loadImage')).length).toBe(3);
  // A late answer still restores the picture.
  await emit(page, { type: 'image', key: 'g1', preview: await page.evaluate(() => { const c = document.createElement('canvas'); c.width = 80; c.height = 60; const g = c.getContext('2d'); g.fillStyle = 'teal'; g.fillRect(0, 0, 80, 60); return c.toDataURL(); }) });
  await expect(page.locator('.browser-shot.failed')).toHaveCount(0);
  await expect(page.locator('.shots img').first()).toHaveJSProperty('complete', true);
});

test('files show as small chips: a click opens, right-click reveals', async ({ page }) => {
  await mount(page);
  await emit(page, { type: 'message', message: { id: 'a', role: 'assistant', content: 'Downloaded both.', status: 'done', events: [{ id: 'k', kind: 'tool', name: 'click', args: {}, status: 'done', result: 'ok',
    files: [{ path: 'C:\\d\\invoice.pdf', name: 'invoice.pdf', size: 248000, openable: true }, { path: 'C:\\d\\setup.exe', name: 'setup.exe', size: 5242880, openable: false }] }] } });
  await expect(page.locator('.file-chip')).toHaveCount(2);
  await page.getByRole('button', { name: 'Open invoice.pdf' }).click();
  expect((await sent(page, 'openFile'))[0].path).toContain('invoice.pdf');
  await page.getByRole('button', { name: 'Open setup.exe' }).click();
  expect((await sent(page, 'revealFile'))[0].path).toContain('setup.exe');
  await page.getByRole('button', { name: 'Open invoice.pdf' }).click({ button: 'right' });
  expect((await sent(page, 'revealFile'))[1].path).toContain('invoice.pdf');
  await page.screenshot({ path: 'test-results/files.png' });
});

test('many files stay one row: versions fold into one chip, the rest behind +N more', async ({ page }) => {
  await mount(page);
  const file = (path) => ({ path, name: path.split('/').pop(), size: 1024, openable: true });
  const names = ['/t/1/desktop.png', '/t/2/desktop.png', '/t/3/desktop.png', '/a/index.html', '/b/index.html', '/c/a.css', '/c/b.js', '/c/c.md'];
  await emit(page, { type: 'message', message: { id: 'a', role: 'assistant', content: 'Done.', status: 'done', events: [{ id: 'k', kind: 'tool', name: 'screenshot', args: {}, status: 'done', result: 'ok', files: names.map(file) }] } });
  await expect(page.locator('.file-chip:visible')).toHaveCount(4);
  await expect(page.locator('.file-chip').first().locator('.file-ver')).toHaveText('v3');
  await page.getByText('+2 more').click();
  await expect(page.locator('.file-chip:visible')).toHaveCount(6);
  const box = await page.locator('.files').boundingBox();
  expect(box.height).toBeLessThan(80);
  await page.screenshot({ path: 'test-results/file-versions.png' });
});

test('scrolling up while a reply streams stays where the user put it', async ({ page }) => {
  await mount(page);
  const long = (n) => Array.from({ length: n }, (_, i) => 'line ' + i).join('\n\n');
  await emit(page, { type: 'message', message: { id: 'a', role: 'assistant', content: long(80), status: 'running', events: [] } });
  const thread = page.locator('.thread');
  await thread.hover();
  await page.mouse.wheel(0, -60);
  await page.waitForTimeout(100);
  const top = await thread.evaluate((el) => el.scrollTop);
  await emit(page, { type: 'messageUpdate', message: { id: 'a', role: 'assistant', content: long(160), status: 'running', events: [] } });
  await page.waitForTimeout(100);
  expect(Math.abs((await thread.evaluate((el) => el.scrollTop)) - top)).toBeLessThan(5);
  await page.getByRole('button', { name: '↓ Latest' }).click();
  // Streaming with no user input stays at the bottom, even when the page briefly shrinks.
  for (const n of [120, 90, 220]) {
    await emit(page, { type: 'messageUpdate', message: { id: 'a', role: 'assistant', content: long(n), status: 'running', events: [] } });
    await page.waitForTimeout(60);
  }
  await emit(page, { type: 'messageUpdate', message: { id: 'a', role: 'assistant', content: long(200), status: 'running', events: [] } });
  await page.waitForTimeout(100);
  expect(await thread.evaluate((el) => el.scrollTop + el.clientHeight >= el.scrollHeight - 4)).toBe(true);
});

test('simple view hides the work and keeps the answer', async ({ page }) => {
  await mount(page);
  await emit(page, { type: 'message', message: { id: 'a', role: 'assistant', content: 'Fixed.', status: 'done', events: [{ id: 'k', kind: 'tool', name: 'bash', args: { command: 'ls' }, status: 'done', result: 'ok' }, { id: 'k2', kind: 'tool', name: 'bash', args: { command: 'pwd' }, status: 'done', result: 'ok' }] } });
  await emit(page, { type: 'message', message: { id: 'b', role: 'user', content: 'thanks' } });
  await emit(page, { type: 'message', message: { id: 'c', role: 'assistant', content: 'Sure.', status: 'done', events: [] } });
  await page.getByRole('button', { name: 'Axon controls' }).click();
  await page.getByText('Simple view').click();
  await expect(page.locator('body')).toHaveClass(/simple/);
  await expect(page.locator('.turn.assistant').first().locator('.steps')).toBeHidden();
  await expect(page.getByText('Fixed.')).toBeVisible();
});

test('a working turn reads as one line per call, in columns, at a readable size', async ({ page }) => {
  const state = fixture();
  state.meta.cwd = '/work/shop';
  const tool = (id, name, args, more) => ({ id, kind: 'tool', name, args: JSON.stringify(args), status: 'done', ...more });
  state.messages = [
    { id: 'u', role: 'user', content: 'The cart total is wrong when a coupon is applied. Find it and fix it.' },
    { id: 'a', role: 'assistant', status: 'running', content: '', events: [
      { id: 't1', kind: 'thinking', reply: 1, text: 'The total is likely computed twice, once in the cart and once at checkout. Start with where coupons are applied.' },
      tool('1', 'explore', { question: 'Where is the coupon applied to the cart total?' }, { reply: 1, result: 'a\nb', ms: 12400 }),
      { id: 'x1', kind: 'text', reply: 2, text: 'The discount is applied in `cart.ts` **and** again in checkout. Reading both.' },
      tool('2', 'read', { path: '/work/shop/packages/storefront/src/features/checkout/lib/cart.ts' }, { reply: 2, result: 'x\n'.repeat(148) }),
      tool('3', 'read', { path: '/work/shop/src/checkout.ts', offset: 40, limit: 60 }, { reply: 2, result: 'x\n'.repeat(60) }),
      tool('4', 'grep', { pattern: 'applyCoupon\\(', path: '/work/shop/src' }, { reply: 2, result: 'a\nb\nc' }),
      tool('5', 'write', { path: '/work/shop/src/checkout.ts', mode: 'edit', old: 'total = applyCoupon(total)', new: 'total = cart.total' }, { reply: 3, change: { path: '/work/shop/src/checkout.ts', name: 'checkout.ts', relative: 'src/checkout.ts', added: 4, removed: 9 } }),
      tool('6', 'bash', { command: 'cd /work/shop && npm test -- --run checkout cart coupon totals regression' }, { reply: 4, status: 'error', result: 'exit_code: 1\nFAIL coupon.test.ts', ms: 8300 }),
      { id: 'n', kind: 'prune', name: 'Checkpoint', detail: '41000 to 12000 tokens', status: 'done' },
      tool('7', 'bash', { command: 'npm test' }, { reply: 5, status: 'running' }),
    ] }];
  state.busy = true;
  await mount(page, state);
  const row = page.locator('.step').nth(1);
  await expect(row.locator('.step-arg')).toHaveText('packages/storefront/src/features/checkout/lib/cart.ts');
  // The file name is never the part that gets cut, and nothing is smaller than small print.
  expect(await row.locator('.arg-file').evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  const sizes = await page.locator('.thread').evaluate((t) => [...t.querySelectorAll('*')].filter((e) => [...e.childNodes].some((n) => n.nodeType === 3 && n.data.trim())).map((e) => parseFloat(getComputedStyle(e).fontSize)));
  expect(Math.min(...sizes)).toBeGreaterThanOrEqual(12);
  // Targets start on one vertical line.
  const lefts = await page.locator('.step .step-arg').evaluateAll((all) => all.map((e) => Math.round(e.getBoundingClientRect().left)));
  expect(new Set(lefts).size).toBe(1);
  await page.locator('.step').nth(5).locator('summary').click();
  await page.screenshot({ path: 'test-results/working-turn.png' });
});

test('an update is asked about, and any release can be picked', async ({ page }) => {
  const state = fixture();
  state.meta.update = { current: 'v2.17.20', latest: 'v2.17.21', offer: true, installing: '', error: '', reload: false,
    releases: ['v2.17.21', 'v2.17.20', 'v2.17.19'].map(tag => ({ tag, date: '2026-12-13T00:00:00Z' })) };
  await page.setViewportSize({ width: 474, height: 700 });
  await mount(page, state);
  const bar = page.getByRole('status', { name: 'Axon update' });
  await expect(bar).toContainText('Axon v2.17.21 is available. You have v2.17.20.');
  await page.screenshot({ path: 'test-results/update-bar.png' });
  await bar.getByRole('button', { name: 'Update' }).click();
  expect((await sent(page, 'installRelease'))[0].tag).toBe('v2.17.21');
  await bar.getByRole('button', { name: 'Skip' }).click();
  expect((await sent(page, 'skipRelease')).length).toBe(1);
  await bar.getByRole('button', { name: 'All versions' }).click();
  await page.screenshot({ path: 'test-results/versions.png' });
  await page.getByRole('button', { name: 'Use axon v2.17.19' }).click();
  expect((await sent(page, 'installRelease'))[1].tag).toBe('v2.17.19');
  state.meta.update = { ...state.meta.update, installing: 'v2.17.19' };
  await emit(page, { type: 'meta', meta: state.meta, busy: false });
  await expect(page.getByRole('button', { name: 'Use axon v2.17.21' })).toBeDisabled();
});

test('a host that cannot switch versions shows no version list', async ({ page }) => {
  await mount(page);
  await openControls(page);
  await expect(page.getByRole('tab', { name: 'Version', exact: true })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Help', exact: true })).toBeVisible();
});

test('pictures with real screenshot keys show after a hydrate', async ({ page }) => {
  await mount(page);
  const file = 'C:\\Users\\a\\.local\\share\\agent\\axon-shots\\230458-2694218218\\desktop.png';
  const key = file + '@1797451503369.4756';
  const preview = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
  await emit(page, { type: 'hydrate', state: { busy: false, meta: {}, messages: [{ id: 'a', role: 'assistant', content: 'done', status: 'done', events: [{ id: 's', kind: 'tool', name: 'screenshot', args: {}, status: 'done', result: '', images: [{ path: file, name: 'desktop.png', key }] }] }] } });
  expect((await sent(page, 'loadImage')).map(m => m.key)).toEqual([key]);
  await emit(page, { type: 'image', key, preview });
  await expect(page.locator('.shots img')).toHaveCount(1);
  expect(await page.locator('.shots img').evaluate(i => i.complete && i.naturalWidth)).toBeGreaterThan(0);
});

test('an empty picture answer is asked again', async ({ page }) => {
  await mount(page);
  const key = 'k@1';
  await emit(page, { type: 'hydrate', state: { busy: false, meta: {}, messages: [{ id: 'a', role: 'assistant', content: '', status: 'done', events: [{ id: 's', kind: 'tool', name: 'screenshot', args: {}, status: 'done', result: '', images: [{ path: 'C:\\t\\x.png', name: 'x.png', key }] }] }] } });
  await emit(page, { type: 'image', key, preview: '' });
  await expect.poll(async () => (await sent(page, 'loadImage')).length).toBe(2);
  expect((await sent(page, 'loadImage'))[1]).toMatchObject({ path: 'C:\\t\\x.png', key });
});

test('a long lab history shows its first message', async ({ page }) => {
  await mount(page);
  const messages = [];
  for (let i = 0; i < 180; i++) messages.push({ id: 'history-' + i, role: i % 60 ? 'assistant' : 'user', content: i % 60 ? '' : 'user ' + i, events: [], status: 'done' });
  messages.push({ id: 'history-180', role: 'assistant', content: 'last', events: [], status: 'done' });
  await emit(page, { type: 'hydrate', state: { busy: false, meta: {}, messages } });
  // Only the latest messages are drawn; each scroll to the top draws more.
  await page.locator('#thread').evaluate(async (t) => {
    for (let i = 0; i < 20; i++) {
      t.scrollTop = 0;
      t.dispatchEvent(new Event('scroll'));
      await new Promise((r) => requestAnimationFrame(r));
    }
    t.scrollTop = 0;
  });
  await expect(page.getByText('user 0')).toBeInViewport();
  await expect(page.locator('.turn.user')).toHaveCount(3);
});
