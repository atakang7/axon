const childProcess = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { EventLedger } = require("./event-ledger");
const micCapture = require("./mic-capture");
const { discoverClaudeToken } = require("./claude-token");
const { Updater } = require("./updater");

// Each chat view owns a runtime: its own axon process, session file, event
// journal and chat state. Two chats therefore run at the same time without
// sharing a turn, a model or a session — one view working never blocks or
// overwrites the other.
const CHAT_VIEWS = ["axon.chatView", "axon.secondaryChatView"];
const sessionKey = (id) => `axon.sessionOverride.${id}`;
const traceKey = (id) => `axon.lastTracePath.${id}`;

const controllers = new Map();
let activeController;
let extensionContext;
let extensionOutput;
let dynamicChats = 0;
// Each chat is a real runtime process. The cap is only so a runaway loop
// cannot exhaust memory; it is far above any normal use.
const MAX_CHATS = 8;

// A chat opened as its own editor panel rather than a sidebar view. It speaks
// the same protocol, so the chat in a panel behaves exactly like the two in
// the sidebar.
class PanelProvider {
  constructor(panel) {
    this.panel = panel;
  }

  post(message) {
    this.panel.webview.postMessage(message);
  }

  reveal() {
    this.panel.reveal(this.panel.viewColumn);
  }
}

// Bring a chat into view. Sidebar chats have a VS Code focus command; a chat in
// a panel reveals its panel. A chat that has gone away is skipped.
async function focusChat(controller) {
  if (!controller || controller === activeController) return;
  try {
    if (typeof controller.provider?.reveal === "function") controller.provider.reveal();
    else await vscode.commands.executeCommand(`${controller.chatId}.focus`);
  } catch (error) {
    // The view may be gone, or not have a focus command; the switch still
    // stands, so a failure here is not worth interrupting the user.
  }
  activeController = controller;
}

function spawnChatController() {
  if (controllers.size >= MAX_CHATS) {
    vscode.window.showErrorMessage(`Axon is running ${MAX_CHATS} chats. Close one to start another.`);
    return undefined;
  }
  if (!extensionContext) throw new Error("Axon is not activated.");
  const id = `${CHAT_VIEWS[0]}.${++dynamicChats}`;
  const controller = new AxonController(extensionContext, extensionOutput, id);
  const panel = vscode.window.createWebviewPanel(id, "Axon", vscode.ViewColumn.Active, {
    enableScripts: true, retainContextWhenHidden: true
  });
  const provider = new PanelProvider(panel);
  controller.provider = provider;
  controllers.set(id, controller);
  panel.webview.html = webviewHtml(panel.webview);
  bindWebview(controller, panel.webview);
  activeController = controller;
  controller.initialize();
  panel.onDidDispose(() => {
    controllers.delete(id);
    controller.dispose();
    if (activeController === controller) activeController = [...controllers.values()][0];
  });
  return controller;
}

async function openNewChat() {
  const idle = idleChatFor(activeController, [...controllers.values()]);
  // An open chat that is idle is cheaper than a new process, so it wins.
  if (idle) {
    await focusChat(idle);
    await idle.initialize();
    await idle.newChat();
    return;
  }
  // Every open chat is mid-turn. Start a chat of its own instead of asking the
  // user to stop work.
  spawnChatController();
}

let claudeTokenCache = null;
let claudeTokenCachedAt = 0;
function resolveClaudeToken() {
  // Cache briefly so we don't hit the disk on every spawn/env read within a
  // short window; the token itself is long-lived.
  const now = Date.now();
  if (claudeTokenCache && now - claudeTokenCachedAt < 30_000) return claudeTokenCache;
  const result = discoverClaudeToken();
  claudeTokenCache = result.token;
  claudeTokenCachedAt = now;
  return result.token;
}

// A new chat never interrupts a running turn: it opens in the chat that is
// idle, and the working one keeps going. Both chats always exist, so this
// normally just means switching to the other view.
function idleChatFor(active, all) {
  return all.find((c) => c !== active && !c.busy) || all.find((c) => !c.busy);
}

// The UI asks before it changes axon: it starts the runtime with axon's own
// update off, checks for releases itself, and installs only what is picked.
let updater;
const UPDATE_CHECK_MS = 60 * 1000;
function createUpdater(context, output) {
  updater = new Updater({
    executable: () => resolveExecutable(vscode.workspace.getConfiguration("axon").get("executablePath", "axon"), (message) => output.appendLine(message)),
    extensionVersion: String(context.extension.packageJSON.version || "0.0.0"),
    memory: context.globalState,
    storageDir: context.globalStorageUri.fsPath,
    installExtension: (file) => vscode.commands.executeCommand("workbench.extensions.installExtension", vscode.Uri.file(file)),
    onChange: () => { for (const controller of controllers.values()) { controller.meta.update = updater.state; controller.postMeta(); } },
    onInstalled: () => { for (const controller of controllers.values()) controller.restartWhenIdle(); }
  });
  if (process.env.AXON_NO_AUTO_UPDATE === "1" || context.extensionMode !== vscode.ExtensionMode.Production) return;
  updater.check();
  const timer = setInterval(() => updater.poll(), UPDATE_CHECK_MS);
  context.subscriptions.push({ dispose: () => clearInterval(timer) });
}

function activate(context) {
  const output = vscode.window.createOutputChannel("Axon");
  context.subscriptions.push(output);
  // Chats created later, from New chat, need these too.
  extensionContext = context;
  extensionOutput = output;
  for (const id of CHAT_VIEWS) {
    const controller = new AxonController(context, output, id);
    const provider = new AxonViewProvider(controller);
    controller.provider = provider;
    controllers.set(id, controller);
    activeController = activeController || controller;
    context.subscriptions.push(
      controller,
      vscode.window.registerWebviewViewProvider(id, provider, { webviewOptions: { retainContextWhenHidden: true } })
    );
  }

  createUpdater(context, output);

  // A command acts on the chat that is showing, so it never surprises the
  // other one.
  const target = () => activeController;
  context.subscriptions.push(
    vscode.commands.registerCommand("axon.focusChat", () => vscode.commands.executeCommand("axon.secondaryChatView.focus")),
    vscode.commands.registerCommand("axon.ask", () => target()?.askFromInput()),
    vscode.commands.registerCommand("axon.cancel", () => target()?.cancel()),
    vscode.commands.registerCommand("axon.undo", () => target()?.undo()),
    vscode.commands.registerCommand("axon.newChat", () => openNewChat()),
    vscode.commands.registerCommand("axon.openTrace", () => target()?.openTrace()),
    vscode.commands.registerCommand("axon.openSession", () => target()?.openSession()),
    vscode.commands.registerCommand("axon.openConfig", () => target()?.openConfig()),
    vscode.commands.registerCommand("axon.openTerminal", () => target()?.openTerminal()),
    vscode.commands.registerCommand("axon.openTimemap", () => openTimemap(output))
  );
}

function deactivate() {
  for (const controller of controllers.values()) controller.dispose();
  controllers.clear();
  activeController = undefined;
}

class AxonController {
  constructor(context, output, chatId = CHAT_VIEWS[0]) {
    this.context = context;
    this.output = output;
    this.chatId = chatId;
    this.started = false;
    this.provider = undefined;
    this.child = undefined;
    this.ready = false;
    this.startPromise = undefined;
    this.resolveStart = undefined;
    this.rejectStart = undefined;
    this.stdoutCarry = "";
    this.stderrCarry = "";
    this.pending = new Map();
    this.sequence = 0;
    this.startTimer = undefined;
    this.turnTimer = undefined;
    this.activeAssistantId = "";
    this.assistantBlockEnded = false;
    this.reply = 0; // model requests so far: events of one request share its number
    this.activePruneId = "";
    this.messages = [];
    this.busy = false;
    this.sessionPath = context.workspaceState.get(sessionKey(chatId), "");
    this.tracePath = context.workspaceState.get(traceKey(chatId), "");
    this.bridgeState = {};
    this.dictationWs = undefined;
    this.dictationMic = undefined;
    this.ledger = undefined;
    this.ledgerKey = "";
    this.eventTimer = undefined;
    this.meta = {
      status: "Starting",
      cwd: this.cwd(),
      sessionPath: this.sessionPath,
      tracePath: this.tracePath,
      sessions: [],
      providers: {},
      edits: [],
      usage: { prompt: 0, completion: 0 },
      update: updater?.state
    };
  }

