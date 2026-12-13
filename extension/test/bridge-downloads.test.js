const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

test('a click that downloads says which file landed, once', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cx-dl-'));
  process.env.CORTEX_DOWNLOADS_DIR = dir;
  try {
    const { startDownloadWatch, downloadNote, withDownloadNote } = require('../mentor-bridge.cjs');
    const put = (name, data = 'x') => fs.writeFileSync(path.join(dir, name), data);
    put('mine.pdf');
    startDownloadWatch();
    assert.equal(await downloadNote(false), '');

    setTimeout(() => put('report.csv'), 100);
    const note = await downloadNote(true);
    assert.equal(note, ` -> downloaded: "${path.join(dir, 'report.csv')}"`);
    assert.equal(withDownloadNote('Clicked [e1] -> no visible change (same screen)\nrest', note), `Clicked [e1]${note}\nrest`);
    assert.equal(await downloadNote(false), '');

    put('big.zip', '');
    put('Unconfirmed 1.crdownload');
    assert.match(await downloadNote(false), /still running/);
    assert.equal(await downloadNote(false), '');
    fs.renameSync(path.join(dir, 'Unconfirmed 1.crdownload'), path.join(dir, 'big.zip'));
    assert.match(await downloadNote(false), /downloaded: .*big\.zip"/);
  } finally { delete process.env.CORTEX_DOWNLOADS_DIR; }
});
