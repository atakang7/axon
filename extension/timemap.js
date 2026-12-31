const childProcess = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { resolveExecutable } = require("./axon-cli");

// The timemap panel shows where active time and tokens went across every
// trace. `axon timemap` builds a self-contained page; the panel shows it as is,
// and running the command again rebuilds it from the latest traces.
let timemapPanel;
async function openTimemap(vscode, output) {
  const config = vscode.workspace.getConfiguration("axon");
  const executable = resolveExecutable(config.get("executablePath", "axon"), (message) => output?.appendLine(message));
  const file = path.join(os.tmpdir(), "axon-timemap.html");
  if (timemapPanel) timemapPanel.reveal();
  else {
    timemapPanel = vscode.window.createWebviewPanel("axon.timemap", "Axon Timemap", vscode.ViewColumn.Active, {
      enableScripts: true, retainContextWhenHidden: true
    });
    timemapPanel.onDidDispose(() => { timemapPanel = undefined; });
  }
  const notice = (text) => `<!DOCTYPE html><html><body style="background:#0f1115;color:#c9d1d9;font:13px system-ui;padding:24px"><pre style="white-space:pre-wrap">${String(text).replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" })[c])}</pre></body></html>`;
  timemapPanel.webview.html = notice("Reading traces…");
  try {
    await new Promise((resolve, reject) => {
      childProcess.execFile(executable, ["timemap", "-days", "30", "-no-open", "-o", file], { windowsHide: true, timeout: 120000 },
        (error, stdout, stderr) => error ? reject(new Error(String(stderr || error.message).trim())) : resolve());
    });
    if (timemapPanel) timemapPanel.webview.html = fs.readFileSync(file, "utf8");
  } catch (error) {
    output?.appendLine(`timemap: ${error.message}`);
    if (timemapPanel) timemapPanel.webview.html = notice(`axon timemap failed (${executable}):

${error.message}

An axon binary older than the timemap command cannot build it; reinstall axon.`);
  }
}

module.exports = { openTimemap };