  dispose() {
    clearInterval(this.restartTimer);
    clearTimeout(this.eventTimer);
    this.stopDownloads();
    clearTimeout(this.hubPollTimer);
    this.hubPollTimer = undefined;
    this.ledger?.close();
    clearTimeout(this.startTimer);
    clearTimeout(this.turnTimer);
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(new Error("Axon runtime closed."));
    }
    this.pending.clear();
    this.child?.kill("SIGTERM");
    this.child = undefined;
  }

  // The second chat must not share the first one's session. With no path set,
  // axon derives one session file per working directory, so two chats would
  // write the same file and overwrite each other. Chat one keeps that default
  // so existing sessions are still found; every other chat pins a file of its
  // own, named after the view.
  initialSessionPath() {
    if (this.sessionPath) return this.sessionPath;
    if (this.chatId === CHAT_VIEWS[0]) return "";
    const env = this.effectiveEnv("");
    const cwdName = path.basename(this.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "axon";
    const viewName = this.chatId.split(".").pop();
    return path.join(env.AXON_DATA_DIR, "sessions", `${cwdName}-${viewName}.json`);
  }

  // A chat starts its runtime the first time it is shown, so two chats can be
  // open without paying for two processes until both are actually used.
  async initialize() {
    if (this.started) return;
    this.started = true;
    this.sessionPath = this.initialSessionPath();
    try {
      await this.startRuntime(this.sessionPath);
    } catch (error) {
      this.meta.status = "Unavailable";
      this.meta.error = errorMessage(error);
      this.hydrate();
    }
  }

  serialize() {
    return { messages: this.messages, busy: this.busy, meta: this.meta, events: this.ledger?.rows || [] };
  }

  hydrate() {
    this.provider?.post({ type: "hydrate", state: this.serialize() });
  }

  post(message) {
    this.provider?.post(message);
  }

  postMeta() {
    this.post({ type: "meta", meta: this.meta, busy: this.busy });
  }

  // A new axon was installed. A chat that is answering finishes on the old one.
  restartWhenIdle() {
    clearInterval(this.restartTimer);
    if (!this.started) return;
    const restart = () => {
      if (this.busy) return false;
      clearInterval(this.restartTimer);
      this.startRuntime(this.sessionPath).catch((error) => {
        this.meta.status = "Unavailable";
        this.meta.error = errorMessage(error);
        this.hydrate();
      });
      return true;
    };
    if (!restart()) this.restartTimer = setInterval(restart, 1000);
  }

  cwd() {
    return vscode.workspace.workspaceFolders?.[0]?.uri.fsPath || process.cwd();
  }

  effectiveEnv(sessionPath = this.sessionPath) {
    const config = vscode.workspace.getConfiguration("axon");
    const realHome = process.env.SNAP_REAL_HOME || os.homedir();
    const dataDir = expandHome(config.get("axonDataDir", ""), realHome) || path.join(realHome, ".local", "share", "agent");
    const configuredSession = expandHome(config.get("sessionPath", ""), realHome);
    const env = { ...process.env, HOME: realHome, AXON_DATA_DIR: dataDir, AXON_NO_AUTO_UPDATE: "1" };
    // Inject a recovered Claude credential so the runtime doesn't fall back to a
    // fresh interactive login ("Claude voice connection failed"). The token is
    // only ever one already present for this user on this machine.
    const claudeToken = resolveClaudeToken();
    if (claudeToken) env.ANTHROPIC_API_KEY = claudeToken;
    if (configuredSession || sessionPath) env.AXON_SESSION_PATH = sessionPath || configuredSession;
    else delete env.AXON_SESSION_PATH;
    return env;
  }

  async startRuntime(sessionPath = "") {
    clearTimeout(this.startTimer);
    this.child?.kill("SIGTERM");
    this.child = undefined;
    this.ready = false;
    this.stdoutCarry = "";
    this.stderrCarry = "";
    this.meta.status = "Starting";
    this.hydrate();
    syncMentorBridgeScript();
    this.startHubStatusPoll();

    const config = vscode.workspace.getConfiguration("axon");
    const executable = resolveExecutable(config.get("executablePath", "axon"), (message) => this.output.appendLine(message));
    const args = [...configArgs(config), ...config.get("extraArgs", []), "-stdio"];
    this.executable = executable;
    this.checkEnvOffer();
    if (typeof childProcess.execFile === "function") try { childProcess.execFile(executable, ["--version"], { windowsHide: true, timeout: 5000 }, (err, out) => {
      const v = !err && /\bv\d+\.\d+\.\d+\S*/.exec(String(out));
      if (v && this.meta.axonVersion !== v[0]) { this.meta.axonVersion = v[0]; this.hydrate(); }
    }); } catch { /* version label is optional */ }
    const child = childProcess.spawn(executable, args, {
      cwd: this.cwd(), env: this.effectiveEnv(sessionPath), shell: false, windowsHide: true, stdio: ["pipe", "pipe", "pipe"]
    });
    this.child = child;
    this.startPromise = new Promise((resolve, reject) => {
      this.resolveStart = resolve;
      this.rejectStart = reject;
    });
    this.startTimer = setTimeout(() => {
      if (child !== this.child || this.ready) return;
      const error = new Error("Axon runtime did not become ready within 30 seconds.");
      this.output.appendLine(error.message);
      this.runtimeFailed(child, error);
      child.kill("SIGTERM");
    }, 30000);

    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (chunk) => this.consumeStdout(child, chunk.toString()));
    child.stderr.on("data", (chunk) => this.consumeStderr(chunk.toString()));
    child.on("error", (error) => this.runtimeFailed(child, error));
    child.on("close", (code) => this.runtimeClosed(child, code));
    return this.startPromise;
  }

  consumeStdout(child, text) {
    if (child !== this.child) return;
    this.stdoutCarry += text;
    const lines = this.stdoutCarry.split(/\r?\n/);
    this.stdoutCarry = lines.pop() || "";
    for (const line of lines) {
      if (!line.trim()) continue;
      try {
        this.handleProtocol(JSON.parse(line));
      } catch (error) {
        this.output.appendLine(`Protocol parse error: ${errorMessage(error)}`);
      }
    }
  }

  consumeStderr(text) {
    this.output.append(text);
    this.stderrCarry += text;
    const lines = this.stderrCarry.split(/\r?\n/);
    this.stderrCarry = lines.pop() || "";
    for (const line of lines) {
      const match = line.trim().match(/^axon:\s*trace:\s*(.+)$/);
      if (match) {
        this.tracePath = match[1].trim();
        this.meta.tracePath = this.tracePath;
        this.context.workspaceState.update(traceKey(this.chatId), this.tracePath);
        this.hydrate();
      }
    }
  }

  handleProtocol(message) {
    if (message.type === "ready") {
      clearTimeout(this.startTimer);
      this.startTimer = undefined;
      this.ready = true;
      this.meta.error = "";
      this.applyState(message.state);
      this.resolveStart?.();
      this.resolveStart = undefined;
      this.rejectStart = undefined;
      this.ensureLedger();
      this.recordEvent({ kind: "runtime_ready", text: "Runtime connected", model: this.meta.model });
      this.loadCanonicalHistory();
      return;
    }

    if (message.type === "event") {
      this.handleRuntimeEvent(message.event || {});
      return;
    }

    if (message.type === "response") {
      if (!message.ok) this.recordEvent({ kind: "command_error", error: message.error || "Axon command failed" });
      if (message.state) this.applyState(message.state);
      const pending = this.pending.get(message.id);
      if (pending) {
        this.pending.delete(message.id);
        clearTimeout(pending.timer);
        if (message.ok) pending.resolve(message);
        else pending.reject(new Error(message.error || "Axon command failed."));
      }
      return;
    }

    if (message.type === "turn_complete") {
      this.recordEvent({ kind: message.interrupted ? "turn_cancelled" : message.ok ? "turn_complete" : "turn_failed", error: message.error || "" });
      clearTimeout(this.turnTimer);
      this.turnTimer = undefined;
      if (message.state) this.applyState(message.state);
      // An unfinished background review is cancelled with the turn.
      if (this.activePruneId) this.finishPrune("skipped", "Turn ended before the checkpoint finished; nothing removed");
      const assistant = this.outputAssistant();
      this.showAnswerFiles(assistant);
      this.scanDownloads();
      // A large download may outlive the turn; keep watching until it lands.
      if (!this.downloads?.pending) this.stopDownloads();
      if (assistant) {
        assistant.status = message.ok || message.interrupted ? "done" : "failed";
        if (message.interrupted) assistant.notice = "Stopped";
        if (message.error) assistant.notice = message.error;
      }
      this.activeAssistantId = "";
      this.busy = false;
      this.meta.status = message.error ? "Failed" : "Ready";
      this.meta.error = message.error || "";
      this.output.appendLine(message.error ? `Turn failed: ${message.error}` : "Turn complete.");
      this.loadCanonicalHistory();
      this.hydrate();
      return;
    }

    if (message.type === "notice") {
      this.meta.notice = message.text || "";
      this.hydrate();
    }
  }

  applyState(state = {}) {
    this.bridgeState = state;
    const session = state.session || {};
    const sessions = [...(state.session_items || [])];
    if (session.path && !sessions.some((item) => item.path === session.path)) {
      sessions.unshift({ ...session, current: true });
    }
    this.busy = Boolean(state.busy);
    this.sessionPath = session.path || this.sessionPath;
    this.meta = {
      ...this.meta,
      status: this.busy ? this.meta.status || "Working" : "Ready",
      provider: state.provider || "",
      model: state.model || "",
      prunerProvider: state.pruner_provider || "",
      pruner: state.pruner_model || "",
      explorerProvider: state.explorer_provider || "",
      explorer: state.explorer_model || "",
      explorerModels: state.explorer_models || [],
      pruneMode: state.prune_mode || "moderate",
      checkpointTokens: state.checkpoint_tokens || 0,
      contextLimit: typeof state.context_limit === "number" ? state.context_limit : 1000000,
      checkpoints: state.checkpoints || 0,
      providers: state.providers || {},
      favorites: state.favorites || [],
      route: state.route || "",
      routeChosen: state.route_chosen === true,
      openrouter: Boolean(state.openrouter),
      reasoningEffort: state.reasoning_effort || "",
      vision: typeof state.vision === "boolean" ? state.vision : (this.catalogVision?.has(state.model) ? this.catalogVision.get(state.model) : inferModelVision(state.model || "")),
      browser: Boolean(state.browser),
      browserAvailable: state.browser_available !== false,
      mentor: Boolean(state.mentor),
      mentorSite: state.mentor_site || "chatgpt",
      maximizer: Boolean(state.maximizer),
      agile: vscode.workspace.getConfiguration("axon").get("mode", "default") === "agile",
      mentorAvailable: state.mentor_available !== false,
      sessionId: session.id || "",
      sessionPath: session.path || "",
      sessionTitle: session.title || "New chat",
      cwd: session.cwd || this.cwd(),
      turn: session.turn || 0,
      messageCount: session.messages || 0,
      edits: session.edits || [],
      task: session.task || null,
      sessions,
      usage: state.usage ? { ...state.usage, lastPrompt: this.meta.usage?.lastPrompt || 0, lastCompletion: this.meta.usage?.lastCompletion || 0 } : this.meta.usage,
      goal: state.goal || null,
      tracePath: this.tracePath
    };
    this.context.workspaceState.update(sessionKey(this.chatId), this.sessionPath || "");
    this.ensureLedger();
    this.hydrate();
  }

  ensureLedger(sessionPath = this.sessionPath) {
    const key = sessionPath || this.cwd();
    if (this.ledgerKey === key) return;
    this.ledger?.close();
    this.ledgerKey = key;
    const env = this.effectiveEnv();
    this.ledger = new EventLedger(path.join(env.AXON_DATA_DIR, "events"), key);
  }

  recordEvent(event) {
    try {
      this.ensureLedger(event.session?.Path || this.sessionPath);
      this.ledger.append(event);
      if (!this.eventTimer) this.eventTimer = setTimeout(() => {
        this.eventTimer = undefined;
        this.post({ type: "events", events: this.ledger.rows, journalPath: this.ledger.path, journalError: this.ledger.error });
      }, 100);
    } catch (error) { this.output.appendLine("Event journal: " + errorMessage(error)); }
  }

  async openEventLog() {
    this.ensureLedger();
    await openPath(this.ledger.path, "The event journal is not available yet.");
  }

  handleRuntimeEvent(event) {
    this.recordEvent(event);
    const kind = event.kind;
    if (kind === "token") {
      const statusChanged = this.meta.status !== "Writing response";
      this.meta.status = "Writing response";
      const assistant = this.outputAssistant();
      if (assistant) {
        assistant.content += event.text || "";
        this.post({ type: "assistantDelta", id: assistant.id, text: event.text || "" });
      }
      if (statusChanged) this.post({ type: "meta", meta: this.meta, busy: this.busy });
      return;
    }
    if (kind === "reasoning") {
      const statusChanged = this.meta.status !== "Reasoning";
      this.meta.status = "Reasoning";
      const assistant = this.findMessage(this.activeAssistantId);
      if (assistant) {
        appendReplyText(assistant, "thinking", this.reply, event.text || "");
        this.post({ type: "messageUpdate", message: assistant });
      }
      if (statusChanged) this.post({ type: "meta", meta: this.meta, busy: this.busy });
      return;
    }
    if (kind === "assistant_end") {
      const assistant = this.findMessage(this.activeAssistantId);
      if (assistant) {
        if (event.text) assistant.content = event.text;
        assistant.status = "done";
        this.post({ type: "messageUpdate", message: assistant });
      }
      this.assistantBlockEnded = true;
      return;
    }
    if (kind === "tool_call" || kind === "tool_result" || kind === "tool_error") {
      this.upsertTool(event.tool || {}, kind, event.error || "");
      return;
    }
    if (kind === "tool_progress") {
      // A step inside a running call (an explorer's read or search), shown
      // under that call's row while the chat goes on.
      const tool = normalizeTool(event.tool || {});
      const item = this.findMessage(this.activeAssistantId)?.events?.find((e) => e.kind === "tool" && e.id === tool.id);
      const shots = savedImages(event.text);
      if (shots.length) {
        // A picture just taken: show it now, while the call still runs.
        if (item && addToolImages(item, shots, this.meta.cwd).length) this.post({ type: "messageUpdate", message: this.findMessage(this.activeAssistantId) });
      } else if (item && event.text) {
        item.steps = [...(item.steps || []), event.text].slice(-MAX_TOOL_STEPS);
        this.meta.status = `${toolLabel(tool.name)}: ${event.text}`;
        this.post({ type: "messageUpdate", message: this.findMessage(this.activeAssistantId) });
        this.post({ type: "meta", meta: this.meta, busy: this.busy });
      }
      return;
    }
    if (kind === "turn_start") {
      this.meta.turn = event.turn || this.meta.turn;
      this.meta.status = "Working";
    } else if (kind === "api_call") {
      this.reply++;
      this.meta.status = "Waiting for model";
    } else if (kind === "prune_start") {
      // A checkpoint: the deciding model chooses what stays in context.
      this.startPrune(event, "Checkpoint", pruneDetail(event.prune));
      this.meta.status = "Checkpoint";
    } else if (kind === "prune_end") {
      // Folding and input-budget compaction announce themselves with an info
      // event, or not at all, instead of prune_start.
      if (!this.activePruneId) this.startPrune(event, "Context compacted", "");
      this.finishPrune("done", pruneDetail(event.prune));
      this.meta.status = "Working";
    } else if (kind === "info") {
      const text = event.text || "";
      if (/^prune skipped/i.test(text)) {
        // A checkpoint that failed; rules keep the context in budget instead.
        if (this.activePruneId) this.finishPrune("error", text.replace(/^prune skipped:\s*/i, ""));
        else this.addActivity({ id: uid("info"), kind: "info", name: text, status: "done" });
        this.meta.status = "Working";
      } else if (/^input budget:/i.test(text)) {
        this.startPrune(event, "Compacting context", text.replace(/^input budget:\s*/i, ""));
        this.meta.status = "Compacting context";
      } else if (/^context folded:/i.test(text)) {
        // Finished runs or steps folded to cards; prune_end follows with the sizes.
        this.startPrune(event, "Folding finished work", text.replace(/^context folded:\s*/i, "").replace(/;.*$/, ""));
      } else if (/^turn ended with the goal unproven/i.test(text)) {
        // The agent finished without proving its criteria; make that visible.
        this.addActivity({ id: uid("goal"), kind: "error", name: text.replace(/^turn ended with the goal unproven:\s*/i, "Goal not proven: "), status: "error" });
      } else if (text) {
        this.addActivity({ id: uid("info"), kind: "info", name: text, status: "done" });
      }
    } else if (kind === "error") {
      const detail = event.err || event.error || event.text || "Runtime error";
      if (this.activePruneId && /^pruner:/i.test(detail)) {
        this.finishPrune("error", detail);
        this.meta.status = "Pruning skipped; continuing";
      } else {
        this.addActivity({ id: `error-${Date.now()}`, kind: "error", name: detail, status: "error" });
      }
    } else if (kind === "usage") {
      const usage = normalizeUsage(event.usage);
      const previous = this.meta.usage || {};
      this.meta.usage = {
        ...previous,
        prompt: (previous.prompt || 0) + usage.prompt,
        completion: (previous.completion || 0) + usage.completion,
        cost: (previous.cost || 0) + usage.cost,
        cached: (previous.cached || 0) + usage.cached,
        requests: (previous.requests || 0) + 1,
        lastPrompt: usage.prompt,
        lastCompletion: usage.completion
      };
    }
    this.post({ type: "meta", meta: this.meta, busy: this.busy });
  }

  upsertTool(rawTool, kind, error) {
    const assistant = this.findMessage(this.activeAssistantId);
    if (!assistant) return;
    const tool = normalizeTool(rawTool);
    this.meta.status = kind === "tool_call" ? `Running ${tool.name || "tool"}` : kind === "tool_error" ? `Tool failed: ${tool.name || "tool"}` : `Finished ${tool.name || "tool"}`;
    const events = assistant.events || [];
    let item = events.find((event) => event.id === tool.id && event.kind === "tool");
    if (!item) {
      // Text streamed before a call is the model talking between steps, not the answer.
      if (assistant.content) {
        events.push({ id: uid("text"), kind: "text", reply: this.reply, text: assistant.content });
        assistant.content = "";
      }
      item = { id: tool.id || `tool-${Date.now()}`, kind: "tool", reply: this.reply, name: tool.name || "tool", args: tool.args, status: "running", result: "", startedAt: Date.now() };
      events.push(item);
    }
    if (tool.args) item.args = tool.args;
    addToolImages(item, argImages(item), this.meta.cwd);
    if (item.name === "direction_checkpoint") {
      const dir = extractDirectionCheckpoint(item.args);
      if (dir) this.meta.direction = dir;
    }
    if ((kind === "tool_result" || kind === "tool_error") && item.startedAt && item.ms == null) item.ms = Date.now() - item.startedAt;
    if (kind === "tool_result") {
      item.status = "done";
      item.result = tool.result || "";
      addToolImages(item, resultImages(item), this.meta.cwd);
      // The session log cannot tell which of these the call made, so the
      // journal keeps them for when the chat is reloaded.
      const since = (item.startedAt || Date.now()) - 1000;
      for (const image of addToolImages(item, mentionedPaths(item, this.meta.cwd, IMAGE_PATH), this.meta.cwd, since)) {
        this.recordEvent({ kind: "tool_progress", tool: { ID: item.id, Name: item.name }, text: `[screenshot saved to ${image.path}]` });
      }
      if (isWriteTool(item.name)) this.showFiles(item, [toolFilePath(item, this.meta.cwd)].filter((file) => file && OUTPUT_TYPES.test(file)), since, true);
      else this.showFiles(item, mentionedPaths(item, this.meta.cwd, OUTPUT_PATH), since);
    } else if (kind === "tool_error") {
      item.status = "error";
      item.result = error || tool.result || "Tool failed";
    }
    assistant.events = events;
    this.post({ type: "messageUpdate", message: assistant });
    this.post({ type: "meta", meta: this.meta, busy: this.busy });
  }

  // showFiles puts files the agent produced on a call and in the journal, so
  // their cards survive a reload.
  showFiles(item, paths, since, createdOnly = false) {
    const added = addToolFiles(item, paths, this.meta.cwd, since, createdOnly);
    for (const file of added) this.recordEvent({ kind: "tool_progress", tool: { ID: item.id, Name: item.name }, text: `[file saved to ${file.path}]` });
    return added;
  }

  // The answer names what it made; any file created in this turn counts,
  // whatever its type.
  showAnswerFiles(assistant) {
    const calls = (assistant?.events || []).filter((event) => event.kind === "tool");
    const item = calls[calls.length - 1];
    if (!item || !assistant.content) return;
    const shown = new Set(calls.flatMap((event) => [...(event.files || []), ...(event.images || [])].map((file) => file.path)));
    for (const event of calls) if (isWriteTool(event.name)) shown.add(path.resolve(toolFilePath(event, this.meta.cwd) || "."));
    const named = findPaths(assistant.content, ANY_PATH, [this.meta.cwd || "."]).filter((file) => !shown.has(file));
    this.showFiles(item, named, (Date.parse(assistant.createdAt) || Date.now()) - 1000, true);
  }

  // Chrome saves to the Downloads folder without telling the runtime, so a
  // turn that uses the browser shows whatever lands there.
  watchDownloads() {
    this.stopDownloads();
    const dir = this.downloadsDir || path.join(os.homedir(), "Downloads");
    try {
      const watch = { dir, known: new Set(fs.readdirSync(dir)), since: Date.now() - 1000, sessionPath: this.sessionPath, pending: false };
      watch.watcher = fs.watch(dir, { persistent: false }, () => {
        clearTimeout(watch.timer);
        watch.timer = setTimeout(() => {
          if (this.downloads !== watch) return;
          this.scanDownloads();
          if (!this.busy && !watch.pending) this.stopDownloads();
        }, 150);
      });
      watch.watcher.on("error", () => this.stopDownloads());
      this.downloads = watch;
    } catch { /* no Downloads folder */ }
  }

  stopDownloads() {
    clearTimeout(this.downloads?.timer);
    this.downloads?.watcher?.close();
    this.downloads = undefined;
  }

  scanDownloads() {
    const watch = this.downloads;
    if (!watch) return;
    if (!this.busy && watch.sessionPath && watch.sessionPath !== this.sessionPath) return this.stopDownloads();
    const message = this.messages.filter((m) => m.role === "assistant").pop();
    const calls = (message?.events || []).filter((event) => event.kind === "tool");
    if (!calls.some((event) => BROWSER_ACTIONS.has(event.name))) return;
    let names = [];
    try { names = fs.readdirSync(watch.dir).filter((name) => !watch.known.has(name)); } catch { return; }
    watch.pending = names.some((name) => PARTIAL_DOWNLOAD.test(name));
    const item = calls[calls.length - 1];
    let changed = false;
    for (const name of names) {
      const file = path.join(watch.dir, name);
      // Chrome holds the final name with an empty file until the data is in.
      if (PARTIAL_DOWNLOAD.test(name) || !this.showFiles(item, [file], watch.since).length) continue;
      watch.known.add(name);
      changed = true;
    }
    if (changed) this.post({ type: "messageUpdate", message });
  }

  async revealFile(filePath) {
    if (!filePath || !fs.existsSync(filePath)) {
      vscode.window.showInformationMessage("That file is no longer on disk.");
      return;
    }
    await vscode.commands.executeCommand("revealFileInOS", vscode.Uri.file(filePath));
  }

  // Opens a file in its own app. Programs and scripts are only revealed: a
  // click in the chat must never run something just downloaded.
  async openFile(filePath) {
    if (!filePath || !fs.existsSync(filePath) || !SAFE_TO_OPEN.test(filePath)) return await this.revealFile(filePath);
    await vscode.env.openExternal(vscode.Uri.file(filePath));
  }

  addActivity(activity) {
    const assistant = this.findMessage(this.activeAssistantId);
    if (!assistant) return;
    assistant.events = [...(assistant.events || []), activity];
    this.post({ type: "messageUpdate", message: assistant });
  }

  startPrune(event, name, detail) {
    if (this.activePruneId) this.finishPrune("done", "");
    this.activePruneId = uid("prune");
    this.addActivity({ id: this.activePruneId, kind: "prune", name, status: "running", detail });
  }

  finishPrune(status, detail) {
    const assistant = this.findMessage(this.activeAssistantId);
    const item = assistant?.events?.find((event) => event.id === this.activePruneId);
    if (item) {
      item.status = status;
      item.detail = detail || item.detail;
      this.post({ type: "messageUpdate", message: assistant });
    }
    this.activePruneId = "";
  }

  findMessage(id) {
    return this.messages.find((message) => message.id === id);
  }

  outputAssistant() {
    let assistant = this.findMessage(this.activeAssistantId);
    if (!assistant || !this.assistantBlockEnded) return assistant;
    assistant = { id: uid("assistant"), role: "assistant", content: "", reasoning: "", events: [], status: "running", createdAt: new Date().toISOString() };
    this.messages.push(assistant);
    this.activeAssistantId = assistant.id;
    this.assistantBlockEnded = false;
    this.post({ type: "message", message: assistant });
    return assistant;
  }

  async ensureRuntime() {
    if (this.child && this.ready) return;
    if (this.startPromise) return this.startPromise;
    return this.startRuntime(this.sessionPath);
  }

  async command(type, payload = {}) {
    await this.ensureRuntime();
    const id = `cmd-${++this.sequence}`;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (!this.pending.delete(id)) return;
        reject(new Error(`Axon did not acknowledge ${type} within 30 seconds.`));
      }, 30000);
      this.pending.set(id, { resolve, reject, timer });
      this.child.stdin.write(`${JSON.stringify({ id, type, ...payload })}\n`, (error) => {
        if (!error) return;
        this.pending.delete(id);
        clearTimeout(timer);
        reject(error);
      });
    });
  }

  async run(text, rawAttachments = {}) {
    const prompt = String(text || "").trim();
    const images = Array.isArray(rawAttachments?.images) ? rawAttachments.images.filter(Boolean) : [];
    const files = Array.isArray(rawAttachments?.files) ? rawAttachments.files.filter(Boolean) : [];
    if ((!prompt && !images.length && !files.length) || this.busy) return;
    if (prompt.startsWith("/") && !prompt.startsWith("//") && !images.length && !files.length) {
      await this.runCommand(prompt);
      return;
    }
    if (images.length && !this.meta.vision) {
      throw new Error(`Model ${this.meta.model || "selected"} does not support image input. Switch to a Vision model or attach as a file path.`);
    }

    const attachments = buildMessageAttachments(images, files);
    const user = { id: uid("user"), role: "user", content: prompt, ...(attachments.length ? { attachments } : {}), createdAt: new Date().toISOString() };
    const assistant = { id: uid("assistant"), role: "assistant", content: "", reasoning: "", events: [], status: "running", createdAt: new Date().toISOString() };
    this.messages.push(user, assistant);
    this.activeAssistantId = assistant.id;
    this.watchDownloads();
    this.assistantBlockEnded = false;
    this.busy = true;
    this.meta.status = "Thinking";
    this.meta.error = "";
    this.post({ type: "message", message: user });
    this.post({ type: "message", message: assistant });
    this.post({ type: "meta", meta: this.meta, busy: true });
    const timeoutSeconds = vscode.workspace.getConfiguration("axon").get("timeoutSeconds", 1800);
    clearTimeout(this.turnTimer);
    this.turnTimer = setTimeout(() => {
      if (!this.busy || this.activeAssistantId !== assistant.id) return;
      assistant.status = "failed";
      assistant.notice = `Timed out after ${timeoutSeconds} seconds.`;
      this.activeAssistantId = "";
      this.busy = false;
      this.meta.status = "Timed out";
      this.output.appendLine(assistant.notice);
      this.hydrate();
      this.command("cancel")
        .catch((error) => this.output.appendLine(`Cancel failed: ${errorMessage(error)}`))
        .finally(() => {
          this.busy = false;
          this.meta.status = "Timed out";
          this.hydrate();
        });
    }, timeoutSeconds * 1000);
    try {
      const payload = { text: prompt };
      if (images.length) payload.images = images;
      if (files.length) payload.files = files;
      await this.command("step", payload);
    } catch (error) {
      clearTimeout(this.turnTimer);
      this.turnTimer = undefined;
      assistant.status = "failed";
      assistant.notice = errorMessage(error);
      this.busy = false;
      this.meta.status = "Failed";
      this.output.appendLine(`Turn failed: ${errorMessage(error)}`);
      this.post({ type: "messageUpdate", message: assistant });
      this.post({ type: "meta", meta: this.meta, busy: false });
    }
  }

  async runCommand(input) {
    const [name, ...rest] = input.trim().split(/\s+/);
    const command = name.toLowerCase();
    try {
      if (command === "/new") return await this.newChat();
      if (command === "/undo") return await this.undo();
      if (command === "/cd") return await this.changeCwd(rest.join(" "));
      if (command === "/pwd") return this.localNotice(this.meta.cwd || this.cwd());
      if (command === "/session") return this.post({ type: "showControls", section: "session" });
      if (command === "/model") return this.post({ type: "showControls", section: "model" });
      if (command === "/pruner" || command === "/explorer") return this.post({ type: "showControls", section: "context" });
      if (command === "/switch") return this.post({ type: "showChats" });
      if (command === "/trace") return await this.openTrace();
      if (command === "/timemap") return await openTimemap(this.output);
      if (command === "/config") return await this.openConfig();
      if (command === "/tui") return this.openTerminal();
      if (command === "/browser" || command === "/chrome") return await this.setupChromeExtension();
      if (command === "/agile") return await this.toggleAgile();
      if (command === "/maximizer") return await this.setMentor({ on: true, maximizer: !this.meta.maximizer });
      if (command === "/mentor") {
        const sub = (rest[0] || "").toLowerCase();
        if (sub === "login") return await this.openMentorLogin();
        if (["chatgpt", "claude", "gemini"].includes(sub)) return await this.setMentor({ on: true, provider: sub });
        return await this.setMentor({ on: !this.meta.mentor });
      }
      if (command === "/quit" || command === "/q" || command === "/exit") return this.stopRuntime();
      if (command === "/help" || command === "/h" || command === "/?") return this.post({ type: "showControls", section: "help" });
      this.localNotice(`Unknown command ${command}`);
    } catch (error) {
      vscode.window.showErrorMessage(errorMessage(error));
    }
  }

  localNotice(content) {
    const message = { id: uid("notice"), role: "assistant", content, events: [], status: "done", createdAt: new Date().toISOString(), local: true };
    this.messages.push(message);
    this.post({ type: "message", message });
  }

  async askFromInput() {
    const prompt = await vscode.window.showInputBox({ title: "Ask Axon", prompt: "Message", ignoreFocusOut: true });
    if (prompt) await this.run(prompt);
  }

  async cancel() {
    this.meta.status = "Stopping";
    this.hydrate();
    try { await this.command("cancel"); } catch (error) { vscode.window.showErrorMessage(errorMessage(error)); }
  }

  requireIdle() {
    if (this.busy) throw new Error("Stop the active turn before changing sessions or settings.");
  }

  async newChat() {
    this.requireIdle();
    // A chat nobody has written in is already a new chat.
    if (this.sessionPath && !this.messages.length && !this.bridgeState?.session?.turn) return this.clearChatView();
    const env = this.effectiveEnv("");
    const dataDir = env.AXON_DATA_DIR;
    const name = path.basename(this.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "axon";
    const newPath = this.emptySessionPath() || path.join(dataDir, "sessions", `${name}-${crypto.randomBytes(6).toString("hex")}.json`);
    await this.command("switch_session", { path: newPath });
    this.sessionPath = newPath;
    this.context.workspaceState.update(sessionKey(this.chatId), newPath);
    this.clearChatView();
  }

  // A saved chat of this folder with no turns, not open in another chat view.
  emptySessionPath() {
    const open = new Set([...controllers.values()].filter((c) => c !== this).map((c) => c.sessionPath));
    return (this.meta.sessions || []).find((s) => s.path && s.turn === 0 && s.cwd && path.resolve(s.cwd) === path.resolve(this.cwd()) && !open.has(s.path))?.path || "";
  }

  async resetSession() {
    this.requireIdle();
    await this.command("reset");
    this.clearChatView();
  }

  // A chat switch starts the view clean: nothing measured, shown or opened in
  // the previous chat carries over. The bridge state is already per session;
  // this is what only the extension holds.
  clearChatView(messages = []) {
    this.messages = messages;
    this.activeAssistantId = "";
    this.activePruneId = "";
    this.assistantBlockEnded = false;
    this.meta.notice = "";
    this.meta.error = "";
    this.meta.direction = null;
    if (this.meta.usage) this.meta.usage = { ...this.meta.usage, lastPrompt: 0, lastCompletion: 0 };
    this.hydrate();
    this.post({ type: "sessionHistory", path: this.sessionPath, messages: this.messages });
  }

  async undo(expectedPath = "") {
    if (this.busy) throw new Error("Stop the active Axon turn before undoing an edit.");
    const edit = lastEdit(this.meta.edits) || lastSessionEdit(this.meta.sessionPath || this.sessionPath);
    const targetPath = editPath(edit);
    if (expectedPath && (!targetPath || path.resolve(expectedPath) !== path.resolve(targetPath))) {
      throw new Error("That write is no longer the latest edit. Undo newer writes first.");
    }
    this.meta.status = "Undoing edit";
    this.meta.undoing = true;
    this.hydrate();
    try {
      await this.command("undo");
      await this.command("get_state");
      this.loadCanonicalHistory();
      const target = editPath(edit);
      this.localNotice(target ? `Restored ${target} byte for byte.` : "Restored the last Axon edit byte for byte.");
    } finally {
      this.meta.undoing = false;
      this.meta.status = this.busy ? "Working" : "Ready";
      this.hydrate();
    }
  }

  async changeCwd(cwd) {
    this.requireIdle();
    if (!cwd) throw new Error("A working directory is required.");
    await this.command("change_cwd", { path: cwd });
  }

  async selectSession(sessionPath) {
    this.requireIdle();
    if (!sessionPath) return;
    if (sessionPath === this.sessionPath) {
      this.loadCanonicalHistory(sessionPath);
      return;
    }
    await this.command("switch_session", { path: sessionPath });
    this.sessionPath = sessionPath;
    this.meta.sessionPath = sessionPath;
    await this.context.workspaceState.update(sessionKey(this.chatId), sessionPath);
    this.clearChatView();
    this.loadCanonicalHistory(sessionPath);
  }

  async selectModel(provider, model) {
    this.requireIdle();
    await this.command("select_model", { provider, model });
  }

  async setBrowser(on) {
    this.requireIdle();
    await this.command("set_browser", { on: Boolean(on) });
    await this.startRuntime(this.sessionPath);
  }

  // toggleAgile flips axon.mode between default and agile. The mode is read
  // when axon starts, so the runtime restarts on the same session.
  async toggleAgile() {
    this.requireIdle();
    const config = vscode.workspace.getConfiguration("axon");
    const next = config.get("mode", "default") === "agile" ? "default" : "agile";
    await config.update("mode", next, vscode.ConfigurationTarget.Global);
    await this.startRuntime(this.sessionPath);
    this.localNotice(next === "agile" ? "Agile mode on: short structured thinking, fast actions." : "Agile mode off.");
  }

  async setMentor(opts = {}) {
    this.requireIdle();
    const payload = {};
    if (typeof opts.on === "boolean") payload.on = opts.on;
    if (opts.provider) payload.provider = String(opts.provider);
    if (typeof opts.maximizer === "boolean") payload.maximizer = opts.maximizer;
    await this.command("set_mentor", payload);
    await this.startRuntime(this.sessionPath);
  }

  startHubStatusPoll() {
    if (this.hubPollTimer) return;
    const tick = () => {
      this.refreshChromeHubStatus();
      this.hubPollTimer = setTimeout(tick, 4000);
      this.hubPollTimer?.unref?.();
    };
    tick();
  }

  refreshChromeHubStatus() {
    let httpMod;
    try { httpMod = require("node:http"); } catch { return; }
    const req = httpMod.get({ host: "127.0.0.1", port: 19335, path: "/status", timeout: 500 }, (res) => {
      let raw = "";
      res.setEncoding("utf8");
      res.on("data", (c) => { raw += c; });
      res.on("end", () => {
        try {
          const st = JSON.parse(raw);
          const connected = Boolean(st?.extensionConnected);
          if (this.meta.chromeExtensionConnected !== connected) {
            this.meta.chromeExtensionConnected = connected;
            this.post({ type: "meta", meta: this.meta, busy: this.busy });
          }
        } catch { /* ignore */ }
      });
    });
    req.on("error", () => {});
    req.on("timeout", () => req.destroy());
    req.unref?.();
  }

  // checkEnvOffer asks axon whether daemons run on other machines but not on
  // this one; the Environment card then offers to install one here.
  checkEnvOffer() {
    if (this.envOfferChecked || typeof childProcess.execFile !== "function") return;
    this.envOfferChecked = true;
    try {
      childProcess.execFile(this.executable, ["env", "offer", "-json"], { windowsHide: true, timeout: 10000 }, (err, out) => {
        if (err) return this.output.appendLine(`axon env offer: ${errorMessage(err)}`);
        try {
          const offer = JSON.parse(String(out) || "{}");
          if (!offer.others?.length) return;
          this.meta.envOffer = { names: offer.others.map((e) => e.name), folder: offer.folder };
          this.post({ type: "meta", meta: this.meta, busy: this.busy });
        } catch (e) { this.output.appendLine(`axon env offer: unreadable answer: ${errorMessage(e)}`); }
      });
    } catch (e) { this.output.appendLine(`axon env offer: ${errorMessage(e)}`); }
  }

  // answerEnvOffer runs `axon env install` or `axon env decline` and shows
  // what it said in place of the offer.
  answerEnvOffer(install) {
    const sub = install ? "install" : "decline";
    this.meta.envOffer = null;
    this.meta.envNote = install ? "Installing axon env…" : "";
    this.post({ type: "meta", meta: this.meta, busy: this.busy });
    childProcess.execFile(this.executable, ["env", sub], { windowsHide: true, timeout: 30000 }, (err, out, errOut) => {
      const said = String(err ? (errOut || errorMessage(err)) : out).trim();
      this.output.appendLine(`axon env ${sub}: ${said}`);
      this.meta.envNote = install ? said : "";
      this.post({ type: "meta", meta: this.meta, busy: this.busy });
    });
  }

  async setupChromeExtension() {
    const scriptPath = syncMentorBridgeScript();
    const realHome = process.env.SNAP_REAL_HOME || os.homedir();
    const extDir = path.join(realHome, ".config", "axon", "chrome-extension");
    const nodeBin = onPath(process.platform === "win32" ? "node.exe" : "node") || process.execPath;
    try {
      const child = childProcess.spawn(nodeBin, [scriptPath, "--status"], {
        cwd: this.cwd(), env: cleanBrowserEnv(), shell: false, windowsHide: true, detached: true, stdio: "ignore"
      });
      child.unref?.();
    } catch { /* ignore */ }
    try { await vscode.env?.clipboard?.writeText(extDir); } catch { /* ignore */ }
    try {
      const manifestUri = vscode.Uri.file(path.join(extDir, "manifest.json"));
      await vscode.commands.executeCommand("revealFileInOS", manifestUri);
    } catch { /* ignore */ }
    vscode.window.showInformationMessage(
      `Extension path copied (${extDir})! In your existing Chrome → chrome://extensions → Load unpacked → Paste (Ctrl+V). Uses isolated Tab Groups, zero debugging.`
    );
  }

  async openMentorLogin() {
    const scriptPath = syncMentorBridgeScript();
    if (!this.meta.chromeExtensionConnected) {
      return await this.setupChromeExtension();
    }
    const nodeBin = onPath(process.platform === "win32" ? "node.exe" : "node") || process.execPath;
    const child = childProcess.spawn(nodeBin, [scriptPath, "--open-login"], {
      cwd: this.cwd(), env: cleanBrowserEnv(), shell: false, windowsHide: true, detached: true, stdio: "ignore"
    });
    child.unref?.();
    vscode.window.showInformationMessage("Opened ChatGPT, Claude & Gemini Web inside the 'Axon · Mentor' Tab Group in your existing Chrome.");
  }

  // OpenRouter catalog: search, favourites and provider routes. Results go to
  // the webview as modelResults / endpointResults.
  async searchModels(query, filter, provider) {
    const res = await this.command("models", { provider: provider || this.meta.provider || "", query: String(query || ""), filter: filter === "free" ? "free" : "" });
    const data = { ...(res.data || {}) };
    if (!this.catalogVision) this.catalogVision = new Map();
    for (const list of [data.models, data.favorites, data.free]) {
      for (const item of list || []) {
        if (item?.id) {
          if (typeof item.vision !== "boolean") item.vision = inferModelVision(item.id);
          this.catalogVision.set(item.id, item.vision);
        }
      }
    }
    if (this.meta.model && this.catalogVision.has(this.meta.model)) {
      const v = this.catalogVision.get(this.meta.model);
      if (this.meta.vision !== v) {
        this.meta.vision = v;
        this.post({ type: "meta", meta: this.meta, busy: this.busy });
      }
    }
    if (filter === "vision" && Array.isArray(data.models)) {
      data.models = data.models.filter((m) => m.vision);
    }
    this.post({ type: "modelResults", data });
  }

  async pickAttachments() {
    const filters = this.meta.vision
      ? { "Images & Files": ["*"], "Images": ["png", "jpg", "jpeg", "webp", "gif"] }
      : { "Files": ["*"] };
    const uris = await vscode.window.showOpenDialog({
      canSelectMany: true,
      canSelectFiles: true,
      canSelectFolders: false,
      openLabel: "Attach",
      defaultUri: vscode.Uri.file(this.meta.cwd || this.cwd()),
      filters
    });
    if (!uris || !uris.length) return;
    const items = [];
    for (const uri of uris) {
      const item = inspectAttachmentPath(uri.fsPath, this.meta.vision);
      if (item) items.push(item);
    }
    if (items.length) this.post({ type: "attachmentsAdded", items });
  }

  stageAttachment(payload = {}) {
    const rawData = String(payload.data || "");
    if (!rawData) return;
    const buf = Buffer.from(rawData, "base64");
    if (!buf.length) return;
    if (buf.length > MAX_IMAGE_BYTES) throw new Error("Attachment exceeds the 8 MB limit.");
    const dir = path.join(this.effectiveEnv().AXON_DATA_DIR, "attachments"); // kept with the sessions, not in temp
    fs.mkdirSync(dir, { recursive: true });
    const safeName = sanitizeAttachmentName(payload.name, payload.mime);
    const target = path.join(dir, `${Date.now()}-${crypto.randomBytes(3).toString("hex")}-${safeName}`);
    fs.writeFileSync(target, buf);
    const isImg = isImageExtension(target) || String(payload.mime || "").startsWith("image/");
    const mime = isImg ? (String(payload.mime || "").startsWith("image/") ? payload.mime : mimeForImage(target)) : "";
    const item = {
      path: target,
      name: safeName,
      kind: isImg ? "image" : "file",
      size: buf.length,
      preview: isImg ? `data:${mime};base64,${rawData}` : ""
    };
    this.post({ type: "attachmentsAdded", items: [item] });
  }

  async openAttachment(filePath) {
    if (!filePath || !fs.existsSync(filePath)) {
      vscode.window.showInformationMessage("Attachment file is no longer on disk.");
      return;
    }
    await vscode.commands.executeCommand("vscode.open", vscode.Uri.file(filePath));
  }

  async toggleFavorite(model, on) {
    await this.command("favorite", { model, on: Boolean(on) });
  }

  async loadEndpoints(model, provider) {
    const res = await this.command("endpoints", { provider: provider || this.meta.provider || "", model: model || this.meta.model || "" });
    this.post({ type: "endpointResults", data: res.data || null });
  }

  // The next request as the model will see it. The runtime answers commands
  // only between turns, so during one the view says so and asks again after.
  async loadContext() {
    if (this.busy) {
      this.post({ type: "contextResults", data: null, busy: true });
      return;
    }
    const res = await this.command("context");
    this.post({ type: "contextResults", data: res.data || null, busy: false });
  }

  async selectRoute(route) {
    this.requireIdle();
    await this.command("select_route", { route: route || "" });
    await this.loadEndpoints(this.meta.model);
  }

  async setReasoningEffort(effort) {
    this.requireIdle();
    const val = String(effort || "");
    await this.command("set_reasoning_effort", { reasoning_effort: val });
    this.meta.reasoningEffort = val;
    this.hydrate();
  }

  async selectPruner(provider, model) {
    this.requireIdle();
    await this.command("select_pruner", { provider, model });
  }

  async selectExplorer(provider, model) {
    this.requireIdle();
    await this.command("select_explorer", { provider, model });
  }

  async setPruneMode(mode) {
    this.requireIdle();
    await this.command("set_prune_mode", { mode });
  }

  async setContextLimit(tokens) {
    this.requireIdle();
    await this.command("set_context_limit", { tokens });
  }

  loadCanonicalHistory(explicitPath = "") {
    const sessionPath = explicitPath || this.meta.sessionPath || this.sessionPath;
    if (!sessionPath || !fs.existsSync(sessionPath)) {
      this.messages = [];
      this.hydrate();
      return;
    }
    try {
      const history = readSessionHistory(sessionPath);
      attachToolSteps(history.messages, this.ledger?.rows || []);
      this.messages = history.messages;
      this.meta.sessionTitle = history.title;
      this.meta.cwd = history.cwd || this.meta.cwd;
      this.meta.turn = history.turn;
      this.meta.messageCount = history.messageCount;
      this.meta.edits = history.edits;
      this.meta.direction = history.direction || null;
      this.hydrate();
      this.post({ type: "sessionHistory", path: sessionPath, messages: history.messages });
    } catch (error) {
      this.output.appendLine(`Session load error: ${errorMessage(error)}`);
    }
  }

  async openTrace() { await openPath(this.tracePath, "No Axon trace is available yet."); }
  async openSession() { await openPath(this.meta.sessionPath || this.sessionPath, "No Axon session is selected."); }

  async openConfig() {
    const configPath = expandHome(vscode.workspace.getConfiguration("axon").get("configPath", "")) ||
      [path.join(this.cwd(), "axon.yaml"), process.env.AXON_CONFIG || path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "axon", "axon.yaml")].find(fs.existsSync);
    await openPath(configPath, "No Axon config file was found.");
  }

  openTerminal() {
    const executable = resolveExecutable(vscode.workspace.getConfiguration("axon").get("executablePath", "axon"), (message) => this.output.appendLine(message));
    const terminal = vscode.window.createTerminal({ name: "Axon", ...(process.platform === "win32" ? { shellPath: "powershell.exe" } : {}), cwd: this.meta.cwd || this.cwd(), env: this.effectiveEnv(this.sessionPath) });
    terminal.show();
    terminal.sendText((process.platform === "win32" ? "& " : "") + shellQuote(executable));
  }

  stopRuntime() {
    this.child?.stdin.end();
    this.meta.status = "Stopped";
    this.hydrate();
  }

  // Dictation: reuse the Android Remote Workstation gateway's speech service.
  // The gateway already owns the Claude voice token, the WebSocket relay and
  // the PCM framing; Axon just opens a WS to it and pipes base64 16 kHz PCM
  // chunks, the same protocol the phone app uses. Webviews are denied the
  // mic, so where the host can record (Windows) it captures itself; elsewhere
  // the webview captures and forwards chunks via dictationChunk messages.
  gatewayUrl() {
    const cfg = vscode.workspace.getConfiguration("axon");
    return cfg.get("dictationGatewayUrl", "ws://127.0.0.1:8765");
  }

  gatewayToken() {
    const cfg = vscode.workspace.getConfiguration("axon");
    const explicit = cfg.get("dictationToken", "").trim();
    if (explicit) return explicit;
    try {
      const fsLocal = require("fs");
      const home = require("os").homedir();
      const tokenFile = require("path").join(home, ".android-remote-workstation", "token");
      return fsLocal.readFileSync(tokenFile, "utf8").trim();
    } catch { return ""; }
  }

  async startDictation() {
    // The gateway keeps the socket open after speech_final, so each dictation
    // starts on a fresh connection rather than silently reusing a spent one.
    if (this.dictationWs) { const old = this.dictationWs; this.dictationWs = undefined; try { old.close(); } catch {} }
    this.stopHostMic();
    const token = this.gatewayToken();
    if (!token) { vscode.window.showErrorMessage("Axon: dictation gateway token not found. Configure axon.dictationToken or pair the Android Remote Workstation gateway."); this.post({ type: "dictationError", message: "no-token" }); return; }
    this.post({ type: "dictationState", recording: false, disabled: true });
    const WebSocketCtor = this.WebSocket || global.WebSocket || require("ws");
    const ws = new WebSocketCtor(this.gatewayUrl());
    this.dictationWs = ws;
    ws.onopen = () => {
      ws.send(JSON.stringify({ type: "auth", token }));
      ws.send(JSON.stringify({ type: "speech_start", language: "en" }));
    };
    ws.onmessage = (event) => {
      let d;
      try { d = JSON.parse(typeof event.data === "string" ? event.data : event.data.toString()); } catch { return; }
      if (d.type === "speech_ready") this.startHostMic(ws);
      else if (d.type === "speech_partial") this.post({ type: "dictationPartial", text: d.text || "" });
      else if (d.type === "speech_final") { this.post({ type: "dictationFinal", text: d.text || "" }); if (this.dictationWs === ws) this.dictationWs = undefined; try { ws.close(); } catch {} }
      else if (d.type === "speech_error") this.dictationFailed(d.message || "speech error");
    };
    let failed = false;
    ws.onerror = () => { failed = true; this.dictationFailed(`speech gateway unreachable at ${this.gatewayUrl()}`); };
    ws.onclose = (event) => {
      if (this.dictationWs !== ws && this.dictationWs) return; // superseded by a newer dictation
      this.stopHostMic();
      this.dictationWs = undefined;
      if (!failed && event && event.code === 1008) this.dictationFailed(`gateway rejected the pairing token (${event.reason || "1008"})`);
      else this.post({ type: "dictationState", recording: false, disabled: false });
    };
  }

  startHostMic(ws) {
    if (!micCapture.supported()) { this.post({ type: "dictationState", recording: true, disabled: false }); return; }
    this.stopHostMic();
    this.dictationMic = micCapture.startCapture({
      spawn: childProcess.spawn,
      onChunk: (b64) => { if (this.dictationWs === ws) this.forwardAudioChunk(b64); },
      onReady: () => this.post({ type: "dictationState", recording: true, disabled: false, host: true }),
      onError: (message) => { this.dictationMic = undefined; this.dictationFailed(`microphone: ${message}`); if (ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_abort" })); },
    });
  }

  stopHostMic() {
    if (this.dictationMic) { this.dictationMic.stop(); this.dictationMic = undefined; }
  }

  dictationFailed(message) {
    this.stopHostMic();
    this.output.appendLine(`[dictation] ${message}`);
    vscode.window.showErrorMessage(`Axon dictation: ${message}`);
    this.post({ type: "dictationError", message });
    this.post({ type: "dictationState", recording: false, disabled: false });
  }

  forwardAudioChunk(b64) {
    if (!this.dictationWs || this.dictationWs.readyState !== 1) return;
    this.dictationWs.send(JSON.stringify({ type: "speech_chunk", data: b64 }));
  }

  async stopDictation() {
    const ws = this.dictationWs;
    this.stopHostMic();
    if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_stop" }));
    this.post({ type: "dictationState", recording: false, disabled: false });
  }

  async abortDictation() {
    const ws = this.dictationWs;
    this.stopHostMic();
    if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_abort" }));
    this.post({ type: "dictationState", recording: false, disabled: false });
  }

  async openToolPath(tool) {
    const args = parseArgs(tool.args);
    const candidate = args.path || args.file;
    if (!candidate) return;
    const absolute = path.isAbsolute(candidate) ? candidate : path.join(this.meta.cwd || this.cwd(), candidate);
    await openPath(absolute, `File not found: ${candidate}`);
  }

  async openDiff(filePath) {
    if (!filePath || !fs.existsSync(filePath)) return;
    const sessionPath = this.meta.sessionPath || this.sessionPath;
    let before = "";
    try {
      const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
      const edit = [...(session.edits || [])].reverse().find((item) => item.Path === filePath || item.path === filePath);
      before = edit?.Before ?? edit?.before ?? "";
    } catch {}
    const language = languageForPath(filePath);
    const beforeDoc = await vscode.workspace.openTextDocument({ content: before, language });
    await vscode.commands.executeCommand("vscode.diff", beforeDoc.uri, vscode.Uri.file(filePath), `${path.basename(filePath)} - Axon change`);
  }

  runtimeFailed(child, error) {
    if (child !== this.child) return;
    clearTimeout(this.startTimer);
    this.startTimer = undefined;
    this.rejectStart?.(error);
    this.failRuntime(error);
    this.meta.status = "Unavailable";
    this.meta.error = errorMessage(error);
    this.hydrate();
  }

  runtimeClosed(child, code) {
    if (child !== this.child) return;
    const wasBusy = this.busy;
    this.child = undefined;
    this.ready = false;
    this.startPromise = undefined;
    clearTimeout(this.startTimer);
    this.startTimer = undefined;
    const error = new Error(code && code !== 0 ? `Axon runtime exited with code ${code}.` : "Axon runtime closed.");
    this.rejectStart?.(error);
    this.failRuntime(error);
    this.meta.status = code && code !== 0 ? "Unavailable" : "Stopped";
    this.meta.error = wasBusy || (code && code !== 0) ? error.message : "";
    this.hydrate();
  }

  failRuntime(error) {
    this.recordEvent({ kind: "runtime_error", error: error.message });
    clearTimeout(this.turnTimer);
    this.turnTimer = undefined;
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.pending.clear();
    const assistant = this.findMessage(this.activeAssistantId);
    if (assistant) {
      assistant.status = "failed";
      assistant.notice = error.message;
    }
    this.activeAssistantId = "";
    this.busy = false;
    this.output.appendLine(error.message);
  }
}

class AxonViewProvider {
  constructor(controller) {
    this.controller = controller;
    this.views = new Set();
  }

  resolveWebviewView(view) {
    this.views.add(view);
    view.onDidDispose(() => this.views.delete(view));
    // Commands act on the chat last looked at, never on the other one.
    activeController = this.controller;
    if (typeof view.onDidChangeVisibility === "function") {
      view.onDidChangeVisibility(() => { if (view.visible) activeController = this.controller; });
    }
    view.webview.options = { enableScripts: true };
    view.webview.html = webviewHtml(view.webview);
    this.controller.initialize();
    bindWebview(this.controller, view.webview);
  }

  post(message) {
    for (const view of this.views) view.webview.postMessage(message);
  }
}

// One message handler for every chat, whether it lives in a sidebar view or in
// a panel of its own. The controller is bound in, so a message always reaches
// the chat it came from and never the other one.
function bindWebview(controller, webview) {
  webview.onDidReceiveMessage(async (message) => {
    try {
      switch (message.type) {
        case "ready": return controller.hydrate();
        case "ask": return await controller.run(message.prompt, { images: message.images, files: message.files });
        case "pickAttachments": return await controller.pickAttachments();
        case "stageAttachment": return controller.stageAttachment(message);
        case "loadImage": {
          const preview = readToolImage(message.path);
          if (!preview) controller.output.appendLine(`Picture not readable on ${os.hostname()}: ${message.path} (${fs.existsSync(message.path) ? fs.statSync(message.path).size + " bytes" : "missing"})`);
          return void webview.postMessage({ type: "image", key: message.key, preview });
        }
        case "openAttachment": return await controller.openAttachment(message.path);
        case "openFile": return await controller.openFile(message.path);
        case "revealFile": return await controller.revealFile(message.path);
        case "cancel": return await controller.cancel();
        case "newChat": return await openNewChat();
        case "resetSession": return await controller.resetSession();
        case "undo": return await controller.undo(message.path || "");
        case "changeCwd": return await controller.changeCwd(message.path);
        case "selectSession": return await controller.selectSession(message.path);
        case "selectModel": return await controller.selectModel(message.provider, message.model);
        case "setBrowser": return await controller.setBrowser(message.on);
        case "setMentor": return await controller.setMentor(message);
        case "toggleAgile": return await controller.toggleAgile();
        case "openMentorLogin": return await controller.openMentorLogin();
        case "setupChromeExtension": return await controller.setupChromeExtension();
        case "envInstall": return controller.answerEnvOffer(true);
        case "envDecline": return controller.answerEnvOffer(false);
        case "selectPruner": return await controller.selectPruner(message.provider, message.model);
        case "selectExplorer": return await controller.selectExplorer(message.provider, message.model);
        case "modelsSearch": return await controller.searchModels(message.query, message.filter, message.provider);
        case "toggleFavorite": return await controller.toggleFavorite(message.model, message.on);
        case "loadEndpoints": return await controller.loadEndpoints(message.model, message.provider);
        case "loadContext": return await controller.loadContext();
        case "selectRoute": return await controller.selectRoute(message.route);
        case "setReasoningEffort": return await controller.setReasoningEffort(message.effort);
        case "setPruneMode": return await controller.setPruneMode(message.mode);
        case "setContextLimit": return await controller.setContextLimit(message.tokens);
        case "command": return await controller.runCommand(message.command);
        case "openTrace": return await controller.openTrace();
        case "openEventLog": return await controller.openEventLog();
        case "openSession": return await controller.openSession();
        case "openConfig": return await controller.openConfig();
        case "openTerminal": return controller.openTerminal();
        case "stopRuntime": return controller.stopRuntime();
        case "openToolPath": return await controller.openToolPath(message.tool || {});
        case "openDiff": return await controller.openDiff(message.path);
        case "dictationStart": return await controller.startDictation();
        case "dictationStop": return await controller.stopDictation();
        case "dictationAbort": return await controller.abortDictation();
        case "dictationChunk": return controller.forwardAudioChunk(message.data || "");
        case "checkReleases": return void updater?.check();
        case "installRelease": return void updater?.install(String(message.tag || ""));
        case "skipRelease": return void updater?.skip();
        case "reloadWindow": return void vscode.commands.executeCommand("workbench.action.reloadWindow");
        case "restart": return await controller.startRuntime(controller.sessionPath);
      }
    } catch (error) {
      vscode.window.showErrorMessage(errorMessage(error));
    }
  });
}

function webviewHtml(webview) {
  const nonce = crypto.randomBytes(16).toString("hex");
  const css = fs.readFileSync(path.join(__dirname, "media", "webview.css"), "utf8");
  const js = fs.readFileSync(path.join(__dirname, "media", "webview.js"), "utf8");
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${webview.cspSource} data: blob:; style-src ${webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}';">
  <title>Axon</title>
  <style>
${css}
  </style>
</head>
<body>
  <script nonce="${nonce}">
${js}
  </script>
</body>
</html>`;
}

const MAX_TOOL_STEPS = 200;

function toolLabel(name) {
  return name ? name.charAt(0).toUpperCase() + name.slice(1) : "Tool";
}

// The session log keeps calls and results, not the steps inside a call; the
// event journal has them. Re-attach them so an Explore row still lists what
// the explorer did after the turn ends or the chat is reopened.
function attachToolSteps(messages, rows) {
  const steps = new Map();
  for (const row of rows) {
    if (row.kind !== "tool_progress" || !row.text) continue;
    const id = row.tool?.ID || row.tool?.id;
    if (!id) continue;
    if (!steps.has(id)) steps.set(id, []);
    steps.get(id).push(row.text);
  }
  if (!steps.size) return;
  for (const message of messages) {
    for (const event of message.events || []) {
      if (event.kind !== "tool" || !steps.has(event.id)) continue;
      const rows = steps.get(event.id);
      const texts = rows.filter((text) => !savedImages(text).length && !SAVED_FILE.test(text));
      if (texts.length) event.steps = texts.slice(-MAX_TOOL_STEPS);
      addToolImages(event, rows.flatMap(savedImages));
      addToolFiles(event, rows.map((text) => SAVED_FILE.exec(text)?.[1]).filter(Boolean));
    }
  }
}

// appendReplyText extends the thinking or text of the current model reply, or
// starts it, so each reply's reasoning stays where it happened in the flow.
function appendReplyText(message, kind, reply, text) {
  const events = message.events || (message.events = []);
  const last = events[events.length - 1];
  if (last && last.kind === kind && last.reply === reply) last.text += text;
  else if (text) events.push({ id: uid(kind), kind, reply, text });
}

function readSessionHistory(sessionPath) {
  const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
  const messages = [];
  const calls = new Map();
  let assistant;
  let reply = 0;
  for (const item of session.messages || []) {
    if (item.role === "system") {
      const reverted = sessionContent(item.content).match(/^\[the edit to (.+) was reverted;/);
      if (reverted) {
        const revertedPath = reverted[1];
        const write = messages.flatMap((message) => message.events || []).reverse().find((event) =>
          event.kind === "tool" && isWriteTool(event.name) && path.resolve(toolFilePath(event, session.cwd || "")) === path.resolve(revertedPath)
        );
        if (write) {
          write.status = "reverted";
          if (write.change) write.change.undoable = false;
        }
        messages.push({ id: item.id || uid("undo"), role: "assistant", content: "", notice: `Reverted ${revertedPath}.`, events: [], status: "done", createdAt: session.started_at || "", local: true });
        assistant = undefined;
      }
      continue;
    }
    if (item.role === "user") {
      const parsed = splitAttachedFiles(sessionContent(item.content));
      const attachments = buildMessageAttachments(item.images || [], parsed.files);
      messages.push({ id: item.id || uid("user"), role: "user", content: parsed.text, ...(attachments.length ? { attachments } : {}), createdAt: session.started_at || "" });
      assistant = undefined;
      continue;
    }
    if (item.role === "assistant") {
      // One block per turn; each assistant message is one model reply in it.
      if (!assistant) {
        assistant = { id: item.id || uid("assistant"), role: "assistant", content: "", events: [], status: "done", createdAt: session.started_at || "" };
        messages.push(assistant);
      }
      reply++;
      if (item.reasoning) appendReplyText(assistant, "thinking", reply, item.reasoning);
      if (assistant.content) {
        assistant.events.push({ id: uid("text"), kind: "text", reply: reply - 1, text: assistant.content });
        assistant.content = "";
      }
      const content = sessionContent(item.content);
      if (content && (item.tool_calls || []).length) assistant.events.push({ id: uid("text"), kind: "text", reply, text: content });
      else if (content) assistant.content = content;
      for (const call of item.tool_calls || []) {
        const name = call.function?.name || call.name || "tool";
        const rawArgs = call.function?.arguments || call.arguments || "";
        const event = { id: call.id || uid("tool"), kind: "tool", reply, name, args: rawArgs, result: "", status: "done" };
        assistant.events.push(event);
        if (call.id) calls.set(call.id, event);
      }
      continue;
    }
    if (item.role === "tool") {
      const event = calls.get(item.tool_call_id);
      if (event) {
        event.result = sessionContent(item.content);
        // The log records whether the call failed; a command's own exit code
        // shows on its row, and words like "error" in output are just output.
        event.status = item.tool_failed ? "error" : "done";
        addToolImages(event, [...argImages(event), ...resultImages(event)], session.cwd);
      }
    }
  }
  attachWriteEdits(messages, session);
  let direction = null;
  for (const m of messages) {
    for (const ev of m.events || []) {
      if (ev.kind === "tool" && ev.name === "direction_checkpoint") {
        const parsed = extractDirectionCheckpoint(ev.args);
        if (parsed) direction = parsed;
      }
    }
  }
  return {
    title: session.title || path.basename(sessionPath, path.extname(sessionPath)), cwd: session.cwd || "",
    turn: session.turn || messages.filter((message) => message.role === "user").length,
    messageCount: (session.messages || []).length,
    edits: Array.isArray(session.edits) ? session.edits : [],
    direction,
    messages: messages.slice(-160)
  };
}

function lastEdit(edits) {
  return Array.isArray(edits) && edits.length ? edits[edits.length - 1] : undefined;
}

function lastSessionEdit(sessionPath) {
  if (!sessionPath || !fs.existsSync(sessionPath)) return undefined;
  try {
    const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
    return lastEdit(session.edits);
  } catch {
    return undefined;
  }
}

function editPath(edit) {
  return edit?.Path || edit?.path || "";
}

function attachWriteEdits(messages, session) {
  const cwd = session.cwd || "";
  const edits = Array.isArray(session.edits) ? session.edits : [];
  const writes = messages.flatMap((message) => (message.events || []).filter((event) => event.kind === "tool" && isWriteTool(event.name)));
  const available = new Set(edits.map((_, index) => index));
  for (let writeIndex = writes.length - 1; writeIndex >= 0; writeIndex--) {
    const event = writes[writeIndex];
    const filePath = toolFilePath(event, cwd);
    if (!filePath) continue;
    let editIndex = -1;
    for (let index = edits.length - 1; index >= 0; index--) {
      if (available.has(index) && path.resolve(editPath(edits[index])) === path.resolve(filePath)) {
        editIndex = index;
        break;
      }
    }
    if (editIndex < 0) continue;
    available.delete(editIndex);
    event.change = changeForEvent(session, event, cwd, edits[editIndex], editIndex);
  }
}

// Tools that change a file: the standard edit and write_file, and the old
// write of sessions recorded before axon 2.28.
const WRITE_TOOLS = new Set(["write", "edit", "write_file"]);
function isWriteTool(name) {
  return WRITE_TOOLS.has(name);
}

function toolFilePath(event, cwd) {
  const args = parseArgs(event.args);
  const candidate = args.path || args.file;
  if (!candidate) return "";
  return path.isAbsolute(candidate) ? candidate : path.join(cwd, candidate);
}

function changeForEvent(session, event, cwd, edit, editIndex) {
  const filePath = toolFilePath(event, cwd);
  if (!filePath || !edit) return undefined;
  const before = edit?.Before ?? edit?.before ?? "";
  let after = "";
  let exists = true;
  try { after = fs.readFileSync(filePath, "utf8"); } catch { exists = false; }
  const delta = lineDelta(before, after);
  return {
    path: filePath,
    name: path.basename(filePath),
    relative: cwd ? path.relative(cwd, filePath) : filePath,
    added: delta.added,
    removed: delta.removed,
    exists,
    editIndex,
    undoable: editIndex === (session.edits || []).length - 1
  };
}

function lineDelta(before, after) {
  const left = String(before).split(/\r?\n/);
  const right = String(after).split(/\r?\n/);
  let start = 0;
  while (start < left.length && start < right.length && left[start] === right[start]) start++;
  let leftEnd = left.length - 1;
  let rightEnd = right.length - 1;
  while (leftEnd >= start && rightEnd >= start && left[leftEnd] === right[rightEnd]) {
    leftEnd--;
    rightEnd--;
  }
  return { removed: Math.max(0, leftEnd - start + 1), added: Math.max(0, rightEnd - start + 1) };
}

function normalizeTool(tool) {
  return { id: tool.ID || tool.id || "", name: tool.Name || tool.name || "", args: tool.Args || tool.args || "", result: tool.Result || tool.result || "" };
}

function normalizeUsage(usage = {}) {
  return {
    prompt: usage.PromptTokens || usage.prompt_tokens || 0,
    completion: usage.CompletionTokens || usage.completion_tokens || 0,
    cost: usage.Cost || usage.cost || 0,
    cached: usage.CachedTokens || usage.cached_tokens || 0
  };
}

function pruneDetail(prune = {}) {
  const before = prune.Before || prune.before || 0;
  const after = prune.After || prune.after || 0;
  const rejected = (prune.Rejected || prune.rejected || []).length;
  const text = after ? `${before} to ${after} tokens` : before ? `${before} tokens` : "";
  return rejected ? `${text}, ${rejected} rejected` : text;
}

function parseArgs(raw) {
  if (!raw) return {};
  if (typeof raw === "object") return raw;
  try { return JSON.parse(raw); } catch { return {}; }
}

function sessionContent(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part) => typeof part === "string" ? part : part?.text || part?.content || "").filter(Boolean).join("\n");
}

function configArgs(config) {
  const args = [];
  const configPath = expandHome(config.get("configPath", ""));
  if (configPath) args.push("-config", configPath);
  // -1 means "not set here", so the flag is left off and axon falls back to
  // axon.yaml, then to axon's model.context_limit. 0 is a real request for
  // no ceiling at all and must be passed through.
  const limit = Number(config.get("contextLimit", -1));
  if (Number.isFinite(limit) && limit >= 0) args.push("-context-limit", String(Math.floor(limit)));
  const mode = String(config.get("mode", "default") || "default");
  if (mode !== "default") args.push("-mode", mode);
  return args;
}

// resolveExecutable turns axon.executablePath into something spawnable. A
// configured path that does not exist falls back to the usual install places
// and PATH instead of failing every start with ENOENT; warn says so.
function resolveExecutable(value, warn = () => {}) {
  let expanded = expandHome(value || "axon");
  if (process.platform === "win32" && !path.extname(expanded)) expanded += ".exe";
  const hasDir = expanded.includes(path.sep) || expanded.includes("/");
  if (hasDir && fs.existsSync(expanded)) return expanded;
  const name = path.basename(expanded);
  const realHome = process.env.SNAP_REAL_HOME || os.homedir();
  const candidates = [path.join(realHome, ".local", "bin", name), path.join(realHome, "go", "bin", name)];
  // The CLI was called axon before it moved into the axon repository; an
  // existing axon install is used when no axon binary is found.
  const legacy = name.replace(/^axon/, "axon");
  const found = candidates.find(fs.existsSync) || onPath(name) ||
    (legacy !== name ? [path.join(realHome, ".local", "bin", legacy), path.join(realHome, "go", "bin", legacy)].find(fs.existsSync) || onPath(legacy) : "");
  if (hasDir) warn(found ? `axon.executablePath ${expanded} does not exist; using ${found}.` : `axon.executablePath ${expanded} does not exist and ${name} was not found on PATH.`);
  return found || (hasDir ? expanded : name);
}

function onPath(name) {
  for (const dir of (process.env.PATH || "").split(path.delimiter)) {
    if (dir && fs.existsSync(path.join(dir, name))) return path.join(dir, name);
  }
  return "";
}

function expandHome(value, home = process.env.SNAP_REAL_HOME || os.homedir()) {
  if (!value) return "";
  return value === "~" ? home : value.startsWith("~/") ? path.join(home, value.slice(2)) : value;
}

// The timemap panel shows where active time and tokens went across every
// trace. `axon timemap` builds a self-contained page; the panel shows it as is,
// and running the command again rebuilds it from the latest traces.
let timemapPanel;
async function openTimemap(output) {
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

async function openPath(filePath, message) {
  if (!filePath || !fs.existsSync(filePath)) {
    vscode.window.showInformationMessage(message);
    return;
  }
  const doc = await vscode.workspace.openTextDocument(vscode.Uri.file(filePath));
  await vscode.window.showTextDocument(doc, { preview: true });
}

function shellQuote(value) { if (process.platform === "win32") return "'" + String(value).replace(/'/g, "''") + "'"; return `'${String(value).replace(/'/g, `'"'"'`)}'`; }
function languageForPath(filePath) {
  const extension = path.extname(filePath).slice(1).toLowerCase();
  return ({ js: "javascript", jsx: "javascriptreact", ts: "typescript", tsx: "typescriptreact", py: "python", go: "go", rs: "rust", json: "json", yaml: "yaml", yml: "yaml", md: "markdown", html: "html", css: "css", sh: "shellscript" })[extension] || "plaintext";
}
function uid(prefix) { return `${prefix}-${Date.now().toString(36)}-${crypto.randomBytes(4).toString("hex")}`; }
function errorMessage(error) { return error instanceof Error ? error.message : String(error); }

