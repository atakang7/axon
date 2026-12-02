const childProcess = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { EventLedger } = require("./event-ledger");
const micCapture = require("./mic-capture");
const { discoverClaudeToken } = require("./claude-token");

// Each chat view owns a runtime: its own cortex process, session file, event
// journal and chat state. Two chats therefore run at the same time without
// sharing a turn, a model or a session — one view working never blocks or
// overwrites the other.
const CHAT_VIEWS = ["cortex.chatView", "cortex.secondaryChatView"];
const sessionKey = (id) => `cortex.sessionOverride.${id}`;
const traceKey = (id) => `cortex.lastTracePath.${id}`;

const controllers = new Map();
let activeController;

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

async function openNewChat() {
  const idle = idleChatFor(activeController, [...controllers.values()]);
  if (!idle) {
    vscode.window.showErrorMessage("Both chats are mid-turn. Stop one to start a new chat.");
    return;
  }
  if (idle !== activeController) {
    await vscode.commands.executeCommand(`${idle.chatId}.focus`);
    activeController = idle;
  }
  await idle.initialize();
  await idle.newChat();
}

function activate(context) {
  const output = vscode.window.createOutputChannel("Cortex");
  context.subscriptions.push(output);
  for (const id of CHAT_VIEWS) {
    const controller = new CortexController(context, output, id);
    const provider = new CortexViewProvider(controller);
    controller.provider = provider;
    controllers.set(id, controller);
    activeController = activeController || controller;
    context.subscriptions.push(
      controller,
      vscode.window.registerWebviewViewProvider(id, provider, { webviewOptions: { retainContextWhenHidden: true } })
    );
  }

  // A command acts on the chat that is showing, so it never surprises the
  // other one.
  const target = () => activeController;
  context.subscriptions.push(
    vscode.commands.registerCommand("cortex.focusChat", () => vscode.commands.executeCommand("cortex.secondaryChatView.focus")),
    vscode.commands.registerCommand("cortex.ask", () => target()?.askFromInput()),
    vscode.commands.registerCommand("cortex.cancel", () => target()?.cancel()),
    vscode.commands.registerCommand("cortex.undo", () => target()?.undo()),
    vscode.commands.registerCommand("cortex.newChat", () => openNewChat()),
    vscode.commands.registerCommand("cortex.openTrace", () => target()?.openTrace()),
    vscode.commands.registerCommand("cortex.openSession", () => target()?.openSession()),
    vscode.commands.registerCommand("cortex.openConfig", () => target()?.openConfig()),
    vscode.commands.registerCommand("cortex.openTerminal", () => target()?.openTerminal())
  );
}

function deactivate() {
  for (const controller of controllers.values()) controller.dispose();
  controllers.clear();
  activeController = undefined;
}

