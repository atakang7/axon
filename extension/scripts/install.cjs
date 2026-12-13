#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const cp = require('node:child_process');
const { root, snapshot, verifyTarget, record } = require('./install-state.cjs');
function run(command, args, options = {}) {
  const result = cp.spawnSync(command, args, { cwd: root, encoding: 'utf8', windowsHide: true, timeout: 180000, ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${path.basename(command)} failed (${result.status}): ${(result.stderr || result.stdout || '').slice(-1500)}`);
  return (result.stdout || '').trim();
}
function codeCli(override) {
  if (process.platform !== 'win32') {
    const command = override || process.env.CORTEX_CODE_CLI || 'code';
    return args => run(command, args);
  }
  const candidates = [override, process.env.CORTEX_CODE_CLI,
    path.join(process.env.LOCALAPPDATA || '', 'Programs', 'Microsoft VS Code', 'Code.exe'),
    path.join(process.env.ProgramFiles || '', 'Microsoft VS Code', 'Code.exe')].filter(Boolean);
  for (const executable of candidates) {
    const cli = fs.existsSync(executable) && windowsCliScript(path.dirname(executable));
    if (cli) return args => run(executable, [cli, ...args], { env: { ...process.env, ELECTRON_RUN_AS_NODE: '1' } });
  }
  throw new Error('VS Code not found. Pass --code C:\\path\\to\\Code.exe.');
}
// Newer VS Code builds keep resources under a per-commit folder that bin\code.cmd names.
function windowsCliScript(directory) {
  const launcher = path.join(directory, 'bin', 'code.cmd');
  const named = fs.existsSync(launcher) && /%~dp0\.\.\\([^"]+\\cli\.js)/i.exec(fs.readFileSync(launcher, 'utf8'));
  const candidates = [named && path.join(directory, named[1]), path.join(directory, 'resources', 'app', 'out', 'cli.js'),
    ...fs.readdirSync(directory, { withFileTypes: true }).filter(x => x.isDirectory()).map(x => path.join(directory, x.name, 'resources', 'app', 'out', 'cli.js'))];
  return candidates.find(x => x && fs.existsSync(x));
}
function wslTargets(distro) {
  let distros = distro ? [distro] : [];
  if (!distro) {
    const result = cp.spawnSync('wsl.exe', ['--list', '--quiet'], { timeout: 30000, windowsHide: true });
    if (result.error || result.status !== 0) return [];
    const text = result.stdout.includes(0) ? result.stdout.toString('utf16le') : result.stdout.toString('utf8');
    distros = text.replace(/^\uFEFF/, '').split(/[\r\n]+/).map(x => x.trim()).filter(Boolean);
  }
  const found = [];
  const discovery = 'for cli in "$HOME"/.vscode-server/cli/servers/Stable-*/server/bin/code-server "$HOME"/.vscode-server/bin/*/bin/code-server; do if [ -x "$cli" ]; then printf "%s\\n%s\\n" "$HOME" "$cli"; exit 0; fi; done; exit 3';
  for (const name of distros) {
    const result = cp.spawnSync('wsl.exe', ['-d', name, '--exec', 'sh', '-c', discovery], { encoding: 'utf8', timeout: 30000, windowsHide: true });
    if (result.status !== 0) { if (distro) throw new Error(`No installed VS Code server in WSL ${name}. Open that distro in VS Code first.`); continue; }
    const [home, cli] = result.stdout.trim().split(/\r?\n/);
    found.push({ kind: 'wsl', distro: name, cli, root: `${home}/.vscode-server/extensions` });
  }
  return found;
}
function argsFrom(argv) {
  const options = { target: 'auto' };
  for (let i = 0; i < argv.length; i += 2) {
    if (!['--target', '--distro', '--code'].includes(argv[i]) || !argv[i + 1]) throw new Error('Usage: node scripts/install.cjs [--target auto|local|wsl|all] [--distro Ubuntu] [--code executable]');
    options[argv[i].slice(2)] = argv[i + 1];
  }
  if (!['auto', 'local', 'wsl', 'all'].includes(options.target)) throw new Error('Invalid target.');
  if (process.platform !== 'win32' && ['wsl', 'all'].includes(options.target)) throw new Error('Run the WSL-target installer from Windows.');
  return options;
}
function install(options) {
  const expected = snapshot();
  console.log(`Checking and packaging Axon ${expected.version}…`);
  for (const file of ['extension-v2.js', 'media/webview.js', 'event-ledger.js', 'updater.js', 'mic-capture.js', 'scripts/install.cjs', 'scripts/install-state.cjs']) run(process.execPath, ['--check', file]);
  const tests = fs.readdirSync(path.join(root, 'test')).filter(x => x.endsWith('.test.js')).map(x => path.join('test', x));
  console.log(run(process.execPath, ['--test', ...tests]));
  fs.mkdirSync(path.join(root, 'dist'), { recursive: true });
  const vsix = path.join(root, 'dist', `cortex-agent-${expected.version}.vsix`);
  const vsce = path.join(path.dirname(require.resolve('@vscode/vsce/package.json')), 'vsce');
  console.log(run(process.execPath, [vsce, 'package', '--no-dependencies', '--out', vsix]));
  const targets = [];
  if (options.target !== 'wsl') {
    const cli = codeCli(options.code);
    console.log(cli(['--install-extension', vsix, '--force']));
    const versions = cli(['--list-extensions', '--show-versions']);
    if (!versions.split(/\r?\n/).some(x => x.trim().toLowerCase() === `${expected.identifier}@${expected.version}`.toLowerCase())) throw new Error('VS Code did not report the expected version.');
    const remote = process.platform !== 'win32' && Boolean(process.env.WSL_DISTRO_NAME || process.env.VSCODE_AGENT_FOLDER);
    const directory = path.join(os.homedir(), remote ? '.vscode-server' : '.vscode', 'extensions', `${expected.identifier}-${expected.version}`);
    targets.push({ kind: 'local', directory });
  }
  if (process.platform === 'win32' && options.target !== 'local') {
    const remotes = wslTargets(options.distro);
    if (['wsl', 'all'].includes(options.target) && !remotes.length) throw new Error('No WSL VS Code installation found.');
    for (const target of remotes) {
      const linuxVsix = run('wsl.exe', ['-d', target.distro, '--exec', 'wslpath', '-a', '-u', vsix]);
      console.log(run('wsl.exe', ['-d', target.distro, '--exec', target.cli, '--install-extension', linuxVsix, '--force']));
      const directory = `${target.root}/${expected.identifier}-${expected.version}`;
      targets.push({ kind: 'wsl', distro: target.distro, directory });
    }
  }
  if (snapshot().fingerprint !== expected.fingerprint) throw new Error('Source changed during installation. Run the installer again.');
  for (const target of targets) verifyTarget(target, expected);
  record(targets, expected);
  run('git', ['config', 'core.hooksPath', '.githooks']);
  console.log(`SUCCESS: Axon ${expected.version} installed and hash-verified in ${targets.length} target(s).`);
  console.log('Pre-push verification enabled. In open VS Code windows run Developer: Reload Window to load the new code.');
}
if (require.main === module) { try { install(argsFrom(process.argv.slice(2))); } catch (error) { console.error(error.message); process.exitCode = 1; } }
module.exports = { argsFrom, install };
