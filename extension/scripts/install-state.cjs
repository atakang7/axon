const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const cp = require('node:child_process');
const root = path.resolve(__dirname, '..');
const receiptPath = path.join(root, '.install-state.json');
// VS Code adds __metadata to an installed package.json, so compare its content without it.
function contentHash(file, buffer) {
  let content = buffer;
  if (file === 'package.json') { const { __metadata, ...pkg } = JSON.parse(buffer.toString('utf8')); content = JSON.stringify(pkg); }
  return crypto.createHash('sha256').update(content).digest('hex');
}
function snapshot(directory = root) {
  const pkg = JSON.parse(fs.readFileSync(path.join(directory, 'package.json'), 'utf8'));
  const files = ['package.json', ...fs.readdirSync(directory).filter(f => /\.(c?js|css)$/.test(f) && f !== 'extension.js' && !f.startsWith('playwright'))];
  function walk(relative) {
    for (const item of fs.readdirSync(path.join(directory, relative), { withFileTypes: true })) {
      const child = path.posix.join(relative, item.name);
      if (item.isDirectory()) walk(child); else if (item.isFile()) files.push(child);
    }
  }
  if (fs.existsSync(path.join(directory, 'media'))) walk('media');
  if (fs.existsSync(path.join(directory, 'chrome-extension'))) walk('chrome-extension');
  const hashes = Object.fromEntries([...new Set(files)].sort().map(file => [file, contentHash(file, fs.readFileSync(path.join(directory, file)))]));
  return { identifier: `${pkg.publisher}.${pkg.name}`, version: pkg.version, files: hashes,
    fingerprint: crypto.createHash('sha256').update(JSON.stringify(hashes)).digest('hex') };
}
function verifyLocal(directory, expected) {
  for (const [file, hash] of Object.entries(expected.files)) {
    const installed = path.join(directory, file);
    if (!fs.existsSync(installed) || contentHash(file, fs.readFileSync(installed)) !== hash)
      throw new Error(`Installed extension differs from source: ${file}. Run the installer again (bump the version if VS Code refuses replacement).`);
  }
}
function verifyTarget(target, expected) {
  if (target.kind === 'local') return verifyLocal(target.directory, expected);
  if (target.kind !== 'wsl') throw new Error('Unknown installation target.');
  for (const [file, hash] of Object.entries(expected.files)) {
    const result = cp.spawnSync('wsl.exe', ['-d', target.distro, '--exec', 'cat', `${target.directory}/${file}`], { timeout: 30000, windowsHide: true, maxBuffer: 64 * 1024 * 1024 });
    if (result.status !== 0 || contentHash(file, result.stdout) !== hash)
      throw new Error(`WSL ${target.distro} installation differs from source: ${file}. Run .\\install.ps1 again.`);
  }
}
function checkReceipt(receipt, expected, verify = verifyTarget) {
  if (!receipt || receipt.fingerprint !== expected.fingerprint || !receipt.targets?.length)
    throw new Error('Cortex source changed since the last verified VS Code installation. Run .\\install.ps1 (Windows) or ./install.sh, then push again.');
  for (const target of receipt.targets) verify(target, expected);
}
function record(targets, expected = snapshot()) {
  for (const target of targets) verifyTarget(target, expected);
  const receipt = { ...expected, installedAt: new Date().toISOString(), targets };
  fs.writeFileSync(receiptPath, JSON.stringify(receipt, null, 2) + '\n');
  return receipt;
}
if (require.main === module) {
  try {
    const receipt = fs.existsSync(receiptPath) ? JSON.parse(fs.readFileSync(receiptPath, 'utf8')) : null;
    checkReceipt(receipt, snapshot());
    console.log(`Verified installed Cortex ${receipt.version} in ${receipt.targets.length} target(s); source hashes match.`);
  } catch (error) { console.error(error.message); process.exitCode = 1; }
}
module.exports = { root, snapshot, verifyLocal, verifyTarget, checkReceipt, record };