class CortexController {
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
      usage: { prompt: 0, completion: 0 }
    };
  }

  dispose() {
    clearTimeout(this.eventTimer);
    this.ledger?.close();
    clearTimeout(this.startTimer);
    clearTimeout(this.turnTimer);
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(new Error("Cortex runtime closed."));
    }
    this.pending.clear();
    this.child?.kill("SIGTERM");
    this.child = undefined;
  }

  // The second chat must not share the first one's session. With no path set,
  // cortex derives one session file per working directory, so two chats would
  // write the same file and overwrite each other. Chat one keeps that default
  // so existing sessions are still found; every other chat pins a file of its
  // own, named after the view.
  initialSessionPath() {
    if (this.sessionPath) return this.sessionPath;
    if (this.chatId === CHAT_VIEWS[0]) return "";
    const env = this.effectiveEnv("");
    const cwdName = path.basename(this.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "cortex";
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

  cwd() {
    return vscode.workspace.workspaceFolders?.[0]?.uri.fsPath || process.cwd();
  }

  effectiveEnv(sessionPath = this.sessionPath) {
    const config = vscode.workspace.getConfiguration("cortex");
    const realHome = process.env.SNAP_REAL_HOME || os.homedir();
    const dataDir = expandHome(config.get("axonDataDir", ""), realHome) || path.join(realHome, ".local", "share", "agent");
    const configuredSession = expandHome(config.get("sessionPath", ""), realHome);
    const env = { ...process.env, HOME: realHome, AXON_DATA_DIR: dataDir };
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

    const config = vscode.workspace.getConfiguration("cortex");
    const executable = resolveExecutable(config.get("executablePath", "axon"), (message) => this.output.appendLine(message));
    const args = [...configArgs(config), ...config.get("extraArgs", []), "-stdio"];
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
      const error = new Error("Cortex runtime did not become ready within 30 seconds.");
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
      const match = line.trim().match(/^cortex:\s*trace:\s*(.+)$/);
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
      if (!message.ok) this.recordEvent({ kind: "command_error", error: message.error || "Cortex command failed" });
      if (message.state) this.applyState(message.state);
      const pending = this.pending.get(message.id);
      if (pending) {
        this.pending.delete(message.id);
        clearTimeout(pending.timer);
        if (message.ok) pending.resolve(message);
        else pending.reject(new Error(message.error || "Cortex command failed."));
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
      if (item && event.text) {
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
      item = { id: tool.id || `tool-${Date.now()}`, kind: "tool", reply: this.reply, name: tool.name || "tool", args: tool.args, status: "running", result: "" };
      events.push(item);
    }
    if (tool.args) item.args = tool.args;
    if (kind === "tool_result") {
      item.status = "done";
      item.result = tool.result || "";
    } else if (kind === "tool_error") {
      item.status = "error";
      item.result = error || tool.result || "Tool failed";
    }
    assistant.events = events;
    this.post({ type: "messageUpdate", message: assistant });
    this.post({ type: "meta", meta: this.meta, busy: this.busy });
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
        reject(new Error(`Cortex did not acknowledge ${type} within 30 seconds.`));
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

  async run(text) {
    const prompt = String(text || "").trim();
    if (!prompt || this.busy) return;
    if (prompt.startsWith("/") && !prompt.startsWith("//")) {
      await this.runCommand(prompt);
      return;
    }

    const user = { id: uid("user"), role: "user", content: prompt, createdAt: new Date().toISOString() };
    const assistant = { id: uid("assistant"), role: "assistant", content: "", reasoning: "", events: [], status: "running", createdAt: new Date().toISOString() };
    this.messages.push(user, assistant);
    this.activeAssistantId = assistant.id;
    this.assistantBlockEnded = false;
    this.busy = true;
    this.meta.status = "Thinking";
    this.meta.error = "";
    this.post({ type: "message", message: user });
    this.post({ type: "message", message: assistant });
    this.post({ type: "meta", meta: this.meta, busy: true });
    const timeoutSeconds = vscode.workspace.getConfiguration("cortex").get("timeoutSeconds", 1800);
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
      await this.command("step", { text: prompt });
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
      if (command === "/config") return await this.openConfig();
      if (command === "/tui") return this.openTerminal();
      if (command === "/agile") return await this.toggleAgile();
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
    const prompt = await vscode.window.showInputBox({ title: "Ask Cortex", prompt: "Message", ignoreFocusOut: true });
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
    const env = this.effectiveEnv("");
    const dataDir = env.AXON_DATA_DIR;
    const name = path.basename(this.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "cortex";
    const newPath = path.join(dataDir, "sessions", `${name}-${crypto.randomBytes(6).toString("hex")}.json`);
    await this.command("switch_session", { path: newPath });
    this.sessionPath = newPath;
    this.context.workspaceState.update(sessionKey(this.chatId), newPath);
    this.clearChatView();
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
    if (this.meta.usage) this.meta.usage = { ...this.meta.usage, lastPrompt: 0, lastCompletion: 0 };
    this.hydrate();
    this.post({ type: "sessionHistory", path: this.sessionPath, messages: this.messages });
  }

  async undo(expectedPath = "") {
    if (this.busy) throw new Error("Stop the active Cortex turn before undoing an edit.");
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
      this.localNotice(target ? `Restored ${target} byte for byte.` : "Restored the last Cortex edit byte for byte.");
    } finally {
      this.meta.undoing = false;
      this.meta.status = this.busy ? "Working" : "Ready";
      this.hydrate();
    }
  }

  // toggleAgile flips cortex.mode between default and agile. The mode is read
  // when cortex starts, so the runtime restarts on the same session.
  async toggleAgile() {
    this.requireIdle();
    const config = vscode.workspace.getConfiguration("cortex");
    const next = config.get("mode", "default") === "agile" ? "default" : "agile";
    await config.update("mode", next, vscode.ConfigurationTarget.Global);
    await this.startRuntime(this.sessionPath);
    this.localNotice(next === "agile" ? "Agile mode on: short structured thinking, fast actions." : "Agile mode off.");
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

  // OpenRouter catalog: search, favourites and provider routes. Results go to
  // the webview as modelResults / endpointResults.
  async searchModels(query, filter, provider) {
    const res = await this.command("models", { provider: provider || this.meta.provider || "", query: String(query || ""), filter: filter === "free" ? "free" : "" });
    this.post({ type: "modelResults", data: res.data || {} });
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
      this.hydrate();
      this.post({ type: "sessionHistory", path: sessionPath, messages: history.messages });
    } catch (error) {
      this.output.appendLine(`Session load error: ${errorMessage(error)}`);
    }
  }

  async openTrace() { await openPath(this.tracePath, "No Cortex trace is available yet."); }
  async openSession() { await openPath(this.meta.sessionPath || this.sessionPath, "No Cortex session is selected."); }

  async openConfig() {
    const configPath = expandHome(vscode.workspace.getConfiguration("cortex").get("configPath", "")) ||
      [path.join(this.cwd(), "axon.yaml"), path.join(this.cwd(), "cortex.yaml"), path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "axon", "config.yaml"), path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "cortex", "config.yaml")].find(fs.existsSync);
    await openPath(configPath, "No Cortex config file was found.");
  }

  openTerminal() {
    const executable = resolveExecutable(vscode.workspace.getConfiguration("cortex").get("executablePath", "axon"), (message) => this.output.appendLine(message));
    const terminal = vscode.window.createTerminal({ name: "Cortex", ...(process.platform === "win32" ? { shellPath: "powershell.exe" } : {}), cwd: this.meta.cwd || this.cwd(), env: this.effectiveEnv(this.sessionPath) });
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
  // the PCM framing; Cortex just opens a WS to it and pipes base64 16 kHz PCM
  // chunks, the same protocol the phone app uses. Webviews are denied the
  // mic, so where the host can record (Windows) it captures itself; elsewhere
  // the webview captures and forwards chunks via dictationChunk messages.
  gatewayUrl() {
    const cfg = vscode.workspace.getConfiguration("cortex");
    return cfg.get("dictationGatewayUrl", "ws://127.0.0.1:8765");
  }

  gatewayToken() {
    const cfg = vscode.workspace.getConfiguration("cortex");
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
    if (!token) { vscode.window.showErrorMessage("Cortex: dictation gateway token not found. Configure cortex.dictationToken or pair the Android Remote Workstation gateway."); this.post({ type: "dictationError", message: "no-token" }); return; }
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
    vscode.window.showErrorMessage(`Cortex dictation: ${message}`);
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
    await vscode.commands.executeCommand("vscode.diff", beforeDoc.uri, vscode.Uri.file(filePath), `${path.basename(filePath)} - Cortex change`);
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
    const error = new Error(code && code !== 0 ? `Cortex runtime exited with code ${code}.` : "Cortex runtime closed.");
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

class CortexViewProvider {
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
    view.webview.onDidReceiveMessage(async (message) => {
      try {
        switch (message.type) {
          case "ready": return this.controller.hydrate();
          case "ask": return await this.controller.run(message.prompt);
          case "cancel": return await this.controller.cancel();
          case "newChat": return await openNewChat();
          case "resetSession": return await this.controller.resetSession();
          case "undo": return await this.controller.undo(message.path || "");
          case "changeCwd": return await this.controller.changeCwd(message.path);
          case "selectSession": return await this.controller.selectSession(message.path);
          case "selectModel": return await this.controller.selectModel(message.provider, message.model);
          case "selectPruner": return await this.controller.selectPruner(message.provider, message.model);
          case "selectExplorer": return await this.controller.selectExplorer(message.provider, message.model);
          case "modelsSearch": return await this.controller.searchModels(message.query, message.filter, message.provider);
          case "toggleFavorite": return await this.controller.toggleFavorite(message.model, message.on);
          case "loadEndpoints": return await this.controller.loadEndpoints(message.model, message.provider);
          case "loadContext": return await this.controller.loadContext();
          case "selectRoute": return await this.controller.selectRoute(message.route);
          case "setPruneMode": return await this.controller.setPruneMode(message.mode);
          case "setContextLimit": return await this.controller.setContextLimit(message.tokens);
          case "command": return await this.controller.runCommand(message.command);
          case "openTrace": return await this.controller.openTrace();
          case "openEventLog": return await this.controller.openEventLog();
          case "openSession": return await this.controller.openSession();
          case "openConfig": return await this.controller.openConfig();
          case "openTerminal": return this.controller.openTerminal();
          case "stopRuntime": return this.controller.stopRuntime();
          case "openToolPath": return await this.controller.openToolPath(message.tool || {});
          case "openDiff": return await this.controller.openDiff(message.path);
          case "dictationStart": return await this.controller.startDictation();
          case "dictationStop": return await this.controller.stopDictation();
          case "dictationAbort": return await this.controller.abortDictation();
          case "dictationChunk": return this.controller.forwardAudioChunk(message.data || "");
          case "restart": return await this.controller.startRuntime(this.controller.sessionPath);
        }
      } catch (error) {
        vscode.window.showErrorMessage(errorMessage(error));
      }
    });
  }

  post(message) {
    for (const view of this.views) view.webview.postMessage(message);
  }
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
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ${webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}';">
  <title>Cortex</title>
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
      if (event.kind === "tool" && steps.has(event.id)) event.steps = steps.get(event.id).slice(-MAX_TOOL_STEPS);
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
      messages.push({ id: item.id || uid("user"), role: "user", content: sessionContent(item.content), createdAt: session.started_at || "" });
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
        const event = { id: call.id || uid("tool"), kind: "tool", reply, name, args: call.function?.arguments || call.arguments || "", result: "", status: "done" };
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
      }
    }
  }
  attachWriteEdits(messages, session);
  return {
    title: session.title || path.basename(sessionPath, path.extname(sessionPath)), cwd: session.cwd || "",
    turn: session.turn || messages.filter((message) => message.role === "user").length,
    messageCount: (session.messages || []).length,
    edits: Array.isArray(session.edits) ? session.edits : [],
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
// write of sessions recorded before cortex 2.28.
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
  // -1 means "not set here", so the flag is left off and cortex falls back to
  // cortex.yaml, then to axon's model.context_limit. 0 is a real request for
  // no ceiling at all and must be passed through.
  const limit = Number(config.get("contextLimit", -1));
  if (Number.isFinite(limit) && limit >= 0) args.push("-context-limit", String(Math.floor(limit)));
  const mode = String(config.get("mode", "default") || "default");
  if (mode !== "default") args.push("-mode", mode);
  return args;
}

// resolveExecutable turns cortex.executablePath into something spawnable. A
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
  // The CLI was called cortex before it moved into the axon repository; an
  // existing cortex install is used when no axon binary is found.
  const legacy = name.replace(/^axon/, "cortex");
  const found = candidates.find(fs.existsSync) || onPath(name) ||
    (legacy !== name ? [path.join(realHome, ".local", "bin", legacy), path.join(realHome, "go", "bin", legacy)].find(fs.existsSync) || onPath(legacy) : "");
  if (hasDir) warn(found ? `cortex.executablePath ${expanded} does not exist; using ${found}.` : `cortex.executablePath ${expanded} does not exist and ${name} was not found on PATH.`);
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

module.exports = { activate, deactivate };
