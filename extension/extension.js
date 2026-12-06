const childProcess = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

function activate(context) {
  const outputChannel = vscode.window.createOutputChannel("Cortex");
  const controller = new CortexController(context, outputChannel);
  const provider = new CortexViewProvider(context.extensionUri, controller);

  controller.setProvider(provider);

  context.subscriptions.push(
    outputChannel,
    vscode.window.registerWebviewViewProvider("cortex.chatView", provider, {
      webviewOptions: { retainContextWhenHidden: true }
    }),
    vscode.window.registerWebviewViewProvider("cortex.secondaryChatView", provider, {
      webviewOptions: { retainContextWhenHidden: true }
    }),
    vscode.commands.registerCommand("cortex.focusChat", () => vscode.commands.executeCommand("cortex.secondaryChatView.focus")),
    vscode.commands.registerCommand("cortex.ask", () => controller.askFromInput()),
    vscode.commands.registerCommand("cortex.cancel", () => controller.cancelActive()),
    vscode.commands.registerCommand("cortex.newChat", () => controller.newChat()),
    vscode.commands.registerCommand("cortex.openTrace", () => controller.openTrace()),
    vscode.commands.registerCommand("cortex.openSession", () => controller.openSession()),
    vscode.commands.registerCommand("cortex.openConfig", () => controller.openConfig()),
    vscode.commands.registerCommand("cortex.openTerminal", () => controller.openTerminal())
  );

  controller.refreshEnvironment();
}

function deactivate() {}

class CortexController {
  constructor(context, outputChannel) {
    this.context = context;
    this.outputChannel = outputChannel;
    this.provider = undefined;
    this.messages = context.workspaceState.get("cortex.messages", []);
    this.activeRun = undefined;
    this.lastResponse = "";
    this.lastTracePath = context.workspaceState.get("cortex.lastTracePath", "");
    this.lastSessionPath = context.workspaceState.get("cortex.lastSessionPath", "");
    this.sessionOverride = context.workspaceState.get("cortex.sessionOverride", "");
    this.meta = {
      status: "Ready",
      cwd: this.cwd(),
      tracePath: this.lastTracePath,
      sessionPath: this.sessionOverride || this.lastSessionPath,
      sessionMode: this.sessionOverride ? "Selected" : "Workspace",
      sessionOverride: this.sessionOverride,
      version: "",
      provider: "",
      model: "",
      pruner: "",
      turn: 0,
      usage: { prompt: 0, completion: 0 },
      configPaths: []
    };
  }

  setProvider(provider) {
    this.provider = provider;
  }

  serialize() {
    return {
      messages: this.messages,
      busy: Boolean(this.activeRun),
      meta: this.meta,
    };
  }

  post(message) {
    this.provider?.post(message);
  }

  hydrate() {
    this.post({ type: "hydrate", state: this.serialize() });
  }

  persist() {
    const kept = this.messages.slice(-80).map((message) => ({
      ...message,
      content: trimToLimit(message.content || "", 120000),
      events: (message.events || []).slice(-80)
    }));
    this.context.workspaceState.update("cortex.messages", kept);
    this.context.workspaceState.update("cortex.lastTracePath", this.lastTracePath || "");
    this.context.workspaceState.update("cortex.lastSessionPath", this.lastSessionPath || "");
    this.context.workspaceState.update("cortex.sessionOverride", this.sessionOverride || "");
  }

  async refreshEnvironment() {
    this.meta.cwd = this.cwd();
    this.meta.config = readCortexConfigSummary(this.cwd());
    this.meta.configPaths = this.meta.config.paths;
    this.meta.provider = this.meta.config.provider || "";
    this.meta.model = this.meta.config.model || "";
    this.meta.pruner = this.meta.config.pruner || "";
    this.meta.sessions = listSessions(this.effectiveEnv());
    this.meta.sessionOverride = this.sessionOverride;
    if (this.sessionOverride && fs.existsSync(this.sessionOverride)) {
      this.loadSession(this.sessionOverride);
    }

    try {
      this.meta.version = await cortexVersion();
    } catch (error) {
      this.meta.version = error instanceof Error ? error.message : String(error);
    }

    this.hydrate();
  }

  async askFromInput() {
    const prompt = await vscode.window.showInputBox({
      title: "Ask Cortex",
      prompt: "Prompt",
      ignoreFocusOut: true
    });

    if (prompt) {
      await this.run(prompt, "workspace");
    }
  }

  async run(userText) {
    const prompt = String(userText || "").trim();
    if (!prompt) {
      return;
    }

    if (this.handleLocalCommand(prompt)) {
      return;
    }

    if (this.activeRun) {
      vscode.window.showInformationMessage("Cortex is already running.");
      return;
    }

    const cwd = this.cwd();
    const fullPrompt = prompt;
    const userMessage = {
      id: id("user"),
      role: "user",
      content: prompt,
      createdAt: new Date().toISOString()
    };
    const assistantMessage = {
      id: id("assistant"),
      role: "assistant",
      content: "",
      events: [],
      createdAt: new Date().toISOString(),
      status: "running"
    };

    this.messages.push(userMessage, assistantMessage);
    this.meta.status = "Running";
    this.meta.cwd = cwd;
    this.post({ type: "message", message: userMessage });
    this.post({ type: "message", message: assistantMessage });
    this.post({ type: "meta", meta: this.meta, busy: true });
    this.persist();

    const config = vscode.workspace.getConfiguration("cortex");
    const executable = resolveExecutable(config.get("executablePath", "cortex"));
    const args = [
      ...configArgs(config),
      ...config.get("extraArgs", []),
      "-prompt",
      fullPrompt
    ];
    const env = this.effectiveEnv();

    this.outputChannel.appendLine(`> cwd: ${cwd}`);
    this.outputChannel.appendLine(`> ${executable} ${args.slice(0, -1).join(" ")} <prompt>`);

    const child = childProcess.spawn(executable, args, {
      cwd,
      env,
      shell: false
    });

    const run = {
      child,
      assistantId: assistantMessage.id,
      stdout: "",
      stderrCarry: "",
      tracePath: "",
      traceTail: undefined,
      killed: false,
      timeout: undefined,
      assistantEndText: ""
    };
    this.activeRun = run;

    const timeoutSeconds = config.get("timeoutSeconds", 1800);
    run.timeout = setTimeout(() => {
      this.addEvent(run.assistantId, {
        kind: "error",
        title: "Timeout",
        detail: `Cortex exceeded ${timeoutSeconds}s.`
      });
      this.cancelActive();
    }, timeoutSeconds * 1000);

    child.stdout.on("data", (chunk) => {
      const text = chunk.toString();
      run.stdout += text;
      this.appendAssistant(run.assistantId, text);
      this.outputChannel.append(text);
    });

    child.stderr.on("data", (chunk) => {
      const text = chunk.toString();
      this.outputChannel.append(text);
      this.consumeRuntimeLines(run, text);
    });

    child.on("error", (error) => {
      this.finishRun(run, 1, error);
    });

    child.on("close", (code) => {
      this.finishRun(run, code, undefined);
    });
  }

  consumeRuntimeLines(run, text) {
    run.stderrCarry += text;
    const lines = run.stderrCarry.split(/\r?\n/);
    run.stderrCarry = lines.pop() || "";

    for (const line of lines) {
      const clean = stripAnsi(line).trim();
      if (!clean) {
        continue;
      }

      const traceMatch = clean.match(/^cortex:\s*trace:\s*(.+)$/);
      if (traceMatch) {
        const tracePath = traceMatch[1].trim();
        this.lastTracePath = tracePath;
        this.meta.tracePath = tracePath;
        run.tracePath = tracePath;
        run.traceTail?.close();
        run.traceTail = new TraceTail(tracePath, (event) => this.handleTraceEvent(run, event));
        this.post({ type: "meta", meta: this.meta, busy: true });
        continue;
      }

      if (!run.tracePath && !isPlainNoise(clean)) {
        this.addEvent(run.assistantId, {
          kind: "runtime",
          title: "Runtime",
          detail: clean
        });
      }
    }
  }

  handleTraceEvent(run, event) {
    switch (event.kind) {
      case "run":
        this.meta.provider = event.run?.provider || this.meta.provider;
        this.meta.model = event.run?.model || this.meta.model;
        this.meta.pruner = event.run?.pruner_model || this.meta.pruner;
        this.meta.cwd = event.run?.cwd || this.meta.cwd;
        this.post({ type: "meta", meta: this.meta, busy: true });
        break;

      case "session_start":
      case "session_end":
        this.meta.sessionId = event.session?.id || this.meta.sessionId;
        this.meta.sessionPath = event.session?.path || this.meta.sessionPath;
        this.lastSessionPath = this.meta.sessionPath;
        this.meta.cwd = event.session?.cwd || this.meta.cwd;
        this.meta.prunerOn = event.session?.pruner_on;
        this.post({ type: "meta", meta: this.meta, busy: Boolean(this.activeRun) });
        break;

      case "turn_start":
        this.meta.turn = event.turn || this.meta.turn;
        this.meta.status = `Turn ${event.turn}`;
        this.addEvent(run.assistantId, {
          kind: "turn",
          title: `Turn ${event.turn}`,
          detail: "Started"
        });
        break;

      case "api_call":
        this.meta.status = "Calling model";
        this.post({ type: "meta", meta: this.meta, busy: true });
        break;

      case "tool_call":
        if (event.tool) {
          this.upsertToolEvent(run.assistantId, event.tool, "running");
        }
        break;

      case "tool_result":
        if (event.tool) {
          this.upsertToolEvent(run.assistantId, event.tool, "done");
        }
        break;

      case "tool_error":
        if (event.tool) {
          this.upsertToolEvent(run.assistantId, event.tool, "error", event.err);
        }
        break;

      case "prune_start":
        this.addEvent(run.assistantId, {
          kind: "prune",
          title: "Pruner",
          detail: event.prune ? `Checking ${compactCount(event.prune.before)} tokens` : "Checking context"
        });
        break;

      case "prune_end":
        this.addEvent(run.assistantId, {
          kind: "prune",
          title: "Pruner",
          detail: event.prune ? `${compactCount(event.prune.before)} to ${compactCount(event.prune.after)} tokens` : "Context pruned"
        });
        break;

      case "usage":
        if (event.usage) {
          this.meta.usage = {
            prompt: (this.meta.usage?.prompt || 0) + (event.usage.prompt_tokens || 0),
            completion: (this.meta.usage?.completion || 0) + (event.usage.completion_tokens || 0),
            lastPrompt: event.usage.prompt_tokens || 0,
            lastCompletion: event.usage.completion_tokens || 0
          };
          this.post({ type: "meta", meta: this.meta, busy: Boolean(this.activeRun) });
        }
        break;

      case "assistant_end":
        run.assistantEndText = event.text || run.assistantEndText;
        break;

      case "info":
        this.addEvent(run.assistantId, {
          kind: "info",
          title: "Info",
          detail: event.text || ""
        });
        break;

      case "error":
        this.addEvent(run.assistantId, {
          kind: "error",
          title: "Error",
          detail: event.err || event.text || ""
        });
        break;
    }
  }

