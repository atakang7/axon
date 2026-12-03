const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { root } = require('./harness.cjs');

// UTF-8 text re-encoded through Windows-1252 shows up as "â€¦", "Â·", "âœ“" in the webview.
const mojibake = /[ÂÃ][\u0080-¿]|â[\u0080-¿€œ™‚-„†-…‰‹›ŒŠŽšžŸˆ˜][\u0080-¿Œ-ƒˆ-™]?/;

test('runtime and script sources are not double-encoded UTF-8', () => {
  const files = [...fs.readdirSync(root).filter(f => /\.(js|css|json|md)$/.test(f)), ...fs.readdirSync(path.join(root, 'scripts')).map(f => 'scripts/' + f)];
  for (const file of files) {
    const text = fs.readFileSync(path.join(root, file), 'utf8');
    const match = text.match(mojibake);
    assert.equal(match, null, `${file} contains mojibake ${JSON.stringify(match?.[0])} near offset ${match?.index}`);
  }
});
