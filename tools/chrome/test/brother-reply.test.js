const test = require('node:test');
const assert = require('node:assert/strict');
const { sendPromptViaExtension } = require('../mentor-bridge.cjs');

// A page that shows `before` until the prompt is sent, then `after[n]` on the nth look.
function page(before, after) {
  let sent = false, n = 0;
  return async (cmd, params) => {
    if (cmd === 'mentor_ensure_tab') return { tabId: 1, url: 'https://chatgpt.com/' };
    if (cmd !== 'mentor_action') return {};
    if (params.op === 'status') return { result: { hasComposer: true, badge: 'High' } };
    if (params.op === 'inject') { sent = true; return { result: { ok: true, method: 'test', inputMethod: 'cdp' } }; }
    if (params.op === 'poll') return { result: { url: 'https://chatgpt.com/c/1', promptSeen: false, ...(sent ? after[Math.min(n++, after.length - 1)] : before) } };
    return { result: null };
  };
}
const ask = (callExtension) => sendPromptViaExtension('chatgpt', 'question', 'test#brother',
  { callExtension, brother: true, continueThread: true, pollIntervalMs: 5, initialDelayMs: 0, firstActivityMs: 300 });

test('a reply already finished at the first look is taken at once', async () => {
  const r = await ask(page({ count: 0, asks: 0, last: '' }, [{ count: 1, asks: 1, last: 'ok', finished: true, streaming: false }]));
  assert.equal(r.status, 'done');
  assert.equal(r.reply, 'ok');
});

test('the previous reply is never taken as the new one', async () => {
  const old = { count: 1, asks: 1, last: 'old', finished: true, streaming: false };
  const r = await ask(page(old, [old, old, { count: 1, asks: 2, last: '', finished: false, streaming: true }, { count: 2, asks: 2, last: 'new', finished: true, streaming: false }]));
  assert.equal(r.reply, 'new');
});