  async finishRun(run, code, error) {
    if (this.activeRun !== run) {
      return;
    }

    clearTimeout(run.timeout);
    if (run.stderrCarry.trim()) {
      this.consumeRuntimeLines(run, "\n");
    }
    run.traceTail?.flush();
    run.traceTail?.close();

    const message = this.findMessage(run.assistantId);
    if (message && !message.content && run.assistantEndText) {
      message.content = run.assistantEndText;
      this.post({ type: "messageUpdate", message });
    }

    if (message) {
      message.content = trimTrailingNewline(message.content || "");
      message.status = code === 0 || run.killed ? "done" : "failed";
      this.lastResponse = message.content;
      this.post({ type: "messageUpdate", message });
    }

    if (error) {
      this.addEvent(run.assistantId, {
        kind: "error",
        title: "Process error",
        detail: error instanceof Error ? error.message : String(error)
      });
    } else if (run.killed) {
      this.addEvent(run.assistantId, {
        kind: "info",
        title: "Canceled",
        detail: "The Cortex process was interrupted."
      });
    } else if (code !== 0) {
      this.addEvent(run.assistantId, {
        kind: "error",
        title: "Exit",
        detail: `Cortex exited with code ${code}.`
      });
    }

    this.activeRun = undefined;
    this.meta.status = code === 0 || run.killed ? "Ready" : "Failed";
    this.meta.sessions = listSessions(this.effectiveEnv());
    this.post({ type: "meta", meta: this.meta, busy: false });
    this.persist();
  }

  appendAssistant(assistantId, text) {
    const message = this.findMessage(assistantId);
    if (!message) {
      return;
    }
    message.content += text;
    this.lastResponse = message.content;
    this.post({ type: "assistantDelta", id: assistantId, text });
  }

  addEvent(assistantId, event) {
    const message = this.findMessage(assistantId);
    if (!message) {
      return;
    }
    const normalized = {
      id: id("event"),
      at: new Date().toISOString(),
      ...event
    };
    message.events = [...(message.events || []), normalized];
    this.post({ type: "event", messageId: assistantId, event: normalized });
    this.persist();
  }

  upsertToolEvent(assistantId, tool, status, errorText) {
    const message = this.findMessage(assistantId);
    if (!message) {
      return;
    }

    const toolId = tool.id || `${tool.name}:${summarizeArgs(tool.name, tool.args)}`;
    const events = message.events || [];
    let event = events.find((item) => item.kind === "tool" && item.toolId === toolId);

    if (!event) {
      event = {
        id: id("tool"),
        kind: "tool",
        toolId,
        title: tool.name || "tool",
        subject: summarizeArgs(tool.name, tool.args),
        status: "running",
        at: new Date().toISOString()
      };
      events.push(event);
    }

    event.status = status;
    event.detail = errorText || previewToolResult(tool.result);
    event.subject = event.subject || summarizeArgs(tool.name, tool.args);
    message.events = events;
    this.post({ type: "messageUpdate", message });
    this.persist();
  }

  findMessage(idToFind) {
    return this.messages.find((message) => message.id === idToFind);
  }

  cancelActive() {
    if (!this.activeRun) {
      return;
    }

    const run = this.activeRun;
    run.killed = true;
    this.meta.status = "Canceling";
    this.post({ type: "meta", meta: this.meta, busy: true });
    run.child.kill("SIGINT");
    setTimeout(() => {
      if (this.activeRun === run) {
        run.child.kill("SIGKILL");
      }
    }, 3000);
  }

  newChat() {
    this.messages = [];
    this.lastResponse = "";
    const env = this.effectiveEnv();
    const dataDir = env.AXON_DATA_DIR || (env.XDG_DATA_HOME ? path.join(env.XDG_DATA_HOME, "agent") : path.join(os.homedir(), ".local", "share", "agent"));
    const name = path.basename(this.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "cortex";
    this.sessionOverride = path.join(dataDir, "sessions", `${name}-${crypto.randomBytes(6).toString("hex")}.json`);
    this.meta.sessionOverride = this.sessionOverride;
    this.meta.sessionPath = this.sessionOverride;
    this.meta.sessionTitle = "New chat";
    this.meta.sessionMode = "Selected";
    this.meta.status = "Ready";
    this.persist();
    this.hydrate();
  }

  async openTrace() {
    await openPath(this.lastTracePath || this.meta.tracePath, "No Cortex trace yet.");
  }

  // openCostmap renders the cost/time heatmap from a saved trace — the same
  // file /trace opens raw. No trace yet means nothing to map.
  async openCostmap(tracePath) {
    const path = tracePath || this.lastTracePath || this.meta.tracePath;
    if (!path || !fs.existsSync(path)) {
      this.localNotice("No Cortex trace yet - run a turn first.");
      return;
    }
    let map;
    try {
      map = buildCostMap(path);
    } catch (error) {
      this.localNotice(`Cost map failed to read the trace: ${error.message}`);
      return;
    }
    this.post({ type: "costmap", map });
  }

  async openSession() {
    await openPath(this.sessionOverride || this.meta.sessionPath || this.lastSessionPath, "No Cortex session yet.");
  }

  selectSession(sessionPath) {
    this.sessionOverride = sessionPath || "";
    this.meta.sessionOverride = this.sessionOverride;
    this.meta.sessionPath = this.sessionOverride || this.lastSessionPath || "";
    this.meta.sessionMode = this.sessionOverride ? "Selected" : "Workspace";
    this.meta.sessions = listSessions(this.effectiveEnv());
    if (this.sessionOverride && fs.existsSync(this.sessionOverride)) {
      this.loadSession(this.sessionOverride);
    } else {
      this.messages = [];
    }
    this.persist();
    this.hydrate();
  }

  loadSession(sessionPath) {
    const loaded = readSessionHistory(sessionPath);
    this.messages = loaded.messages;
    this.lastSessionPath = sessionPath;
    this.meta.sessionPath = sessionPath;
    this.meta.sessionTitle = loaded.title;
    this.meta.cwd = loaded.cwd || this.cwd();
    this.meta.turn = loaded.turn;
    this.meta.status = "Ready";
  }

  async openConfig() {
    const paths = readCortexConfigSummary(this.cwd()).paths;
    if (!paths.length) {
      vscode.window.showInformationMessage("No Cortex config file found.");
      return;
    }
    await openPath(paths[paths.length - 1], "No Cortex config file found.");
  }

  openTerminal() {
    const executable = resolveExecutable(vscode.workspace.getConfiguration("cortex").get("executablePath", "cortex"));
    const terminal = vscode.window.createTerminal({
      name: "Cortex",
      cwd: this.cwd(),
      env: this.effectiveEnv()
    });
    terminal.show();
    terminal.sendText(shellQuote(executable));
  }

  cwd() {
    return vscode.workspace.workspaceFolders?.[0]?.uri.fsPath || process.cwd();
  }

  effectiveEnv() {
    const config = vscode.workspace.getConfiguration("cortex");
    const env = { ...process.env };
    const axonDataDir = expandHome(config.get("axonDataDir", ""));
    const settingSessionPath = expandHome(config.get("sessionPath", ""));

    if (axonDataDir) {
      env.AXON_DATA_DIR = axonDataDir;
    }
    if (settingSessionPath) {
      env.AXON_SESSION_PATH = settingSessionPath;
    }
    if (this.sessionOverride) {
      env.AXON_SESSION_PATH = this.sessionOverride;
    }

    return env;
  }

  handleLocalCommand(prompt) {
    if (!prompt.startsWith("/") || prompt.startsWith("//")) {
      return false;
    }

    const [name] = prompt.split(/\s+/, 1);
    const command = name.toLowerCase();

    if (command === "/help" || command === "/h" || command === "/?") {
      this.localNotice(`/new             clear the VS Code transcript
/undo            open Cortex TUI for byte-for-byte undo
/cd <path>       open Cortex TUI for cwd changes
/pwd             show the workspace cwd
/session         show the current Axon session path
/model           open Cortex TUI for model selection
/pruner          open Cortex TUI for pruner selection
/switch          open Cortex TUI for session switching
/trace           open the last Cortex trace
/cost            cost and time heatmap for the last trace
/config          open Cortex config
/tui             open interactive Cortex
/clear           clear this VS Code transcript`);
      return true;
    }

    if (command === "/new" || command === "/clear") {
      this.newChat();
      return true;
    }

    if (command === "/pwd") {
      this.localNotice(this.cwd());
      return true;
    }

    if (command === "/session") {
      this.localNotice(this.lastSessionPath || this.meta.sessionPath || "No Cortex session has been emitted yet.");
      return true;
    }

    if (command === "/trace") {
      this.openTrace();
      return true;
    }

    if (command === "/cost") {
      this.openCostmap(prompt.slice("/cost".length).trim());
      return true;
    }

    if (command === "/config") {
      this.openConfig();
      return true;
    }

    if (command === "/tui" || command === "/undo" || command === "/cd" || command === "/model" || command === "/pruner" || command === "/switch" || command === "/quit" || command === "/q" || command === "/exit") {
      this.openTerminal();
      return true;
    }

    this.localNotice(`unknown command ${command} - try /help`);
    return true;
  }

  localNotice(content) {
    const message = {
      id: id("notice"),
      role: "assistant",
      content,
      events: [{ id: id("event"), kind: "info", title: "Cortex", detail: "local command", at: new Date().toISOString() }],
      createdAt: new Date().toISOString(),
      status: "done"
    };
    this.messages.push(message);
    this.post({ type: "message", message });
    this.persist();
  }
}

class CortexViewProvider {
  constructor(extensionUri, controller) {
    this.extensionUri = extensionUri;
    this.controller = controller;
    this.views = new Set();
  }

