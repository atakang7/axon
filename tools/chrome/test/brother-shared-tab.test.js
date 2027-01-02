const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

process.env.SNAP_REAL_HOME = fs.mkdtempSync(path.join(os.tmpdir(), 'axon-brother-'));
const { askBrother, loadBrotherThread } = require('../mentor-bridge.cjs');
const as = (id) => { process.env.AXON_AGENT_ID = id; };
const uuid = (n) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;

// The extension with one shared tab: refuses any step without the current lock.
function tab({ lockedFor = 0, answerAfter = 1, sendFails = 0 } = {}) {
  const s = { lock: null, on: '', chats: {}, sends: 0, opens: [], refused: 0, n: 0 };
  s.call = async (cmd, p) => {
    if (cmd === 'brother_lock') {
      if (lockedFor-- > 0) { s.refused++; return { ok: false, holder: 'other' }; }
      if (s.lock) { s.refused++; return { ok: false, holder: s.lock }; }
      if (p.onlyIfOn && s.on !== p.onlyIfOn) return { ok: false, moved: true };
      s.lock = `t${++s.n}`;
      return { ok: true, token: s.lock, tabId: 7 };
    }
    if (cmd === 'brother_unlock') { if (s.lock === p.token) s.lock = null; return { ok: true }; }
    assert.equal(p.token, s.lock, `${cmd} ${p.op} without the lock`);
    if (cmd === 'brother_step' && p.op === 'open') { s.on = p.chatId; s.opens.push(p.chatId); return { ok: true }; }
    if (cmd === 'brother_step' && p.op === 'send') {
      assert.equal(s.on, p.chatId, 'sent into another chat');
      if (sendFails-- > 0) return { ok: false, sent: false, reason: 'no-composer' };
      s.sends++;
      const id = p.chatId || uuid(Object.keys(s.chats).length + 1);
      const key = `q${s.sends}`;
      (s.chats[id] ||= {})[key] = { text: p.text, looks: 0 };
      s.on = id;
      return { ok: true, sent: true, chatId: id, turnKey: key };
    }
    if (p.op === 'status') return { result: { hasComposer: true, badge: 'High' } };
    if (p.op === 'poll') {
      if (!p.cfg.turnKey) return { result: { streaming: false, last: 'old' } };
      const q = s.chats[s.on]?.[p.cfg.turnKey];
      if (!q) return { result: { missing: true } };
      const done = ++q.looks >= answerAfter;
      return { result: { last: done ? `answer to ${q.text}` : 'ans', finished: done, streaming: !done } };
    }
    return { result: null };
  };
  return s;
}
const fast = (s) => ({ callExtension: s.call, retryMs: 2, checkMs: 6, brotherStallMs: 400 });

test('one axon keeps one chat across questions', async () => {
  as('one');
  const s = tab();
  assert.equal((await askBrother('ask', 'a', fast(s))).reply, 'answer to a');
  assert.equal((await askBrother('ask', 'b', fast(s))).reply, 'answer to b');
  assert.equal(Object.keys(s.chats).length, 1);
  assert.equal(s.lock, null);
});

test('a taken tab is retried until it is free', async () => {
  as('wait');
  const s = tab({ lockedFor: 5 });
  assert.equal((await askBrother('ask', 'a', fast(s))).reply, 'answer to a');
  assert.equal(s.refused, 5);
});

test('the tab is free while the answer is written, and the axon returns to its own chat', async () => {
  as('back');
  const s = tab({ answerAfter: 3 });
  const asked = askBrother('ask', 'a', fast(s));
  while (!s.sends || s.lock) await new Promise((r) => setTimeout(r, 1));
  s.on = uuid(99); // another axon went to its chat
  assert.equal((await asked).reply, 'answer to a');
  assert.ok(s.opens.includes(loadBrotherThread().chatId));
});

test('a question that did not go out is retried once, a confirmed one is never resent', async () => {
  as('retry');
  const s = tab({ sendFails: 1 });
  assert.equal((await askBrother('ask', 'a', fast(s))).ok, true);
  assert.equal(s.sends, 1);
  as('never');
  const t = tab({ sendFails: 9 });
  const r = await askBrother('ask', 'a', fast(t));
  assert.equal(r.ok, false);
  assert.equal(t.sends, 0);
  assert.equal(t.lock, null);
});

