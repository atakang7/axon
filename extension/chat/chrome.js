// The user's own Chrome: whether Axon's extension is connected to it, and the
// steps that set it up.
const childProcess = require("child_process");
const http = require("http");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { onPath } = require("../axon-cli");
const { cleanBrowserEnv, syncMentorBridgeScript } = require("../browser-bridge");

const HUB_STATUS = { host: "127.0.0.1", port: 19335, path: "/status", timeout: 500 };
const POLL_MS = 4000;

class Chrome {
  constructor(chat) {
    this.chat = chat;
  }

  startPolling() {
    if (this.pollTimer) return;
    const tick = () => {
      this.refreshStatus();
      this.pollTimer = setTimeout(tick, POLL_MS);
      this.pollTimer.unref?.();
    };
    tick();
  }

  stopPolling() {
    clearTimeout(this.pollTimer);
    this.pollTimer = undefined;
  }

  // No hub running is normal; the last known status then stands.
  refreshStatus() {
    const req = http.get(HUB_STATUS, (res) => {
      let raw = "";
      res.setEncoding("utf8");
      res.on("data", (chunk) => { raw += chunk; });
      res.on("end", () => {
        let connected;
        try { connected = Boolean(JSON.parse(raw)?.extensionConnected); } catch { return; }
        if (this.chat.meta.chromeExtensionConnected === connected) return;
        this.chat.meta.chromeExtensionConnected = connected;
        this.chat.postMeta();
      });
    });
    req.on("error", () => {});
    req.on("timeout", () => req.destroy());
    req.unref?.();
  }

  async setUp() {
    const extDir = path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "axon", "chrome-extension");
    try { this.runBridge("--status"); } catch { /* the steps below still work without it */ }
    try { await vscode.env?.clipboard?.writeText(extDir); } catch { /* the message shows the path too */ }
    try {
      await vscode.commands.executeCommand("revealFileInOS", vscode.Uri.file(path.join(extDir, "manifest.json")));
    } catch { /* no file manager here */ }
    vscode.window.showInformationMessage(
      `Extension path copied (${extDir})! In your existing Chrome → chrome://extensions → Load unpacked → Paste (Ctrl+V). Uses isolated Tab Groups, zero debugging.`
    );
  }

  async openMentorLogin() {
    if (!this.chat.meta.chromeExtensionConnected) return await this.setUp();
    this.runBridge("--open-login");
    vscode.window.showInformationMessage("Opened ChatGPT, Claude & Gemini Web inside the 'Axon · Mentor' Tab Group in your existing Chrome.");
  }

  runBridge(flag) {
    const node = onPath(process.platform === "win32" ? "node.exe" : "node") || process.execPath;
    childProcess.spawn(node, [syncMentorBridgeScript(), flag], {
      cwd: this.chat.cwd(), env: cleanBrowserEnv(), shell: false, windowsHide: true, detached: true, stdio: "ignore"
    }).unref?.();
  }
}

module.exports = { Chrome };