  resolveWebviewView(webviewView) {
    this.views.add(webviewView);
    webviewView.onDidDispose(() => this.views.delete(webviewView));
    webviewView.webview.options = { enableScripts: true };
    webviewView.webview.html = this.html(webviewView.webview);

    webviewView.webview.onDidReceiveMessage(async (message) => {
      switch (message.type) {
        case "ready":
          this.controller.hydrate();
          break;
        case "ask":
          await this.controller.run(message.prompt);
          break;
        case "cancel":
          this.controller.cancelActive();
          break;
        case "newChat":
          this.controller.newChat();
          break;
        case "openTrace":
          await this.controller.openTrace();
          break;
        case "openSession":
          await this.controller.openSession();
          break;
        case "openConfig":
          await this.controller.openConfig();
          break;
        case "openTerminal":
          this.controller.openTerminal();
          break;
        case "selectSession":
          this.controller.selectSession(message.path || "");
          break;
        case "openCostmap":
          await this.controller.openCostmap(message.tracePath || "");
          break;
      }
    });
  }

  post(message) {
    for (const view of this.views) {
      view.webview.postMessage(message);
    }
  }

  html(webview) {
    const nonce = getNonce();
    return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ${webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}';">
  <title>Cortex</title>
  <style>
    :root {
      color-scheme: light dark;
      --bg: var(--vscode-sideBar-background);
      --fg: var(--vscode-foreground);
      --muted: var(--vscode-descriptionForeground);
      --line: color-mix(in srgb, var(--vscode-panel-border) 78%, transparent);
      --panel: color-mix(in srgb, var(--vscode-editor-background) 88%, var(--vscode-sideBar-background));
      --raised: color-mix(in srgb, var(--vscode-list-hoverBackground) 72%, var(--vscode-editor-background));
      --input: var(--vscode-input-background);
      --accent: var(--vscode-focusBorder);
      --good: var(--vscode-testing-iconPassed);
      --bad: var(--vscode-testing-iconFailed);
      --warn: var(--vscode-testing-iconQueued);
      --shadow: rgba(0, 0, 0, .18);
    }

    * { box-sizing: border-box; }

    body {
      margin: 0;
      color: var(--fg);
      background:
        linear-gradient(180deg, color-mix(in srgb, var(--bg) 86%, black) 0, var(--bg) 170px),
        var(--bg);
      font-family: var(--vscode-font-family);
      font-size: var(--vscode-font-size);
    }

    button, textarea { font: inherit; }

    button {
      height: 30px;
      padding: 0 10px;
      border: 1px solid var(--line);
      border-radius: 6px;
      color: var(--fg);
      background: var(--raised);
      cursor: pointer;
    }

    button:hover {
      border-color: var(--accent);
      background: color-mix(in srgb, var(--raised) 78%, var(--accent));
    }

    button:disabled {
      opacity: .45;
      cursor: default;
    }

    button.ghost {
      background: transparent;
    }

    button.secondary {
      height: 28px;
      color: var(--muted);
      background: transparent;
    }

    button.secondary:hover {
      color: var(--fg);
      background: var(--raised);
    }

    .shell {
      display: grid;
      grid-template-rows: auto 1fr auto;
      height: 100vh;
      min-width: 250px;
    }

    header {
      padding: 10px 12px;
      border-bottom: 1px solid var(--line);
      background: color-mix(in srgb, var(--bg) 92%, black);
      z-index: 2;
    }

    .top {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      align-items: center;
      gap: 10px;
    }

    .brand {
      min-width: 0;
      display: grid;
      grid-template-columns: auto minmax(0, 1fr);
      align-items: center;
      gap: 9px;
      font-weight: 700;
      letter-spacing: 0;
    }

    .brand::after {
      content: "axon runtime";
      display: block;
      grid-column: 2;
      margin-top: -2px;
      color: var(--muted);
      font-size: 10px;
      font-weight: 500;
      text-transform: uppercase;
    }

    .dot {
      width: 9px;
      height: 9px;
      grid-row: span 2;
      border-radius: 50%;
      background: var(--good);
      box-shadow: 0 0 0 4px color-mix(in srgb, var(--good) 16%, transparent);
    }

    .dot.busy {
      background: var(--warn);
      box-shadow: 0 0 0 4px color-mix(in srgb, var(--warn) 18%, transparent);
      animation: pulse 1.1s ease-in-out infinite;
    }

    .dot.failed {
      background: var(--bad);
      box-shadow: 0 0 0 4px color-mix(in srgb, var(--bad) 18%, transparent);
    }

    @keyframes pulse {
      0%, 100% { transform: scale(1); }
      50% { transform: scale(1.35); }
    }

    .actions {
      display: flex;
      gap: 6px;
    }

    .status {
      margin-top: 8px;
      padding-left: 18px;
      color: var(--muted);
      font-size: 12px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .facts {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 6px;
      margin-top: 10px;
    }

    .chip {
      min-width: 0;
      padding: 5px 7px;
      border: 1px solid var(--line);
      border-radius: 6px;
      color: var(--muted);
      background: color-mix(in srgb, var(--panel) 76%, transparent);
      font-family: var(--vscode-editor-font-family);
      font-size: 11px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .workbench {
      min-height: 0;
      display: grid;
      grid-template-rows: auto 1fr;
      overflow: hidden;
      background: var(--bg);
    }

    .sessions {
      display: grid;
      gap: 6px;
      max-height: 172px;
      overflow: auto;
      padding: 10px 12px;
      border-bottom: 1px solid var(--line);
      background: color-mix(in srgb, var(--bg) 96%, var(--panel));
    }

    .session-row {
      width: 100%;
      height: auto;
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 8px;
      align-items: center;
      padding: 7px 8px;
      border-color: transparent;
      color: var(--muted);
      background: transparent;
      text-align: left;
    }

    .session-row:hover,
    .session-row.active {
      border-color: var(--line);
      background: var(--raised);
      color: var(--fg);
    }

    .session-main {
      min-width: 0;
      display: grid;
      gap: 2px;
    }

    .session-title {
      min-width: 0;
      color: var(--fg);
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      font-weight: 650;
    }

    .session-sub {
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      font-size: 11px;
    }

    .session-turn {
      color: var(--muted);
      font-family: var(--vscode-editor-font-family);
      font-size: 11px;
    }

    .command-strip {
      display: flex;
      gap: 6px;
      overflow: auto;
      padding-bottom: 2px;
    }

    .command-strip button {
      flex: 0 0 auto;
      height: 26px;
      padding: 0 8px;
      font-family: var(--vscode-editor-font-family);
      font-size: 11px;
    }

    .transcript {
      min-width: 0;
      overflow: auto;
      padding: 14px 14px 18px;
      scroll-behavior: smooth;
      background: var(--bg);
    }

    .empty {
      max-width: 760px;
      display: grid;
      gap: 12px;
      margin: 0 auto;
      padding: 8px 0;
      color: var(--muted);
    }

    .empty::before {
      content: "Cortex";
      display: block;
      color: var(--fg);
      font-size: 14px;
      font-weight: 750;
    }

    .start-panel {
      border: 1px solid var(--line);
      border-radius: 8px;
      background: color-mix(in srgb, var(--panel) 92%, transparent);
      overflow: hidden;
    }

    .start-row {
      display: grid;
      grid-template-columns: 92px minmax(0, 1fr) auto;
      gap: 10px;
      align-items: center;
      min-height: 42px;
      padding: 10px 12px;
      border-bottom: 1px solid var(--line);
    }

    .start-row:last-child {
      border-bottom: 0;
    }

    .start-key {
      color: var(--fg);
      font-family: var(--vscode-editor-font-family);
      font-size: 12px;
      font-weight: 700;
    }

    .start-value {
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      font-size: 12px;
    }

    .start-row button {
      height: 26px;
      padding: 0 8px;
      font-size: 11px;
    }

    .message {
      position: relative;
      max-width: 900px;
      margin: 0 0 18px;
      padding-left: 0;
      border-left: 0;
    }

    .message::before {
      display: none;
    }

    .message.user::before {
      background: var(--fg);
    }

    .message-head {
      display: flex;
      justify-content: space-between;
      gap: 10px;
      margin-bottom: 7px;
      color: var(--muted);
      font-size: 11px;
      text-transform: uppercase;
    }

    .role {
      color: var(--fg);
      font-weight: 700;
    }

    .bubble {
      padding: 0;
      border: 0;
      border-radius: 0;
      background: transparent;
      line-height: 1.48;
      overflow-wrap: anywhere;
    }

    .message.user .bubble {
      padding: 10px 12px;
      border: 1px solid var(--line);
      border-radius: 8px;
      background: color-mix(in srgb, var(--input) 85%, var(--bg));
    }

    .content { white-space: pre-wrap; }
    .content p { margin: 0 0 9px; }
    .content p:last-child { margin-bottom: 0; }

    .content pre {
      margin: 9px 0;
      padding: 10px;
      max-width: 100%;
      overflow: auto;
      border: 1px solid var(--line);
      border-radius: 6px;
      background: var(--vscode-textCodeBlock-background);
      white-space: pre;
    }

    .content code {
      font-family: var(--vscode-editor-font-family);
      font-size: var(--vscode-editor-font-size);
    }

    .events {
      display: grid;
      gap: 7px;
      margin-bottom: 10px;
    }

    .event {
      display: grid;
      grid-template-columns: auto minmax(0, 1fr) auto;
      align-items: center;
      gap: 8px;
      padding: 7px 9px;
      border: 1px solid var(--line);
      border-radius: 6px;
      background: color-mix(in srgb, var(--raised) 84%, transparent);
      color: var(--muted);
      font-size: 12px;
      overflow: hidden;
    }

    .event .mark {
      width: 8px;
      height: 8px;
      border-radius: 2px;
      background: var(--accent);
    }

    .event.tool.running .mark,
    .event.turn .mark {
      background: var(--warn);
      animation: pulse 1.1s ease-in-out infinite;
    }

    .event.tool.done .mark { background: var(--good); }
    .event.error .mark,
    .event.tool.error .mark { background: var(--bad); }

    .event-title {
      color: var(--fg);
      font-family: var(--vscode-editor-font-family);
      font-weight: 650;
    }

    .event-main,
    .event-detail {
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    footer {
      padding: 10px 12px;
      border-top: 1px solid var(--line);
      background: color-mix(in srgb, var(--bg) 94%, black);
      z-index: 2;
    }

    .composer {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 8px;
      align-items: end;
      padding: 8px;
      border: 1px solid color-mix(in srgb, var(--accent) 42%, var(--line));
      border-radius: 8px;
      background: color-mix(in srgb, var(--input) 92%, var(--bg));
    }

    textarea {
      width: 100%;
      min-height: 46px;
      max-height: 150px;
      resize: vertical;
      padding: 3px;
      color: var(--vscode-input-foreground);
      background: transparent;
      border: 0;
      outline: 0;
      line-height: 1.45;
    }

    textarea::placeholder {
      color: var(--muted);
    }

    textarea:focus,
    button:focus-visible {
      outline: 1px solid var(--accent);
      outline-offset: 2px;
    }

    .composer-row {
      display: grid;
      grid-template-rows: auto auto;
      gap: 6px;
      align-items: center;
    }

    .hint {
      min-width: 0;
      color: var(--muted);
      font-size: 11px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .mini-actions {
      display: grid;
      grid-template-columns: repeat(2, 76px);
      gap: 6px;
    }

    .mini-actions button {
      padding-left: 4px;
      padding-right: 4px;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    @media (max-width: 720px) {
      .composer {
        grid-template-columns: minmax(0, 1fr);
      }

      .composer-row {
        grid-template-columns: minmax(0, 1fr);
      }

      .mini-actions {
        grid-template-columns: repeat(4, minmax(0, 1fr));
      }
    }

    /* Codex-shaped application surface. */
    body { background: var(--vscode-editor-background); }
    .shell { grid-template-rows: 42px minmax(0, 1fr) auto; background: var(--vscode-editor-background); }
    header {
      display: flex;
      align-items: center;
      padding: 0 8px;
      background: var(--vscode-editor-background);
    }
    .top { width: 100%; grid-template-columns: 30px minmax(0, 1fr) auto; gap: 4px; }
    .brand { display: block; padding: 0 4px; font-weight: 500; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .brand::after, .dot, header > .status, header > .facts { display: none; }
    .actions { gap: 2px; }
    .icon-button {
      width: 30px;
      min-width: 30px;
      height: 30px;
      padding: 0;
      border-color: transparent;
      background: transparent;
      color: var(--muted);
      font-size: 17px;
    }
    .icon-button:hover { border-color: transparent; color: var(--fg); background: var(--vscode-toolbar-hoverBackground); }
    .workbench { display: block; position: relative; background: var(--vscode-editor-background); }
    .sessions, .transcript, .costmap { position: absolute; inset: 0; }
    .sessions {
      max-height: none;
      padding: 14px 10px 24px;
      border: 0;
      background: var(--vscode-editor-background);
    }
    .sessions.hidden, .transcript.hidden { display: none; }
    .sessions-heading { padding: 4px 8px 12px; font-size: 20px; font-weight: 600; }
    .command-strip { padding: 0 4px 14px; border-bottom: 1px solid var(--line); }
    .command-strip button { border: 0; background: transparent; color: var(--vscode-textLink-foreground); }
    .session-row { padding: 9px 8px; border: 0; border-radius: 5px; }
    .session-row:hover, .session-row.active { border: 0; background: var(--vscode-list-hoverBackground); }
    .session-row.active { background: var(--vscode-list-activeSelectionBackground); color: var(--vscode-list-activeSelectionForeground); }
    .session-title { font-size: 13px; font-weight: 450; }
    .session-sub { opacity: .72; }
    .transcript { padding: 8px max(14px, calc((100% - 780px) / 2)) 36px; }
    .message { padding: 12px 0; }
    .message-head { margin-bottom: 7px; padding: 0 2px; }
    .message-head .role { font-weight: 600; }
    .message.user { display: flex; flex-direction: column; align-items: flex-end; }
    .message.user .message-head { display: none; }
    .message.user .bubble {
      width: min(86%, 660px);
      padding: 10px 12px;
      border-radius: 8px;
      background: var(--vscode-input-background);
    }
    .message.assistant .bubble { padding: 0 2px; }
    .content { line-height: 1.55; }
    .content p { white-space: pre-wrap; }
    .events { margin: 2px 0 12px; border: 1px solid var(--line); border-radius: 7px; overflow: hidden; }
    .event { min-height: 32px; padding: 6px 9px; border-top: 1px solid var(--line); background: color-mix(in srgb, var(--panel) 62%, transparent); }
    .event:first-child { border-top: 0; }
    .event .mark { width: 6px; height: 6px; }
    .empty { align-items: center; }
    .start-panel { width: min(100%, 580px); border: 0; background: transparent; }
    .start-row { border: 0; }
    footer {
      padding: 8px max(12px, calc((100% - 810px) / 2)) 12px;
      border: 0;
      background: linear-gradient(180deg, transparent, var(--vscode-editor-background) 22%);
    }
    .composer {
      display: block;
      padding: 10px 11px 8px;
      border-color: var(--line);
      border-radius: 8px;
      background: var(--vscode-input-background);
      box-shadow: 0 6px 20px var(--shadow);
    }
    textarea { min-height: 50px; max-height: 180px; padding: 2px 3px 8px; resize: none; }
    .composer-row { display: flex; justify-content: space-between; gap: 8px; }
    .composer-context { min-width: 0; color: var(--muted); font-size: 11px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .send-button { width: 28px; min-width: 28px; height: 28px; padding: 0; border: 0; border-radius: 50%; background: var(--vscode-button-background); color: var(--vscode-button-foreground); font-size: 17px; }
    .send-button:hover { background: var(--vscode-button-hoverBackground); }
    .send-button.stop { background: var(--vscode-button-secondaryBackground); }

    /* ----- cost & time map ----- */
    .costmap {
      position: absolute;
      inset: 0;
      overflow: auto;
      padding: 12px max(14px, calc((100% - 780px) / 2)) 30px;
      background: var(--vscode-editor-background);
    }
    .costmap.hidden, .costmap .hidden { display: none; }
    .costmap-head { display: grid; gap: 8px; margin-bottom: 12px; }
    .costmap-title { color: var(--fg); font-weight: 650; font-size: 13px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .costmap-metrics { display: flex; gap: 6px; align-items: center; flex-wrap: wrap; }
    .costmap-metrics button.on { border-color: var(--accent); color: var(--fg); }
    .costmap-heavy-hint { color: var(--warn); font-size: 11px; }
    .costmap-grid { display: flex; flex-wrap: wrap; gap: 6px; margin: 8px 0 6px; }
    .costmap-cell {
      width: 64px;
      height: 54px;
      display: grid;
      grid-template-rows: auto auto;
      justify-items: center;
      align-content: center;
      gap: 2px;
      padding: 4px 6px;
      border: 1px solid var(--line);
      border-radius: 7px;
      color: var(--fg);
      font-family: var(--vscode-editor-font-family);
      cursor: pointer;
    }
    .costmap-cell:hover { border-color: var(--accent); }
    .costmap-cell.sel { outline: 2px solid var(--accent); outline-offset: 1px; }
    .costmap-cell.heavy { box-shadow: 0 0 0 2px color-mix(in srgb, var(--warn) 55%, transparent); }
    .costmap-num { font-size: 10px; color: var(--muted); }
    .costmap-val { font-size: 11px; font-weight: 650; }
    .costmap-legend { margin: 4px 0 14px; color: var(--muted); font-size: 11px; }
    .costmap-empty { padding: 24px 0; color: var(--muted); font-size: 12px; }
    .costmap-sub { margin: 10px 0 6px; color: var(--fg); font-weight: 650; font-size: 12px; }
    .costmap-subsub { margin: 10px 0 4px; color: var(--muted); font-size: 11px; text-transform: uppercase; }
    .costmap-row { padding: 3px 0; color: var(--fg); font-family: var(--vscode-editor-font-family); font-size: 11px; overflow-wrap: anywhere; }
    .costmap-rowsub { color: var(--muted); padding-left: 14px; }
    .costmap-causes, .costmap-calls { padding: 6px 10px; border: 1px solid var(--line); border-radius: 7px; background: color-mix(in srgb, var(--panel) 62%, transparent); margin-bottom: 12px; }
    :root {
      --cell0: color-mix(in srgb, var(--panel) 92%, transparent);
      --cell1: color-mix(in srgb, var(--good) 22%, var(--panel));
      --cell2: color-mix(in srgb, var(--good) 45%, var(--panel));
      --cell3: color-mix(in srgb, var(--warn) 55%, var(--panel));
      --cell4: color-mix(in srgb, var(--bad) 65%, var(--panel));
    }
  </style>
</head>
<body>
  <div class="shell">
    <header>
      <div class="top">
        <button id="chats" class="icon-button" title="Chats">&#8592;</button>
        <div id="threadTitle" class="brand">Cortex</div>
        <div class="actions">
          <button id="newChat" class="icon-button" title="New chat">+</button>
          <button id="terminal" class="icon-button" title="Open Cortex TUI">&#8250;_</button>
        </div>
      </div>
      <div id="status" class="status">Ready</div>
      <div id="facts" class="facts"></div>
    </header>

    <main class="workbench">
      <section id="sessions" class="sessions"></section>
      <section id="messages" class="transcript"></section>
      <section id="costmap" class="costmap hidden"></section>
    </main>

    <footer>
      <div class="composer">
        <textarea id="prompt" placeholder="Message Cortex"></textarea>
        <div class="composer-row">
          <span id="composerContext" class="composer-context">Work locally</span>
          <button id="send" class="send-button" title="Send">&#8593;</button>
          <button id="stop" class="send-button stop" title="Stop">&#9632;</button>
        </div>
      </div>
    </footer>
  </div>

  <script nonce="${nonce}">
    const vscode = acquireVsCodeApi();
    const els = {
      status: document.getElementById("status"),
      facts: document.getElementById("facts"),
      messages: document.getElementById("messages"),
      sessions: document.getElementById("sessions"),
      costmap: document.getElementById("costmap"),
      threadTitle: document.getElementById("threadTitle"),
      composerContext: document.getElementById("composerContext"),
      prompt: document.getElementById("prompt"),
      send: document.getElementById("send"),
      stop: document.getElementById("stop")
    };

    let state = { messages: [], busy: false, meta: {} };
    let renderQueued = false;
    let showSessions = false;
    let showCostmap = false;
    let costMap = null;
    let costMapSel = null;
    let costMetric = "cost"; // "cost" | "time"

    function post(type, payload = {}) {
      vscode.postMessage({ type, ...payload });
    }

    function send() {
      const prompt = els.prompt.value.trim();
      if (!prompt || state.busy) return;
      post("ask", { prompt });
      els.prompt.value = "";
    }

    document.getElementById("send").addEventListener("click", send);
    document.getElementById("stop").addEventListener("click", () => post("cancel"));
    document.getElementById("chats").addEventListener("click", () => {
      showCostmap = false;
      showSessions = true;
      scheduleRender();
    });
    document.getElementById("newChat").addEventListener("click", () => {
      showCostmap = false;
      showSessions = false;
      post("newChat");
      els.prompt.focus();
    });
    document.getElementById("terminal").addEventListener("click", () => post("openTerminal"));
    function runCommandButton(event) {
      const button = event.target.closest("button[data-command]");
      if (!button) return;
      const command = button.dataset.command;
      if (command === "/trace") return post("openTrace");
      if (command === "/session") return post("openSession");
      if (command === "/config") return post("openConfig");
      if (command === "/tui") return post("openTerminal");
      post("ask", { prompt: command });
    }

    els.messages.addEventListener("click", runCommandButton);
    els.sessions.addEventListener("click", (event) => {
      const sessionButton = event.target.closest("button[data-session-path]");
      if (sessionButton) {
        showSessions = false;
        post("selectSession", { path: sessionButton.dataset.sessionPath || "" });
        return;
      }
      runCommandButton(event);
    });

    els.prompt.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        send();
      }
    });

    window.addEventListener("message", (event) => {
      const msg = event.data;
      if (msg.type === "hydrate") {
        state = msg.state;
        scheduleRender();
      }
      if (msg.type === "message") {
        state.messages.push(msg.message);
        scheduleRender();
      }
      if (msg.type === "assistantDelta") {
        const found = state.messages.find((message) => message.id === msg.id);
        if (found) found.content += msg.text;
        scheduleRender();
      }
      if (msg.type === "event") {
        const found = state.messages.find((message) => message.id === msg.messageId);
        if (found) found.events = [...(found.events || []), msg.event];
        scheduleRender();
      }
      if (msg.type === "messageUpdate") {
        const index = state.messages.findIndex((message) => message.id === msg.message.id);
        if (index >= 0) state.messages[index] = msg.message;
        scheduleRender();
      }
      if (msg.type === "meta") {
        state.meta = msg.meta || state.meta;
        state.busy = Boolean(msg.busy);
        scheduleRender();
      }
      if (msg.type === "costmap") {
        costMap = msg.map || null;
        costMapSel = null;
        costMetric = "cost";
        showCostmap = Boolean(costMap);
        showSessions = false;
        scheduleRender();
      }
    });

    function scheduleRender() {
      if (renderQueued) return;
      renderQueued = true;
      requestAnimationFrame(() => {
        renderQueued = false;
        render();
      });
    }

    function render() {
      renderHeader();
      renderSessions();
      renderMessages();
      renderCostmap();
      els.sessions.classList.toggle("hidden", !showSessions);
      els.messages.classList.toggle("hidden", showSessions || showCostmap);
      els.costmap.classList.toggle("hidden", !showCostmap);
      document.querySelector("footer").style.display = showSessions || showCostmap ? "none" : "block";
      els.send.disabled = state.busy;
      els.stop.disabled = !state.busy;
      els.send.style.display = state.busy ? "none" : "block";
      els.stop.style.display = state.busy ? "block" : "none";
    }

    function renderHeader() {
      const meta = state.meta || {};
      els.threadTitle.textContent = showCostmap ? "Cost & time" : (showSessions ? "Chats" : (meta.sessionTitle || "Cortex"));
      els.status.textContent = [
        meta.status || "Ready",
        meta.sessionMode ? meta.sessionMode + " session" : "",
        meta.cwd || ""
      ].filter(Boolean).join(" · ");
      els.composerContext.textContent = [
        state.busy ? "Cortex is working" : "Work locally",
        meta.model || "",
        meta.sessionMode === "Selected" ? "session pinned" : ""
      ].filter(Boolean).join(" · ");

      const facts = [];
      if (meta.version) facts.push(meta.version.replace(/^cortex\\s+/, ""));
      if (meta.model) facts.push(meta.model);
      if (meta.pruner) facts.push("pruner " + meta.pruner);
      if (meta.turn) facts.push("turn " + meta.turn);
      if (meta.usage && meta.usage.lastPrompt) facts.push("ctx " + meta.usage.lastPrompt);
      if (meta.usage && (meta.usage.prompt || meta.usage.completion)) {
        facts.push((meta.usage.prompt || 0) + "↑ " + (meta.usage.completion || 0) + "↓");
      }

      els.facts.replaceChildren(...facts.map((fact) => {
        const el = document.createElement("span");
        el.className = "chip";
        el.textContent = fact;
        return el;
      }));
    }

    function renderMessages() {
      if (!state.messages.length) {
        const empty = document.createElement("div");
        empty.className = "empty";
        const panel = document.createElement("div");
        panel.className = "start-panel";
        [
          ["cwd", (state.meta && state.meta.cwd) || "workspace", "/pwd"],
          ["session", (state.meta && state.meta.sessionPath) || "waiting for Axon", "/session"],
          ["trace", (state.meta && state.meta.tracePath) || "created on first turn", "/trace"],
          ["cost", "where the money and minutes went", "/cost"],
          ["tui", "use for /undo /cd /model /pruner /switch", "/tui"]
        ].forEach(([key, value, command]) => {
          const row = document.createElement("div");
          row.className = "start-row";
          const k = document.createElement("div");
          k.className = "start-key";
          k.textContent = key;
          const v = document.createElement("div");
          v.className = "start-value";
          v.textContent = value;
          const b = document.createElement("button");
          b.className = "secondary";
          b.dataset.command = command;
          b.textContent = command;
          row.append(k, v, b);
          panel.append(row);
        });
        empty.append(panel);
        els.messages.replaceChildren(empty);
        return;
      }

      const atBottom = els.messages.scrollTop + els.messages.clientHeight >= els.messages.scrollHeight - 40;
      const nodes = state.messages.map(renderMessage);
      els.messages.replaceChildren(...nodes);
      if (atBottom) els.messages.scrollTop = els.messages.scrollHeight;
    }

    // ----- cost & time map ------------------------------------------------

    function costValue(turn) {
      return costMetric === "cost" ? turn.cost : turn.spanMS / 1000;
    }

    function costColor(value, max) {
      if (!max || value <= 0) return "var(--cell0)";
      const t = Math.min(1, Math.sqrt(value / max));
      if (t < 0.25) return "var(--cell1)";
      if (t < 0.5) return "var(--cell2)";
      if (t < 0.75) return "var(--cell3)";
      return "var(--cell4)";
    }

    function fmtCost(value) {
      if (value >= 1) return "$" + value.toFixed(2);
      if (value >= 0.01) return "$" + value.toFixed(3);
      return "$" + value.toFixed(4);
    }

    function fmtMS(ms) {
      if (!ms || ms < 1000) return Math.round(ms || 0) + "ms";
      if (ms < 60000) return (ms / 1000).toFixed(1) + "s";
      const minutes = Math.floor(ms / 60000);
      return minutes + "m " + Math.round((ms % 60000) / 1000) + "s";
    }

    function fmtBytes(bytes) {
      if (bytes >= 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(1) + "MB";
      if (bytes >= 1024) return (bytes / 1024).toFixed(1) + "KB";
      return bytes + "B";
    }

    function renderCostmap() {
      if (!showCostmap || !costMap) {
        els.costmap.replaceChildren();
        return;
      }
      const turns = costMap.turns || [];
      const root = document.createDocumentFragment();

      const head = document.createElement("div");
      head.className = "costmap-head";
      const title = document.createElement("div");
      title.className = "costmap-title";
      const total = costMap.totals || {};
      title.textContent = fmtCost(total.cost || 0) + " · " + (total.promptTokens || 0) + "↑ " + (total.completionTokens || 0) + "↓ · model " + fmtMS(total.modelMS || 0) + " · tools " + fmtMS(total.toolMS || 0);
      const back = document.createElement("button");
      back.className = "secondary";
      back.textContent = "← transcript";
      back.addEventListener("click", () => {
        showCostmap = false;
        scheduleRender();
      });
      head.append(title, back);

      const metricRow = document.createElement("div");
      metricRow.className = "costmap-metrics";
      for (const [name, label] of [["cost", "Cost"], ["time", "Time"]]) {
        const button = document.createElement("button");
        button.className = "secondary" + (costMetric === name ? " on" : "");
        button.textContent = label;
        button.addEventListener("click", () => {
          costMetric = name;
          costMapSel = null;
          scheduleRender();
        });
        metricRow.append(button);
      }
      if ((costMap.heaviest || []).length) {
        const heavy = document.createElement("span");
        heavy.className = "costmap-heavy-hint";
        heavy.textContent = "⚑ outlier turns " + costMap.heaviest.join(", ");
        metricRow.append(heavy);
      }
      head.append(metricRow);
      root.append(head);

      if (!turns.length) {
        const empty = document.createElement("div");
        empty.className = "costmap-empty";
        empty.textContent = "No turns recorded in this trace yet.";
        root.append(empty);
        els.costmap.replaceChildren(root);
        return;
      }

      const max = Math.max(...turns.map(costValue), 0);
      const grid = document.createElement("div");
      grid.className = "costmap-grid";
      for (const turn of turns) {
        const cell = document.createElement("button");
        const value = costValue(turn);
        cell.className = "costmap-cell" + (turn.heavy ? " heavy" : "") + (costMapSel && costMapSel.turn === turn.turn ? " sel" : "");
        cell.style.background = costColor(value, max);
        cell.title = "turn " + turn.turn + " — " + fmtCost(turn.cost) + " · " + turn.promptTokens + "↑ " + turn.completionTokens + "↓ · " + fmtMS(turn.spanMS) + (turn.heavy ? " · outlier" : "");
        const num = document.createElement("span");
        num.className = "costmap-num";
        num.textContent = turn.turn;
        const val = document.createElement("span");
        val.className = "costmap-val";
        val.textContent = costMetric === "cost" ? fmtCost(value) : fmtMS(turn.spanMS);
        cell.append(num, val);
        cell.addEventListener("click", () => {
          costMapSel = costMapSel && costMapSel.turn === turn.turn ? null : turn;
          scheduleRender();
        });
        grid.append(cell);
      }
      root.append(grid);

      const legend = document.createElement("div");
      legend.className = "costmap-legend";
      legend.textContent = "light → dark = " + (costMetric === "cost" ? "cost per turn" : "wall time per turn") + " · click a cell for what caused it";      root.append(legend);

      if (costMapSel) {
        root.append(renderTurnDetail(costMap.turns.find((turn) => turn.turn === costMapSel.turn)));
      } else if ((costMap.topCauses || []).length) {
        const causesBlock = document.createElement("div");
        causesBlock.className = "costmap-causes";
        const heading = document.createElement("div");
        heading.className = "costmap-sub";
        heading.textContent = "Top causes across the run";
        causesBlock.append(heading);
        for (const cause of costMap.topCauses) causesBlock.append(renderCauseRow(cause));
        root.append(causesBlock);
      }

      els.costmap.replaceChildren(root);
    }

    function renderTurnDetail(turn) {
      const block = document.createElement("div");
      block.className = "costmap-detail";
      const heading = document.createElement("div");
      heading.className = "costmap-sub";
      heading.textContent = "Turn " + turn.turn + " — " + fmtCost(turn.cost) + " · " + turn.promptTokens + "↑ " + turn.completionTokens + "↓ · model " + fmtMS(turn.modelMS) + " · tools " + fmtMS(turn.toolMS) + " · span " + fmtMS(turn.spanMS);
      block.append(heading);

      const causes = document.createElement("div");
      causes.className = "costmap-causes";
      const causesHeading = document.createElement("div");
      causesHeading.textContent = "What fed the context";
      causesHeading.className = "costmap-subsub";
      causes.append(causesHeading);
      for (const cause of turn.causes || []) causes.append(renderCauseRow(cause));
      if (!(turn.causes || []).length) {
        causes.append(Object.assign(document.createElement("div"), { textContent: "No tool output this turn.", className: "costmap-row" }));
      }
      block.append(causes);

      const calls = document.createElement("div");
      calls.className = "costmap-calls";
      const callsHeading = document.createElement("div");
      callsHeading.textContent = "Calls (billed in order)";
      callsHeading.className = "costmap-subsub";
      calls.append(callsHeading);
      for (const call of turn.calls || []) {
        const row = document.createElement("div");
        row.className = "costmap-row";
        const who = call.role === "main" ? "main" : call.role;
        row.textContent = who + " · " + fmtCost(call.cost || 0) + " · " + (call.promptTokens || 0) + "↑ " + (call.completionTokens || 0) + "↓ · model " + fmtMS(call.elapsedMS || 0) + (call.newBytes ? " · +" + fmtBytes(call.newBytes) + " new context" : "");
        calls.append(row);
        for (const cause of call.causes || []) {
          const sub = document.createElement("div");
          sub.className = "costmap-row costmap-rowsub";
          sub.textContent = "  ← " + cause.key + " ×" + cause.count + " (" + fmtBytes(cause.bytes) + ")";
          calls.append(sub);
        }
      }
      block.append(calls);
      return block;
    }

    function renderCauseRow(cause) {
      const row = document.createElement("div");
      row.className = "costmap-row";
      row.textContent = cause.key + " ×" + cause.count + " — " + fmtBytes(cause.bytes) + (cause.preview ? " · " + cause.preview : "");
      return row;
    }

    function renderSessions() {
      const meta = state.meta || {};
      const root = document.createDocumentFragment();
      const heading = document.createElement("div");
      heading.className = "sessions-heading";
      heading.textContent = "Chats";
      root.append(heading);
      const commands = document.createElement("div");
      commands.className = "command-strip";
      ["/help", "/pwd", "/session", "/trace", "/cost", "/config", "/tui", "/clear", "/new"].forEach((command) => {
        const button = document.createElement("button");
        button.className = "secondary";
        button.dataset.command = command;
        button.textContent = command;
        commands.append(button);
      });
      root.append(commands);

      for (const session of (meta.sessions || []).slice(0, 12)) {
        root.append(sessionButton({
          title: session.title || session.id || "Cortex session",
          cwd: session.cwd || "",
          turn: session.turn || 0,
          path: session.path || "",
          active: Boolean(meta.sessionOverride && session.path === meta.sessionOverride)
        }));
      }

      els.sessions.replaceChildren(root);
    }

    function sessionButton(session) {
      const button = document.createElement("button");
      button.className = "session-row" + (session.active ? " active" : "");
      button.dataset.sessionPath = session.path;
      const main = document.createElement("span");
      main.className = "session-main";
      const title = document.createElement("span");
      title.className = "session-title";
      title.textContent = session.title;
      const sub = document.createElement("span");
      sub.className = "session-sub";
      sub.textContent = session.path || session.cwd || "default Axon resolution";
      main.append(title, sub);
      const turn = document.createElement("span");
      turn.className = "session-turn";
      turn.textContent = session.turn ? "t" + session.turn : "";
      button.append(main, turn);
      return button;
    }

    function renderMessage(message) {
      const wrap = document.createElement("section");
      wrap.className = "message " + message.role;

      const head = document.createElement("div");
      head.className = "message-head";
      const role = document.createElement("span");
      role.className = "role";
      role.textContent = message.role === "user" ? "You" : "Cortex";
      const time = document.createElement("span");
      time.textContent = timeLabel(message.createdAt);
      head.append(role, time);

      const bubble = document.createElement("div");
      bubble.className = "bubble";

      if (message.events && message.events.length) {
        const events = document.createElement("div");
        events.className = "events";
        for (const ev of message.events) events.append(renderEvent(ev));
        bubble.append(events);
      }

      const content = document.createElement("div");
      content.className = "content";
      renderMarkdownish(content, message.content || (message.status === "running" ? "Working..." : ""));
      bubble.append(content);

      wrap.append(head, bubble);
      return wrap;
    }

    function renderEvent(ev) {
      const row = document.createElement("div");
      row.className = ["event", ev.kind, ev.status].filter(Boolean).join(" ");
      const mark = document.createElement("span");
      mark.className = "mark";
      const main = document.createElement("div");
      main.className = "event-main";
      const title = document.createElement("span");
      title.className = "event-title";
      title.textContent = ev.title || ev.kind || "event";
      const detail = document.createElement("span");
      detail.className = "event-detail";
      const bits = [ev.subject, ev.detail].filter(Boolean);
      detail.textContent = bits.length ? " · " + bits.join(" · ") : "";
      main.append(title, detail);
      const status = document.createElement("span");
      status.textContent = ev.status || "";
      row.append(mark, main, status);
      return row;
    }

    function renderMarkdownish(container, text) {
      container.replaceChildren();
      const fence = String.fromCharCode(96).repeat(3);
      const parts = String(text).split(new RegExp(fence + "([^\\n]*)\\n([\\s\\S]*?)" + fence, "g"));
      for (let i = 0; i < parts.length; i += 1) {
        if (i % 3 === 0) {
          appendTextBlock(container, parts[i]);
        } else if (i % 3 === 1) {
          const code = parts[i + 1] || "";
          const pre = document.createElement("pre");
          const codeEl = document.createElement("code");
          codeEl.textContent = code.trimEnd();
          pre.append(codeEl);
          container.append(pre);
          i += 1;
        }
      }
    }

    function appendTextBlock(container, text) {
      const normalized = String(text || "").trimEnd();
      if (!normalized) return;
      const p = document.createElement("p");
      p.textContent = normalized;
      container.append(p);
    }

    function timeLabel(value) {
      if (!value) return "";
      const date = new Date(value);
      if (Number.isNaN(date.getTime())) return "";
      return date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    }

    post("ready");
  </script>
</body>
</html>`;
  }
}

class TraceTail {
  constructor(tracePath, onEvent) {
    this.tracePath = tracePath;
    this.onEvent = onEvent;
    this.offset = 0;
    this.carry = "";
    this.closed = false;
    this.timer = setInterval(() => this.flush(), 200);
    this.flush();
  }

  flush() {
    if (this.closed || !this.tracePath || !fs.existsSync(this.tracePath)) {
      return;
    }

    const stat = fs.statSync(this.tracePath);
    if (stat.size <= this.offset) {
      return;
    }

    const fd = fs.openSync(this.tracePath, "r");
    try {
      const buffer = Buffer.alloc(stat.size - this.offset);
      fs.readSync(fd, buffer, 0, buffer.length, this.offset);
      this.offset = stat.size;
      this.consume(buffer.toString("utf8"));
    } finally {
      fs.closeSync(fd);
    }
  }

  consume(text) {
    this.carry += text;
    const lines = this.carry.split(/\r?\n/);
    this.carry = lines.pop() || "";
    for (const line of lines) {
      if (!line.trim()) {
        continue;
      }
      try {
        this.onEvent(JSON.parse(line));
      } catch {
        // One malformed trace row should not break the chat UI.
      }
    }
  }

  close() {
    this.flush();
    this.closed = true;
    clearInterval(this.timer);
  }
}

function configArgs(config) {
  const configPath = expandHome(config.get("configPath", ""));
  return configPath ? ["-config", configPath] : [];
}

function readCortexConfigSummary(cwd) {
  const paths = [
    path.join(os.homedir(), ".config", "cortex", "config.yaml"),
    path.join(cwd, "cortex.yaml")
  ].filter((candidate) => fs.existsSync(candidate));

  const merged = { paths };
  for (const filePath of paths) {
    const text = fs.readFileSync(filePath, "utf8");
    const provider = text.match(/^provider:\s*(.+)$/m)?.[1]?.trim();
    const model = text.match(/^model:\s*(.+)$/m)?.[1]?.trim();
    const prunerBlock = text.match(/^pruner:\s*\n((?:\s+.+\n?)*)/m)?.[1] || "";
    const prunerProvider = prunerBlock.match(/^\s+provider:\s*(.+)$/m)?.[1]?.trim();
    const prunerModel = prunerBlock.match(/^\s+model:\s*(.+)$/m)?.[1]?.trim();
    if (provider) merged.provider = provider;
    if (model) merged.model = model;
    if (prunerModel) merged.pruner = prunerProvider ? `${prunerProvider}/${prunerModel}` : prunerModel;
  }

  return merged;
}

function listSessions(env) {
  const dataDir = env.AXON_DATA_DIR || (env.XDG_DATA_HOME ? path.join(env.XDG_DATA_HOME, "agent") : path.join(os.homedir(), ".local", "share", "agent"));
  const dir = path.join(dataDir, "sessions");
  if (!fs.existsSync(dir)) {
    return [];
  }

  return fs.readdirSync(dir)
    .filter((name) => name.endsWith(".json"))
    .map((name) => {
      const full = path.join(dir, name);
      try {
        const session = JSON.parse(fs.readFileSync(full, "utf8"));
        return {
          id: session.id,
          title: session.title,
          cwd: session.cwd,
          turn: session.turn || 0,
          startedAt: session.started_at,
          path: full
        };
      } catch {
        return undefined;
      }
    })
    .filter(Boolean)
    .sort((a, b) => String(b.startedAt || "").localeCompare(String(a.startedAt || "")))
    .slice(0, 30);
}

// buildCostMap turns a saved trace JSONL into the heatmap's data: one bucket
// per turn with cost, time and the clustered causes behind both. It mirrors
// internal/costmap so any saved trace renders without a rebuilt binary; the
// Go tests pin the shared semantics (cluster by file and command family,
// cost on the turn the usage line names, bytes to the next call).
function buildCostMap(tracePath) {
  const text = fs.readFileSync(tracePath, "utf8");
  const turns = new Map();
  let header = { trace: tracePath };
  let pending = [];
  let lastRole = "main";
  let lastElapsedMS = 0;
  const opens = new Map();

  const turnAt = (n) => {
    if (!turns.has(n)) {
      turns.set(n, { turn: n, start: null, end: null, cost: 0, promptTokens: 0, completionTokens: 0, requests: 0, modelMS: 0, toolMS: 0, spanMS: 0, heavy: false, calls: [], causes: [], tools: [], toolAccum: [] });
    }
    return turns.get(n);
  };

  for (const line of text.split(/\r?\n/)) {
    if (!line.includes('"kind"')) continue;
    let ev;
    try {
      ev = JSON.parse(line);
    } catch {
      continue;
    }

    if (ev.kind === "run") {
      header = { ...header, ...ev.run, startedAt: ev.time };
    } else if (ev.kind === "turn_start") {
      turnAt(ev.turn).start = ev.time;
    } else if (ev.kind === "turn_end") {
      turnAt(ev.turn).end = ev.time;
    } else if (ev.kind === "api_call") {
      pending = [];
      turnAt(ev.turn).requests += 1;
    } else if (ev.kind === "tool_call") {
      if (ev.tool?.id) opens.set(ev.tool.id, ev);
    } else if (ev.kind === "tool_result" || ev.kind === "tool_error") {
      if (!ev.tool) continue;
      const caller = opens.get(ev.tool.id);
      opens.delete(ev.tool.id);
      const toolName = caller?.tool?.name || ev.tool.name || "tool";
      const args = caller?.tool?.args;
      const bytes = String(ev.tool.result || "").length;
      const ms = caller ? Math.max(0, new Date(ev.time) - new Date(caller.time)) : 0;
      const entry = { kind: ev.kind, tool: toolName, key: clusterKey(toolName, args), bytes, ms, result: ev.tool.result || "" };
      const turn = turnAt(ev.turn);
      turn.toolMS += ms;
      turn.toolAccum.push(entry);
      pending.push(entry);
    } else if (ev.kind === "wire_reply") {
      lastRole = ev.wire?.role || "main";
      lastElapsedMS = ev.wire?.elapsed_ms || 0;
    } else if (ev.kind === "usage") {
      const turn = turnAt(ev.turn);
      turn.calls.push({ role: lastRole, at: ev.time, elapsedMS: lastElapsedMS, promptTokens: ev.usage?.prompt_tokens || 0, completionTokens: ev.usage?.completion_tokens || 0, cost: ev.usage?.cost || 0, newBytes: pending.reduce((sum, item) => sum + item.bytes, 0), causes: topCauses(pending, 3) });
      turn.cost += ev.usage?.cost || 0;
      turn.promptTokens += ev.usage?.prompt_tokens || 0;
      turn.completionTokens += ev.usage?.completion_tokens || 0;
      turn.modelMS += lastElapsedMS;
      pending = [];
    }
  }

  const ordered = [...turns.values()].sort((a, b) => a.turn - b.turn);
  for (const turn of ordered) {
    if (!turn.end && turn.calls.length) turn.end = turn.calls[turn.calls.length - 1].at;
    if (turn.start && turn.end) turn.spanMS = new Date(turn.end) - new Date(turn.start);
    turn.causes = topCauses(turn.toolAccum, 5);
    turn.tools = clusters(turn.toolAccum);
  }

  const costs = ordered.map((turn) => turn.cost).filter((cost) => cost > 0).sort((a, b) => a - b);
  const median = costs.length >= 3 ? costs[Math.floor(costs.length / 2)] : 0;
  for (const turn of ordered) {
    if (median > 0 && turn.cost >= 3 * median) turn.heavy = true;
  }

  const totals = {
    cost: ordered.reduce((sum, turn) => sum + turn.cost, 0),
    promptTokens: ordered.reduce((sum, turn) => sum + turn.promptTokens, 0),
    completionTokens: ordered.reduce((sum, turn) => sum + turn.completionTokens, 0),
    requests: ordered.reduce((sum, turn) => sum + turn.requests, 0),
    modelMS: ordered.reduce((sum, turn) => sum + turn.modelMS, 0),
    toolMS: ordered.reduce((sum, turn) => sum + turn.toolMS, 0),
    spanMS: ordered.length ? new Date(ordered[ordered.length - 1].end || ordered[ordered.length - 1].start || header.startedAt || Date.now()) - new Date(header.startedAt || ordered[0].start || Date.now()) : 0
  };

  const heaviest = ordered.filter((turn) => turn.heavy).map((turn) => turn.turn);
  return { ...header, turns: ordered, totals, heaviest, topCauses: topCauses(ordered.flatMap((turn) => turn.toolAccum), 5) };
}

// clusterKey names a cause the way a person would say it — the same file read
// three times is one cause, a family of go-test runs is one cause.
function clusterKey(toolName, args) {
  const a = typeof args === "string" ? safeParse(args) : args || {};
  const pick = (...keys) => {
    for (const key of keys) {
      if (typeof a[key] === "string" && a[key]) return a[key];
    }
    return "";
  };

  if (["read", "write", "edit"].includes(toolName)) {
    const p = pick("path", "file");
    if (p) return toolName + " " + trimPath(p);
  }
  if (toolName === "bash") {
    const cmd = pick("command", "cmd");
    if (cmd) return "sh " + commandFamily(cmd);
  }
  const other = pick("path", "file", "url", "name", "query", "pattern");
  if (other) return toolName + " " + truncateLabel(other, 48);
  return toolName;
}

function commandFamily(cmd) {
  const fields = String(cmd).trim().split(/\s+/);
  if (!fields.length || !fields[0]) return "(empty)";
  const twoWord = new Set(["go", "git", "npm", "pnpm", "cargo", "python", "pip"]);
  if (twoWord.has(fields[0]) && fields.length > 1) return fields[0] + " " + fields[1];
  return fields[0];
}

function trimPath(p) {
  const text = String(p).trim();
  const sep = Math.max(text.lastIndexOf("/"), text.lastIndexOf("\\"));
  if (sep >= 0 && sep + 1 < text.length) {
    let dir = text.slice(0, sep);
    const base = text.slice(sep + 1);
    if (dir.length > 28) dir = "…" + dir.slice(dir.length - 27);
    return dir + "/" + base;
  }
  return truncateLabel(text, 48);
}

function truncateLabel(value, n) {
  const text = String(value).trim();
  return text.length <= n ? text : text.slice(0, n - 1) + "…";
}

function safeParse(text) {
  try {
    return JSON.parse(text);
  } catch {
    return {};
  }
}

function topCauses(entries, n) {
  const byKey = new Map();
  for (const entry of entries) {
    const key = entry.kind + "|" + entry.key;
    if (!byKey.has(key)) {
      byKey.set(key, { kind: entry.kind, tool: entry.tool, key: entry.key, count: 0, bytes: 0, preview: "" });
    }
    const cause = byKey.get(key);
    cause.count += 1;
    cause.bytes += entry.bytes;
    if (!cause.preview && entry.result) cause.preview = truncateLabel(String(entry.result).split("\n")[0], 120);
  }
  return [...byKey.values()].sort((a, b) => b.bytes - a.bytes).slice(0, n);
}

function clusters(entries) {
  const byKey = new Map();
  for (const entry of entries) {
    const key = entry.tool + "|" + entry.key;
    if (!byKey.has(key)) {
      byKey.set(key, { tool: entry.tool, key: entry.key, count: 0, totalMS: 0, resultBytes: 0 });
    }
    const cluster = byKey.get(key);
    cluster.count += 1;
    cluster.totalMS += entry.ms;
    cluster.resultBytes += entry.bytes;
  }
  return [...byKey.values()].sort((a, b) => b.resultBytes - a.resultBytes);
}

function readSessionHistory(sessionPath) {
  const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
  const messages = [];
  const toolEvents = new Map();
  let lastAssistant;

  for (const item of session.messages || []) {
    if (item.role === "system") {
      continue;
    }

    if (item.role === "user") {
      messages.push({
        id: item.id || id("session-user"),
        role: "user",
        content: sessionContent(item.content),
        createdAt: session.started_at || ""
      });
      lastAssistant = undefined;
      continue;
    }

    if (item.role === "assistant") {
      const assistant = {
        id: item.id || id("session-assistant"),
        role: "assistant",
        content: sessionContent(item.content),
        events: [],
        createdAt: session.started_at || "",
        status: "done"
      };
      for (const call of item.tool_calls || []) {
        const toolName = call.function?.name || call.name || "tool";
        const event = {
          id: call.id || id("session-event"),
          kind: "tool",
          title: toolName,
          subject: summarizeArgs(toolName, call.function?.arguments || call.arguments),
          detail: "",
          status: "done"
        };
        assistant.events.push(event);
        if (call.id) toolEvents.set(call.id, event);
      }
      if (lastAssistant) {
        if (assistant.content) {
          lastAssistant.content += `${lastAssistant.content ? "\n\n" : ""}${assistant.content}`;
        }
        lastAssistant.events.push(...assistant.events);
      } else if (assistant.content || assistant.events.length) {
        messages.push(assistant);
        lastAssistant = assistant;
      }
      continue;
    }

    if (item.role === "tool") {
      const event = toolEvents.get(item.tool_call_id);
      if (event) {
        event.detail = compactToolResult(sessionContent(item.content));
        event.status = /exit_code:\s*[1-9]|timed out|error/i.test(event.detail) ? "error" : "done";
      } else if (lastAssistant) {
        lastAssistant.events.push({
          id: item.id || id("session-event"),
          kind: "tool",
          title: item.tool_name || "tool",
          detail: compactToolResult(sessionContent(item.content)),
          status: "done"
        });
      }
    }
  }

  return {
    title: session.title || path.basename(sessionPath, path.extname(sessionPath)),
    cwd: session.cwd || "",
    turn: (session.messages || []).filter((message) => message.role === "user").length,
    messages: messages.slice(-120)
  };
}

function sessionContent(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part) => typeof part === "string" ? part : part?.text || part?.content || "").filter(Boolean).join("\n");
}

function compactToolResult(content) {
  const lines = String(content || "").split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
  const meaningful = lines.find((line) => !line.startsWith("[#") && !line.startsWith("$ ") && !line.startsWith("dir:"));
  return compact(meaningful || lines[0] || "completed");
}

function cortexVersion() {
  return new Promise((resolve, reject) => {
    const executable = resolveExecutable(vscode.workspace.getConfiguration("cortex").get("executablePath", "cortex"));
    childProcess.execFile(executable, ["-version"], { timeout: 5000 }, (error, stdout, stderr) => {
      if (error) {
        reject(error);
        return;
      }
      resolve((stdout || stderr).trim());
    });
  });
}

async function openPath(filePath, emptyMessage) {
  if (!filePath || !fs.existsSync(filePath)) {
    vscode.window.showInformationMessage(emptyMessage);
    return;
  }
  const doc = await vscode.workspace.openTextDocument(vscode.Uri.file(filePath));
  await vscode.window.showTextDocument(doc, { preview: true });
}

function summarizeArgs(toolName, rawArgs) {
  if (!rawArgs) {
    return "";
  }

  let args = rawArgs;
  if (typeof rawArgs === "string") {
    try {
      args = JSON.parse(rawArgs);
    } catch {
      return compact(rawArgs);
    }
  }

  const preferred = {
    read: ["path"],
    write: ["path", "mode"],
    search: ["pattern", "query"],
    exec: ["command"],
    task: ["goal"],
    bash_output: ["shell_id", "id"],
    kill_shell: ["shell_id", "id"]
  };
  const keys = preferred[toolName] || ["path", "file", "command", "query", "name", "url", "pattern"];

  for (const key of keys) {
    if (args && Object.prototype.hasOwnProperty.call(args, key)) {
      return compact(String(args[key]));
    }
  }

  return compact(JSON.stringify(args));
}

function previewToolResult(result) {
  if (!result) {
    return "";
  }
  const text = String(result).trim();
  const lines = text.split(/\r?\n/);
  if (lines.length > 1) {
    return `${lines.length} lines`;
  }
  return compact(text);
}

function resolveExecutable(configuredValue) {
  const configured = expandHome(String(configuredValue || "cortex").trim() || "cortex");

  if (path.isAbsolute(configured) || configured.includes(path.sep)) {
    return configured;
  }

  const candidates = [
    path.join(os.homedir(), ".local", "bin", configured),
    path.join(os.homedir(), "go", "bin", configured),
    path.join("/opt/homebrew/bin", configured),
    path.join("/usr/local/bin", configured),
    path.join("/usr/bin", configured)
  ];

  for (const candidate of candidates) {
    if (fs.existsSync(candidate)) {
      return candidate;
    }
  }

  return configured;
}

function expandHome(value) {
  const text = String(value || "").trim();
  if (text === "~") {
    return os.homedir();
  }
  if (text.startsWith("~/")) {
    return path.join(os.homedir(), text.slice(2));
  }
  return text;
}

function relativePath(filePath, cwd) {
  const relative = path.relative(cwd, filePath);
  return relative && !relative.startsWith("..") ? relative : filePath;
}

function trimToLimit(text, maxCharacters) {
  const value = String(text || "");
  if (value.length <= maxCharacters) {
    return value;
  }

  const headLength = Math.floor(maxCharacters * 0.65);
  const tailLength = maxCharacters - headLength;
  return [
    value.slice(0, headLength),
    "",
    `[... trimmed ${value.length - maxCharacters} characters ...]`,
    "",
    value.slice(value.length - tailLength)
  ].join("\n");
}

function trimTrailingNewline(text) {
  return String(text || "").replace(/\n+$/, "");
}

function compact(text) {
  const value = String(text || "").replace(/\s+/g, " ").trim();
  return value.length > 120 ? `${value.slice(0, 117)}...` : value;
}

function compactCount(value) {
  const n = Number(value || 0);
  if (n >= 1000000) {
    return `${(n / 1000000).toFixed(1)}m`;
  }
  if (n >= 1000) {
    return `${(n / 1000).toFixed(1)}k`;
  }
  return String(n);
}

function stripAnsi(value) {
  return String(value).replace(/\x1B\[[0-?]*[ -/]*[@-~]/g, "");
}

function isPlainNoise(line) {
  return [
    /^\s*session started\b/,
    /^\s*session ended\b/,
    /^\s*turn \d+ started\b/,
    /^\s*turn \d+ ended\b/,
    /^\s*turn \d+ · calling model\b/,
    /^\s*input ·/
  ].some((pattern) => pattern.test(line));
}

function shellQuote(value) {
  return "'" + String(value).replace(/'/g, "'\\''") + "'";
}

function id(prefix) {
  return `${prefix}-${crypto.randomBytes(8).toString("hex")}`;
}

function getNonce() {
  return crypto.randomBytes(16).toString("base64");
}

module.exports = {
  activate,
  deactivate
};