test('an unconfirmed send is reported, not repeated', async () => {
  as('unsure');
  const s = tab();
  const call = s.call; let n = 0;
  s.call = (cmd, p) => { if (p.op === 'send') { n++; throw new Error('hub timeout'); } return call(cmd, p); };
  const r = await askBrother('ask', 'a', fast(s));
  assert.match(r.error, /may have been sent/);
  assert.equal(n, 1);
});

test('the extension lock lets one owner in and refuses stale tokens', () => {
  const src = fs.readFileSync(path.join(__dirname, '../../../chrome-extension/worker/brother-tab.js'), 'utf8');
  const out = execFileSync(process.execPath, ['-e', `
    const mem = { ownedTabs: { 7: { groupKey: 'axon-shared:brother' } } }, leases = {}, tabUsed = {};
    const loadState = async () => {}, saveState = async () => {}, touchTab = () => {}, withUiLock = (f) => f();
    const labels = [], labelTab = async (id) => labels.push(mem.ownedTabs[id].label);
    const chrome = { tabs: { get: async () => ({ id: 7, url: 'https://chatgpt.com/' }) } };
    ${src}
    (async () => {
      const r = await Promise.all(['a', 'b', 'c'].map((owner) => handleBrotherCommand('brother_lock', { owner })));
      const won = r.filter((x) => x.ok);
      const bad = await handleBrotherCommand('brother_step', { token: 'old', op: 'open' }).catch((e) => e.message);
      await handleBrotherCommand('brother_unlock', { token: won[0].token });
      const next = await handleBrotherCommand('brother_lock', { owner: 'b' });
      console.log(JSON.stringify({ won: won.length, holder: r[1].holder, bad, next: next.ok, labels }));
    })();`], { encoding: 'utf8' });
  const r = JSON.parse(out);
  assert.equal(r.won, 1);
  assert.equal(r.holder, 'a');
  assert.match(r.bad, /LOCK_LOST/);
  assert.equal(r.next, true);
  assert.deepEqual(r.labels, ['brother · locked by a', 'brother · unlocked', 'brother · locked by b']);
});

test('two label watchers on one page (extension reloaded) agree instead of looping', async () => {
  const src = fs.readFileSync(path.join(__dirname, '../../../chrome-extension/worker/groups.js'), 'utf8').replace(/\r\n/g, '\n');
  const fn = src.match(/async function labelTab\(tabId\) \{[\s\S]*?\n\}\n/)[0];
  const watchers = [], attrs = {};
  let title = 'ChatGPT', writes = 0;
  const document = {
    get title() { return title; },
    set title(v) { title = v; if (++writes < 50) for (const w of watchers) queueMicrotask(w); },
    head: {}, documentElement: { setAttribute: (k, v) => { attrs[k] = v; }, getAttribute: (k) => attrs[k] ?? null },
  };
  class MutationObserver { constructor(f) { this.f = f; } observe() { watchers.push(this.f); } }
  const label = async (window, text) => {
    const chrome = { scripting: { executeScript: async ({ func, args }) => new Function('window', 'document', 'MutationObserver', `return (${func})`)(window, document, MutationObserver)(...args) } };
    await new Function('mem', 'chrome', `${fn}; return labelTab(7);`)({ ownedTabs: { 7: { label: text } } }, chrome);
    await new Promise((r) => setTimeout(r, 5));
  };
  await label({}, 'brother · locked by a');
  await label({}, 'brother · unlocked'); // a new window: the reloaded extension's own world
  assert.equal(title, '[brother · unlocked] ChatGPT');
  assert.ok(writes < 10, `title rewritten ${writes} times`);
});

test('new_chat questions run side by side, one fresh chat each, and leave the axon chat alone', async () => {
  as('fresh');
  const s = tab({ answerAfter: 3 });
  assert.equal((await askBrother('ask', 'own', fast(s))).reply, 'answer to own');
  const own = loadBrotherThread().chatId;
  const jobs = ['s1', 's2', 's3'].map((q) => askBrother('ask', q, { ...fast(s), newChat: true }));
  const got = await Promise.all(jobs);
  assert.deepEqual(got.map((r) => r.reply), ['answer to s1', 'answer to s2', 'answer to s3']);
  assert.equal(Object.keys(s.chats).length, 4, 'one chat per new_chat question plus the axon chat');
  for (const id of Object.keys(s.chats)) if (id !== own) assert.equal(Object.keys(s.chats[id]).length, 1);
  assert.equal(loadBrotherThread().chatId, own, 'the axon chat stays saved');
  assert.equal(s.lock, null);
});
