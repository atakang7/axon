const test = require('node:test');
const assert = require('node:assert');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const DIR = path.join(__dirname, '..', '..', 'chrome-extension');

// A Chrome that loaded the extension unpacked keeps its old service worker until the
// version changes. If this fails you changed the extension: raise "version" in
// chrome-extension/manifest.json, then record the new pair here.
const RECORDED = { version: '1.24.1', hash: 'e739ef9417eaac98' };

function files(dir) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = path.join(dir, e.name);
    return e.isDirectory() ? files(p) : [p];
  });
}

test('a change to the Chrome extension raises its version', () => {
  const h = crypto.createHash('sha256');
  let version = '';
  for (const f of files(DIR).sort()) {
    const rel = path.relative(DIR, f).replace(/\\/g, '/');
    let body = fs.readFileSync(f);
    if (/\.(js|json|html|css|md)$/.test(f)) body = Buffer.from(body.toString('utf8').replace(/\r\n/g, '\n'));
    if (rel === 'manifest.json') {
      const m = JSON.parse(body.toString('utf8'));
      version = m.version;
      delete m.version;
      body = Buffer.from(JSON.stringify(m));
    }
    h.update(rel + '\0').update(body).update('\0');
  }
  assert.deepStrictEqual({ version, hash: h.digest('hex').slice(0, 16) }, RECORDED);
});
