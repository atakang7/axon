const test = require('node:test');
const assert = require('node:assert/strict');
const { brotherThreadKey } = require('../mentor-bridge.cjs');

test('each agent id gets its own brother chat', () => {
  const before = process.env.CORTEX_AGENT_ID;
  try {
    const keys = ['a1b2c3', 'd4e5f6', '123456'].map((id) => {
      process.env.CORTEX_AGENT_ID = id;
      return brotherThreadKey();
    });
    assert.deepEqual(keys, ['agent:a1b2c3#brother', 'agent:d4e5f6#brother', 'agent:123456#brother']);
  } finally {
    if (before === undefined) delete process.env.CORTEX_AGENT_ID; else process.env.CORTEX_AGENT_ID = before;
  }
});
