// Syntax-checks every script the extension ships or is built with.
const fs = require('node:fs');
const path = require('node:path');
const cp = require('node:child_process');
const root = path.resolve(__dirname, '..');
const DIRECTORIES = ['.', 'chat', 'media', 'media/webview', 'scripts', '../tools/chrome', '../tools/chrome/mentor-bridge', '../chrome-extension', '../chrome-extension/worker'];
function sources() {
  return DIRECTORIES.filter(directory => fs.existsSync(path.join(root, directory)))
    .flatMap(directory => fs.readdirSync(path.join(root, directory)).filter(file => /\.c?js$/.test(file)).map(file => path.join(directory, file)));
}
function lint() {
  const failures = sources().map(file => cp.spawnSync(process.execPath, ['--check', file], { cwd: root, encoding: 'utf8', windowsHide: true }))
    .filter(result => result.status !== 0).map(result => result.stderr || String(result.error));
  if (failures.length) throw new Error(failures.join('\n'));
}
if (require.main === module) { try { lint(); } catch (error) { console.error(error.message); process.exitCode = 1; } }
module.exports = { lint };