const MAX_IMAGE_BYTES = 8 * 1024 * 1024;
const IMAGE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".webp", ".gif"]);

function isImageExtension(filePath) {
  return IMAGE_EXTENSIONS.has(path.extname(String(filePath || "")).toLowerCase());
}

function mimeForImage(filePath) {
  const ext = path.extname(String(filePath || "")).toLowerCase();
  return ({ ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif" })[ext] || "image/png";
}

function sanitizeAttachmentName(name, mime) {
  const clean = path.basename(String(name || "")).replace(/[^a-zA-Z0-9._-]/g, "_");
  if (clean && path.extname(clean)) return clean;
  const ext = ({ "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif", "image/png": ".png" })[String(mime || "").toLowerCase()] || ".png";
  return (clean || "pasted-image") + (String(mime || "").startsWith("image/") ? ext : "");
}

function inspectAttachmentPath(filePath, allowImageKind = true) {
  try {
    const stat = fs.statSync(filePath);
    if (!stat.isFile()) return null;
    const isImg = isImageExtension(filePath);
    let preview = "";
    if (isImg && stat.size <= MAX_IMAGE_BYTES) {
      const buf = fs.readFileSync(filePath);
      preview = `data:${mimeForImage(filePath)};base64,${buf.toString("base64")}`;
    }
    return {
      path: filePath,
      name: path.basename(filePath),
      kind: isImg && allowImageKind !== false ? "image" : "file",
      isImageFile: isImg,
      size: stat.size,
      preview
    };
  } catch {
    return null;
  }
}

function buildMessageAttachments(images = [], files = []) {
  const out = [];
  for (const imgPath of images) {
    const info = inspectAttachmentPath(imgPath, true);
    out.push(info || { path: imgPath, name: path.basename(String(imgPath)), kind: "image", size: 0, preview: "" });
  }
  for (const fPath of files) {
    const info = inspectAttachmentPath(fPath, false);
    out.push(info ? { ...info, kind: "file", preview: "" } : { path: fPath, name: path.basename(String(fPath)), kind: "file", size: 0, preview: "" });
  }
  return out;
}

function splitAttachedFiles(content) {
  const raw = String(content || "");
  const match = raw.match(/^(?:([\s\S]*?)\n\n)?Attached files:\n((?:- .+(?:\n|$))+)$/);
  if (!match) return { text: raw, files: [] };
  const files = match[2].trim().split("\n").map((line) => line.replace(/^- /, "").trim()).filter(Boolean);
  return { text: match[1] || "", files };
}

// Images a tool call takes or looks at, shown in the chat under its row. An
// event carries only { path, name, key }; the view asks for the pixels once per
// key (readToolImage), so streaming text never resends a picture.
const MAX_TOOL_IMAGES = 12;
const SAVED_IMAGE = /\[screenshot saved to ([^\]]+)\]/g;
const IMAGE_PATH = /(?:(?<![A-Za-z])[A-Za-z]:[\\/]|\.{0,2}\/)?[^\s"'`<>|*?:()\[\]]+\.(?:png|jpe?g|webp|gif)\b/gi;
// Tools whose output only lists or quotes file names.
const NOT_VISUAL = new Set(["read", "read_file", "search", "grep", "glob", "write", "edit", "write_file", "todo_write", "explore"]);

// Files the agent produced or downloaded, shown as cards under its answer.
const MAX_TOOL_FILES = 20;
const SAVED_FILE = /^\[file saved to (.+)\]$/;
const OUTPUT_EXT = "pdf|docx?|xlsx?|pptx?|odt|ods|odp|rtf|csv|tsv|parquet|sqlite|html?|md|epub|ics|svg|psd|zip|rar|7z|tar|gz|tgz|iso|exe|msi|apk|aab|dmg|deb|rpm|jar|whl|vsix|mp3|wav|m4a|flac|ogg|mp4|webm|mov|mkv|avi|ttf|otf|ipynb";
const PATH_START = "(?:(?<![A-Za-z])[A-Za-z]:[\\\\/]|\\.{0,2}\\/|~\\/)?";
const OUTPUT_TYPES = new RegExp(`\\.(?:${OUTPUT_EXT})$`, "i");
const OUTPUT_PATH = new RegExp(`${PATH_START}[^\\s"'\`<>|*?:()\\[\\]]+\\.(?:${OUTPUT_EXT})\\b`, "gi");
const ANY_PATH = new RegExp(`${PATH_START}[^\\s"'\`<>|*?:()\\[\\]]+\\.[A-Za-z0-9]{1,8}\\b`, "g");
const SAFE_TO_OPEN = /\.(?:pdf|docx|xlsx|pptx|odt|ods|odp|rtf|csv|tsv|html?|md|txt|json|epub|ics|zip|rar|7z|tar|gz|tgz|mp3|wav|m4a|flac|ogg|mp4|webm|mov|mkv|avi|png|jpe?g|gif|webp)$/i;
const PARTIAL_DOWNLOAD = /\.(?:crdownload|tmp|part|partial|download)$/i;
const BROWSER_ACTIONS = new Set(["click", "batch", "new_page", "navigate_page", "press_key", "fill_form", "form_autopilot", "evaluate_script"]);

// addToolFiles is addToolImages for any other file.
function addToolFiles(event, paths, cwd, newerThan = 0, createdOnly = false) {
  const added = [];
  for (const raw of paths) {
    if ((event.files || []).length >= MAX_TOOL_FILES) break;
    const file = localPath(raw, cwd);
    if (!file || /[\\/](?:node_modules|\.git)[\\/]/.test(file) || (event.files || []).some((known) => known.path === file)) continue;
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile() || !stat.size) continue;
      // An unpacked or copied file keeps its old write time.
      if ((createdOnly ? stat.birthtimeMs : Math.max(stat.mtimeMs, stat.birthtimeMs)) < newerThan) continue;
      const item = { path: file, name: path.basename(file), size: stat.size, openable: SAFE_TO_OPEN.test(file) };
      event.files = [...(event.files || []), item];
      added.push(item);
    } catch { /* not on disk */ }
  }
  return added;
}

