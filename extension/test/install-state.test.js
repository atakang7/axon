const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { snapshot, verifyLocal, checkReceipt } = require('../scripts/install-state.cjs');
const { argsFrom } = require('../scripts/install.cjs');
function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cortex-install-test-'));
  t.after(() => { assert(path.resolve(dir).startsWith(path.join(os.tmpdir(), 'cortex-install-test-'))); fs.rmSync(dir, { recursive:true, force:true }); });
  fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({publisher:'local',name:'cortex-agent',version:'1.2.0'}));
  fs.writeFileSync(path.join(dir, 'extension-v2.js'), 'original');
  return dir;
}
test('an edit without a version bump invalidates deployment evidence', t => {
  const dir = fixture(t); const old = snapshot(dir); const receipt = {...old, targets:[{kind:'local',directory:dir}]};
  checkReceipt(receipt, old, () => {});
  fs.writeFileSync(path.join(dir,'extension-v2.js'),'updated');
  assert.throws(() => checkReceipt(receipt, snapshot(dir), () => {}), /changed since/);
});
test('a matching version cannot hide mismatched installed files', t => {
  const dir = fixture(t); const expected = snapshot(dir); verifyLocal(dir, expected);
  fs.writeFileSync(path.join(dir,'extension-v2.js'),'outdated installation');
  assert.throws(() => verifyLocal(dir,expected), /differs from source/);
});
test('metadata VS Code adds to an installed package.json is not a mismatch', t => {
  const dir = fixture(t); const expected = snapshot(dir);
  const pkg = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));
  fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({ ...pkg, __metadata: { installedTimestamp: 1 } }, null, '\t'));
  verifyLocal(dir, expected);
  fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({ ...pkg, version: '9.9.9', __metadata: {} }));
  assert.throws(() => verifyLocal(dir, expected), /differs from source: package.json/);
});
test('new runtime modules participate in the fingerprint', t => {
  const dir=fixture(t); const old=snapshot(dir).fingerprint;
  fs.writeFileSync(path.join(dir,'new-module.js'),'new module');
  assert.notEqual(snapshot(dir).fingerprint,old);
});
test('no installation receipt means push verification fails', () => {
  assert.throws(() => checkReceipt(null,{fingerprint:'test'}), /Run/);
});
test('installer refuses ambiguous or unknown command arguments', () => {
  assert.equal(argsFrom([]).target,'auto');
  assert.equal(argsFrom(['--target','local']).target,'local');
  assert.throws(() => argsFrom(['--skip-tests','yes']), /Usage/);
  assert.throws(() => argsFrom(['--target','unknown']), /Invalid target/);
});