// localPath resolves a path as a tool printed it. Network paths are refused:
// a URL without its scheme looks like one, and asking Windows about it hangs.
function localPath(raw, cwd) {
  if (!raw || /^[\\/]{2}/.test(raw)) return "";
  // Git Bash prints C:\x as /c/x.
  const native = process.platform === "win32" ? raw.replace(/^\/([a-z])\//i, "$1:/") : raw;
  return path.resolve(cwd || ".", native.replace(/^~(?=[\\/])/, os.homedir()));
}

// findPaths lists the local paths a text names, tried from each folder. Quoted
// ones may hold spaces, and a URL stands for the file it would be saved as.
function findPaths(text, pattern, folders) {
  const found = new Set();
  const quoted = [...text.matchAll(/(["'`])([^"'`\n]{1,400}\.[A-Za-z0-9]{1,8})\1/g)].map((match) => match[2])
    .filter((value) => /\s/.test(value) && !value.includes("://") && new RegExp(pattern.source + "$", "i").test(value));
  for (const raw of [...(text.match(pattern) || []).slice(0, 200), ...quoted]) {
    const name = raw.startsWith("//") ? path.posix.basename(raw) : raw;
    for (const folder of folders) { const file = localPath(name, folder); if (file) found.add(file); }
  }
  return [...found];
}

function savedImages(text) {
  return [...String(text || "").matchAll(SAVED_IMAGE)].map((match) => match[1].trim());
}

// addToolImages puts the images that exist on the event and returns the new
// ones. newerThan keeps only files written since then.
function addToolImages(event, paths, cwd, newerThan = 0) {
  const added = [];
  for (const raw of paths) {
    if (!raw || !isImageExtension(raw)) continue;
    const file = localPath(raw, cwd);
    if (!file) continue;
    if ((event.images || []).length >= MAX_TOOL_IMAGES) break;
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile() || stat.mtimeMs < newerThan) continue;
      const key = `${file}@${stat.mtimeMs}`;
      if ((event.images || []).some((image) => image.key === key)) continue;
      const image = { path: file, name: path.basename(file), key };
      event.images = [...(event.images || []), image];
      added.push(image);
    } catch { /* not on disk */ }
  }
  return added;
}

// The images a call was given (view_image, artifacts for a judge), known the
// moment it starts. A screenshot's own destination is not there yet.
function argImages(event) {
  if (NOT_VISUAL.has(event.name) || event.name === "take_screenshot") return [];
  const found = [];
  const walk = (value) => {
    if (typeof value === "string") { if (value.length < 1000 && isImageExtension(value)) found.push(value); }
    else if (value && typeof value === "object") Object.values(value).forEach(walk);
  };
  const { command, ...rest } = parseArgs(event.args);
  walk(rest);
  return found;
}

// The images a finished call reports having saved.
function resultImages(event) {
  const found = [];
  if (event.name === "screenshot") {
    try { for (const shot of JSON.parse(String(event.result).replace(/^\[#[^\]]*\]\s*/, "").split("\n")[0]).results || []) found.push(shot.file); } catch { /* an error text */ }
  }
  if (event.name === "take_screenshot") found.push(parseArgs(event.args).filePath);
  if (!NOT_VISUAL.has(event.name)) found.push(...savedImages(event.result));
  return found;
}

// Any file of a kind a call names, such as one a script in bash wrote. Only
// worth showing when the call made it, so callers pass its start time.
function mentionedPaths(event, cwd, pattern) {
  if (NOT_VISUAL.has(event.name)) return [];
  const command = String(parseArgs(event.args).command || "").slice(0, 20000);
  const folders = [cwd || "."];
  for (const match of command.matchAll(/(?:^|[;&|(\n])\s*(?:cd|Set-Location)\s+(?:"([^"]+)"|'([^']+)'|([^\s;&|)]+))/g)) {
    const folder = localPath(match[1] || match[2] || match[3], folders[folders.length - 1]);
    if (folder && folders.length < 5) folders.push(folder);
  }
  return findPaths(String(event.result || "").slice(0, 20000) + "\n" + command, pattern, folders);
}

function readToolImage(file) {
  return isImageExtension(file) ? inspectAttachmentPath(file, true)?.preview || "" : "";
}

function extractDirectionCheckpoint(rawArgs) {
  const args = parseArgs(rawArgs);
  if (!args || (!args.intent && !Array.isArray(args.checkpoints))) return null;
  const checkpoints = Array.isArray(args.checkpoints)
    ? args.checkpoints.slice(0, 8).map((c, idx) => ({
        id: String(c?.id || `m${idx + 1}`),
        title: String(c?.title || "").slice(0, 140),
        status: ["pending", "active", "done", "redirected"].includes(c?.status) ? c.status : "pending",
        note: c?.note ? String(c.note).slice(0, 180) : ""
      })).filter((c) => c.title)
    : [];
  const comparison = args.comparison && Array.isArray(args.comparison.options) && args.comparison.options.length
    ? {
        question: String(args.comparison.question || "Choose architectural direction:").slice(0, 160),
        options: args.comparison.options.slice(0, 4).map((o) => ({
          label: String(o?.label || "").slice(0, 60),
          summary: String(o?.summary || "").slice(0, 180),
          recommended: Boolean(o?.recommended)
        })).filter((o) => o.label)
      }
    : null;
  return {
    intent: String(args.intent || "").slice(0, 200),
    lane: ["fast", "frontier", "maximizer"].includes(args.lane) ? args.lane : "frontier",
    confidence: typeof args.confidence === "number" ? Math.max(0, Math.min(100, Math.round(args.confidence))) : null,
    reviewerTier: args.reviewer_tier ? String(args.reviewer_tier).slice(0, 80) : "",
    checkpoints,
    comparison
  };
}

function syncMentorBridgeScript() {
  const bundled = path.join(__dirname, "mentor-bridge.cjs");
  const bundledExt = path.join(__dirname, "chrome-extension");
  const realHome = process.env.SNAP_REAL_HOME || os.homedir();
  const destDir = path.join(realHome, ".config", "axon");
  const dest = path.join(destDir, "mentor-bridge.cjs");
  const destExt = path.join(destDir, "chrome-extension");
  try {
    // Never downgrade: a newer copy installed by scripts/sync.ps1 wins over this bundle.
    const ver = (dir) => { try { return JSON.parse(fs.readFileSync(path.join(dir, "manifest.json"), "utf8")).version.split(".").map(Number); } catch { return [0]; } };
    const older = (a, b) => { for (let i = 0; i < Math.max(a.length, b.length); i++) { if ((a[i] || 0) !== (b[i] || 0)) return (a[i] || 0) < (b[i] || 0); } return false; };
    if (fs.existsSync(bundledExt) && !older(ver(bundledExt), ver(destExt))) {
      fs.mkdirSync(destExt, { recursive: true });
      for (const file of fs.readdirSync(bundledExt)) {
        const s = path.join(bundledExt, file);
        const d = path.join(destExt, file);
        if (fs.statSync(s).isFile()) {
          const buf = fs.readFileSync(s);
          if (!fs.existsSync(d) || !fs.readFileSync(d).equals(buf)) fs.writeFileSync(d, buf);
        }
      }
    }
    if (fs.existsSync(bundled)) {
      fs.mkdirSync(destDir, { recursive: true });
      const srcBuf = fs.readFileSync(bundled);
      if (!fs.existsSync(dest) || (!fs.readFileSync(dest).equals(srcBuf) && fs.statSync(bundled).mtimeMs >= fs.statSync(dest).mtimeMs)) {
        fs.writeFileSync(dest, srcBuf);
      }
      return dest;
    }
  } catch { /* fallback to bundled */ }
  return bundled;
}

function cleanBrowserEnv() {
  const ALLOWED = new Set([
    "PATH", "PATHEXT", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH",
    "APPDATA", "LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMDATA",
    "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP", "TMPDIR",
    "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME",
    "DBUS_SESSION_BUS_ADDRESS", "LANG", "LC_ALL", "TERM", "USER", "LOGNAME", "OS"
  ]);
  const out = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (ALLOWED.has(k.toUpperCase()) && v !== undefined) out[k] = v;
  }
  return out;
}

function inferModelVision(model) {
  const base = String(model || "").trim().toLowerCase().split(":")[0];
  if (!base) return false;
  if (/(?:-coder|codestral|deepseek-(?:chat|reasoner|r1|v2|v3))/.test(base) && !/(?:-vl|vision)/.test(base)) {
    return false;
  }
  return /(?:vision|-vl|\/vl|vl-|pixtral|internvl|molmo|llava|claude-(?:3|4|sonnet|opus|haiku)|gpt-(?:4o|4\.1|4\.5|5)|chatgpt-4o|(?:^|\/)o[134](?:$|-)|gemini-(?:1\.5|[234]|pro-vision|flash|exp)|gemma-[34]|grok-(?:2-vision|[34])|llama-(?:3\.2-(?:11|90)b|4)|glm-4(?:\.[156])?v|kimi-(?:vl|k2\.5)|yi-vision|nova-(?:pro|lite)|step-1v)/.test(base);
}

module.exports = { activate, deactivate, inferModelVision };
