const childProcess = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { EventLedger } = require("./event-ledger");
const micCapture = require("./mic-capture");
let activeController;

function activate(context) {
  const output = vscode.window.createOutputChannel("Cortex");
  const controller = new CortexController(context, output);
  const provider = new CortexViewProvider(controller);
  activeController = controller;
  controller.provider = provider;

  context.subscriptions.push(
    output,
    controller,
    vscode.window.registerWebviewViewProvider("cortex.chatView", provider, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.window.registerWebviewViewProvider("cortex.secondaryChatView", provider, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.commands.registerCommand("cortex.focusChat", () => vscode.commands.executeCommand("cortex.secondaryChatView.focus")),
    vscode.commands.registerCommand("cortex.ask", () => controller.askFromInput()),
    vscode.commands.registerCommand("cortex.cancel", () => controller.cancel()),
    vscode.commands.registerCommand("cortex.undo", () => controller.undo()),
    vscode.commands.registerCommand("cortex.newChat", () => controller.newChat()),
    vscode.commands.registerCommand("cortex.openTrace", () => controller.openTrace()),
    vscode.commands.registerCommand("cortex.openSession", () => controller.openSession()),
    vscode.commands.registerCommand("cortex.openConfig", () => controller.openConfig()),
    vscode.commands.registerCommand("cortex.openTerminal", () => controller.openTerminal())
  );

  controller.initialize();
}

function deactivate() {
  activeController?.dispose();
}

class CortexController {
  constructor(context, output) {
    this.context = context;
    this.output = output;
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
    this.activePruneId = "";
    this.messages = [];
    this.busy = false;
    this.sessionPath = context.workspaceState.get("cortex.sessionOverride", "");
    this.tracePath = context.workspaceState.get("cortex.lastTracePath", "");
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

  async initialize() {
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
    const executable = resolveExecutable(config.get("executablePath", "cortex"), (message) => this.output.appendLine(message));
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
        this.context.workspaceState.update("cortex.lastTracePath", this.tracePath);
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
      if (this.activePruneId) this.finishPrune("skipped", "Turn ended before the review finished; nothing removed");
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
      prunerModels: state.pruner_models || [],
      pruneMode: state.prune_mode || "moderate",
      providers: state.providers || {},
      favorites: state.favorites || [],
      route: state.route || "",
      routeAuto: state.route_auto !== false,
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
      usage: state.usage || this.meta.usage,
      goal: state.goal || null,
      tracePath: this.tracePath
    };
    this.context.workspaceState.update("cortex.sessionOverride", this.sessionPath || "");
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
        assistant.reasoning = (assistant.reasoning || "") + (event.text || "");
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
    if (kind === "turn_start") {
      this.meta.turn = event.turn || this.meta.turn;
      this.meta.status = "Working";
    } else if (kind === "api_call") {
      this.meta.status = "Waiting for model";
    } else if (kind === "prune_start") {
      this.startPrune(event, "Context pruning", pruneDetail(event.prune));
      this.meta.status = "Context pruning";
    } else if (kind === "prune_end") {
      // Background category reviews and input-budget compaction announce
      // themselves with an info event, or not at all, instead of prune_start.
      if (!this.activePruneId) this.startPrune(event, "Context pruned", "");
      this.finishPrune("done", pruneDetail(event.prune));
      this.meta.status = "Working";
    } else if (kind === "info") {
      const text = event.text || "";
      const tokens = /review started: (\d+)/i.exec(text)?.[1];
      if (/^background category review started/i.test(text)) {
        // Runs beside the main agent, so the status line stays on the turn.
        this.startPrune(event, "Background context review", tokens ? `${tokens} tokens, full context` : "Full context");
      } else if (/^input budget:/i.test(text)) {
        this.startPrune(event, "Compacting context", text.replace(/^input budget:\s*/i, ""));
        this.meta.status = "Compacting context";
      } else if (/^context (folded|enriched):/i.test(text)) {
        // Finished runs or steps folded to cards, or new output trimmed to what
        // the goal needs; prune_end follows with the sizes.
        const name = /^context enriched:/i.test(text) ? "Trimming context" : "Folding finished work";
        this.startPrune(event, name, text.replace(/^context (folded|enriched):\s*/i, "").replace(/;.*$/, ""));
      } else if (/^category review discarded/i.test(text) && this.activePruneId) {
        this.finishPrune("skipped", "Task or context changed; nothing removed");
      } else if (/^turn ended with the goal unproven/i.test(text)) {
        // The agent finished without proving its criteria; make that visible.
        this.addActivity({ id: uid("goal"), kind: "error", name: text.replace(/^turn ended with the goal unproven:\s*/i, "Goal not proven: "), status: "error" });
      } else if (text) {
        this.addActivity({ id: uid("info"), kind: "info", name: text, status: "done" });
      }
    } else if (kind === "error") {
      const detail = event.err || event.error || event.text || "Runtime error";
      if (this.activePruneId && (/^(prune skipped|category review skipped|category update not persisted)/i.test(event.text || "") || /^pruner:/i.test(detail))) {
        this.finishPrune("error", detail);
        this.meta.status = "Pruning skipped; continuing";
      } else {
        this.addActivity({ id: `error-${Date.now()}`, kind: "error", name: detail, status: "error" });
      }
    } else if (kind === "usage") {
      const usage = normalizeUsage(event.usage);
      this.meta.usage = {
        prompt: (this.meta.usage?.prompt || 0) + usage.prompt,
        completion: (this.meta.usage?.completion || 0) + usage.completion,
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
      item = { id: tool.id || `tool-${Date.now()}`, kind: "tool", name: tool.name || "tool", args: tool.args, status: "running", result: "" };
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
      if (command === "/pruner") return this.post({ type: "showControls", section: "pruner" });
      if (command === "/switch") return this.post({ type: "showChats" });
      if (command === "/trace") return await this.openTrace();
      if (command === "/config") return await this.openConfig();
      if (command === "/tui") return this.openTerminal();
      if (command === "/quit" || command === "/q" || command === "/exit") return this.stopRuntime();
      if (command === "/help" || command === "/h" || command === "/?") return this.post({ type: "showControls", section: "commands" });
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
    this.messages = [];
    this.context.workspaceState.update("cortex.sessionOverride", newPath);
    this.hydrate();
  }

  async resetSession() {
    this.requireIdle();
    await this.command("reset");
    this.messages = [];
    this.hydrate();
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
    await this.context.workspaceState.update("cortex.sessionOverride", sessionPath);
    this.loadCanonicalHistory(sessionPath);
  }

  async selectModel(provider, model) {
    this.requireIdle();
    await this.command("select_model", { provider, model });
  }

  // OpenRouter catalog: search, favourites and provider routes. Results go to
  // the webview as modelResults / endpointResults.
  async searchModels(query, filter) {
    const res = await this.command("models", { query: String(query || ""), filter: filter === "free" ? "free" : "" });
    this.post({ type: "modelResults", data: res.data || {} });
  }

  async toggleFavorite(model, on) {
    await this.command("favorite", { model, on: Boolean(on) });
  }

  async loadEndpoints(model) {
    const res = await this.command("endpoints", { model: model || this.meta.model || "" });
    this.post({ type: "endpointResults", data: res.data || null });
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

  async setPruneMode(mode) {
    this.requireIdle();
    await this.command("set_prune_mode", { mode });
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
      [path.join(this.cwd(), "cortex.yaml"), path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "cortex", "config.yaml")].find(fs.existsSync);
    await openPath(configPath, "No Cortex config file was found.");
  }

  openTerminal() {
    const executable = resolveExecutable(vscode.workspace.getConfiguration("cortex").get("executablePath", "cortex"), (message) => this.output.appendLine(message));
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
    view.webview.options = { enableScripts: true };
    view.webview.html = webviewHtml(view.webview);
    view.webview.onDidReceiveMessage(async (message) => {
      try {
        switch (message.type) {
          case "ready": return this.controller.hydrate();
          case "ask": return await this.controller.run(message.prompt);
          case "cancel": return await this.controller.cancel();
          case "newChat": return await this.controller.newChat();
          case "resetSession": return await this.controller.resetSession();
          case "undo": return await this.controller.undo(message.path || "");
          case "changeCwd": return await this.controller.changeCwd(message.path);
          case "selectSession": return await this.controller.selectSession(message.path);
          case "selectModel": return await this.controller.selectModel(message.provider, message.model);
          case "selectPruner": return await this.controller.selectPruner(message.provider, message.model);
          case "modelsSearch": return await this.controller.searchModels(message.query, message.filter);
          case "toggleFavorite": return await this.controller.toggleFavorite(message.model, message.on);
          case "loadEndpoints": return await this.controller.loadEndpoints(message.model);
          case "selectRoute": return await this.controller.selectRoute(message.route);
          case "setPruneMode": return await this.controller.setPruneMode(message.mode);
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
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src ${webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}';">
  <title>Cortex</title>
  <style>
    :root {
      color-scheme: light dark;
      --bg: var(--vscode-editor-background);
      --fg: var(--vscode-editor-foreground);
      --muted: var(--vscode-descriptionForeground);
      --subtle: color-mix(in srgb, var(--fg) 6%, transparent);
      --surface: color-mix(in srgb, var(--vscode-input-background) 84%, var(--bg));
      --surface-raised: color-mix(in srgb, var(--vscode-input-background) 94%, var(--fg) 6%);
      --hover: var(--vscode-list-hoverBackground);
      --line: color-mix(in srgb, var(--fg) 13%, transparent);
      --input: var(--vscode-input-background);
      --accent: var(--vscode-button-background);
      --accent-fg: var(--vscode-button-foreground);
      --danger: var(--vscode-errorForeground);
      --good: var(--vscode-testing-iconPassed);
    }
    * { box-sizing: border-box; }
    html, body { width: 100%; height: 100%; margin: 0; overflow: hidden; }
    body { color: var(--fg); background: var(--bg); font-family: "Noto Sans", system-ui, -apple-system, sans-serif; font-size: var(--vscode-font-size); line-height: 1.55; -webkit-font-smoothing: antialiased; text-rendering: optimizeLegibility; }
    button, input, textarea, select { color: inherit; font: inherit; }
    button { cursor: pointer; }
    .app { height: 100%; display: grid; grid-template-rows: 30px minmax(0,1fr) auto; }
    .header { display: grid; grid-template-columns: 20px minmax(0,1fr) auto; align-items: center; gap: 4px; padding: 0 6px; border-bottom: 1px solid var(--line); background: color-mix(in srgb, var(--bg) 97%, transparent); }
    .header.chats-page { grid-template-columns: minmax(0,1fr) auto; padding-left: 8px; }
    .title-wrap { min-width: 0; display: flex; align-items: center; gap: 6px; line-height: 1; }
    .title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 11px; font-weight: 650; }
    .status { display: flex; flex: none; align-items: center; gap: 3px; color: var(--muted); font-size: 8px; }
    .status::before { width: 4px; height: 4px; border-radius: 50%; background: var(--good); content: ""; }
    .status.busy::before { background: var(--vscode-progressBar-background); animation: pulse 1.4s ease-in-out infinite; }
    .status.error::before { background: var(--danger); }
    .header-actions { display: flex; gap: 2px; }
    .icon { width: 20px; height: 20px; display: grid; place-items: center; padding: 0; border: 0; border-radius: 5px; color: var(--muted); background: transparent; font-size: 13px; }
    .icon:hover { color: var(--fg); background: var(--hover); }
    .icon svg { width: 12px; height: 12px; fill: none; stroke: currentColor; stroke-linecap: round; stroke-linejoin: round; stroke-width: 1.7; }
    .main { position: relative; min-height: 0; }
    .view { position: absolute; inset: 0; overflow: auto; }
    .hidden { display: none !important; }
    .chats { padding: 14px max(14px, calc((100% - 720px)/2)) 28px; }
    .primary { height: 32px; padding: 0 13px; border: 0; border-radius: 8px; color: var(--accent-fg); background: var(--accent); font-weight: 600; }
    .search { width: 100%; height: 34px; margin-bottom: 10px; padding: 0 11px; border: 1px solid var(--line); border-radius: 8px; outline: 0; background: var(--surface); }
    .search:focus { border-color: var(--vscode-focusBorder); }
    .quick { display: flex; gap: 3px; margin: 0 0 12px; overflow: auto; }
    .text-button { height: 24px; padding: 0 7px; border: 0; border-radius: 6px; color: var(--muted); background: var(--subtle); white-space: nowrap; font-size: 11px; }
    .text-button:hover { color: var(--fg); background: var(--hover); }
    .group-label { margin: 14px 8px 4px; color: var(--muted); font-size: 9px; font-weight: 650; letter-spacing: .04em; text-transform: uppercase; }
    .chat-row { width: 100%; min-height: 40px; display: grid; grid-template-columns: minmax(0,1fr) auto; align-items: center; gap: 8px; padding: 5px 8px; border: 0; border-radius: 7px; text-align: left; background: transparent; }
    .chat-row:hover, .chat-row.active { background: var(--hover); }
    .chat-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .chat-sub { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--muted); font-size: 11px; }
    .chat-turn { color: var(--muted); font-size: 11px; }
    .thread { padding: 10px 4px 18px; scroll-behavior: smooth; }
    .empty { height: 100%; display: grid; place-content: center; text-align: center; color: var(--muted); }
    .empty-mark { margin-bottom: 8px; color: var(--fg); font-size: 24px; font-weight: 600; letter-spacing: -.5px; }
    .empty-sub { max-width: 360px; font-size: 12px; }
    .task { margin: 0 0 22px; padding: 12px 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface); }
    .task-goal { margin-bottom: 5px; font-weight: 600; }
    .task-step { color: var(--muted); font-size: 12px; }
    .message { position: relative; margin: 0 0 20px; }
    .message.user { display: flex; justify-content: flex-end; }
    .message.user .body { width: fit-content; max-width: min(82%, 680px); padding: 9px 13px; border-radius: 15px; border-bottom-right-radius: 5px; background: var(--surface-raised); white-space: pre-wrap; }
    .message.assistant .body { max-width: 100%; padding: 0; }
    .content { overflow-wrap: anywhere; }
    .content p { margin: 0 0 9px; white-space: pre-wrap; }
    .content p:last-child { margin-bottom: 0; }
    .content ul, .content ol { margin: 7px 0 10px; padding-left: 22px; }
    .content li { margin: 3px 0; }
    .content h1, .content h2, .content h3 { margin: 16px 0 8px; font-size: 1em; letter-spacing: 0; }
    .content a { color: var(--vscode-textLink-foreground); text-decoration: none; }
    .content a:hover { text-decoration: underline; }
    .content :not(pre) > code { padding: 1px 4px; border-radius: 4px; background: var(--subtle); }
    pre { max-width: 100%; margin: 9px 0; padding: 10px 11px; overflow: auto; border: 1px solid var(--line); border-radius: 7px; background: var(--vscode-textCodeBlock-background); }
    code, pre { font-family: var(--vscode-editor-font-family); }
    .working { display: inline-flex; gap: 4px; padding: 5px 0; color: var(--muted); }
    .working i { width: 5px; height: 5px; border-radius: 50%; background: currentColor; animation: blink 1.2s infinite; }
    .working i:nth-child(2) { animation-delay: .16s; }.working i:nth-child(3) { animation-delay: .32s; }
    @keyframes blink { 0%,70%,100% { opacity:.22 } 35% { opacity:1 } }
    @keyframes pulse { 0%,100% { opacity:.35 } 50% { opacity:1 } }
    details.reasoning, details.activity { margin: 0 0 10px; color: var(--muted); }
    details > summary { cursor: pointer; list-style: none; user-select: none; }
    details > summary::-webkit-details-marker { display: none; }
    details.reasoning > summary, details.activity > summary { width: fit-content; display: flex; align-items: center; gap: 6px; padding: 3px 0; font-size: 12px; }
    details.reasoning > summary::before, details.activity > summary::before { content: "›"; display: inline-block; transition: transform .15s ease; }
    details[open].reasoning > summary::before, details[open].activity > summary::before { transform: rotate(90deg); }
    .reasoning-body { margin: 0 0 10px; padding: 8px 10px; border-left: 2px solid var(--vscode-textLink-foreground); background: var(--subtle); white-space: pre-wrap; font-size: 12px; }
    .reasoning-label { margin-bottom: 4px; color: var(--muted); font-size: 10px; font-weight: 600; text-transform: uppercase; letter-spacing: .04em; }
    .activity-list { margin-top: 3px; overflow: hidden; border: 1px solid var(--line); border-radius: 5px; background: var(--surface); }
    .tool { border-bottom: 1px solid var(--line); }.tool:last-child { border-bottom: 0; }
    .tool-head { height: 24px; display: grid; grid-template-columns: 11px minmax(0,1fr) auto 9px; align-items: center; gap: 4px; padding: 0 6px; }
    .tool-head > span:nth-child(2) { min-width: 0; display: flex; align-items: center; overflow: hidden; white-space: nowrap; }
    .tool-head::after { content: "›"; display: inline-block; color: var(--muted); transition: transform .15s ease; }
    details.tool[open] > .tool-head::after { transform: rotate(90deg); }
    .tool-state { color: var(--muted); }.tool-state.done { color: var(--good); }.tool-state.error { color: var(--danger); }.tool-state.reverted { color: var(--muted); }
    .tool-name { flex: none; color: var(--fg); font-family: var(--vscode-editor-font-family); font-size: 11px; }
    .tool-summary { min-width: 0; margin-left: 5px; overflow: hidden; color: var(--muted); text-overflow: ellipsis; white-space: nowrap; font-size: 10px; }
    .tool-status { color: var(--muted); font-size: 9px; }
    .tool-body { padding: 0 9px 9px 29px; }
    .tool-body pre { max-height: 280px; margin: 4px 0; font-size: 11px; }
    .tool-section-label { margin: 9px 0 3px; color: var(--muted); font-size: 10px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; }
    .tool-empty { margin: 5px 0; color: var(--muted); font-size: 11px; font-style: italic; }
    .tool-actions { display: flex; gap: 4px; margin-top: 5px; }
    .notice { margin-top: 8px; color: var(--muted); font-size: 12px; }
    .content blockquote { margin: 9px 0; padding: 1px 0 1px 12px; border-left: 3px solid var(--line); color: var(--muted); }
    .content blockquote p { margin-bottom: 5px; }
    .content hr { height: 1px; margin: 16px 0; border: 0; background: var(--line); }
    .content table { width: 100%; margin: 10px 0; border-collapse: collapse; font-size: 12px; }
    .content th, .content td { padding: 6px 8px; border: 1px solid var(--line); text-align: left; vertical-align: top; }
    .content th { background: var(--subtle); font-weight: 600; }
    .content .task-check { margin: 0 7px 0 0; vertical-align: middle; }
    .changes { margin: 9px 0 12px; border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
    .changes-head { min-height: 34px; display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 5px 8px; background: var(--subtle); }
    .changes-title { font-weight: 600; }
    .change-actions { display: flex; align-items: center; gap: 9px; }
    .change-undo { height: 24px; padding: 0 6px; border: 0; border-radius: 4px; color: var(--muted); background: transparent; }
    .change-undo:hover:not(:disabled) { color: var(--fg); background: var(--hover); }
    .change-undo:disabled { opacity: .4; cursor: default; }
    .change-row { width: 100%; min-height: 32px; display: grid; grid-template-columns: minmax(0,1fr) auto; align-items: center; gap: 7px; padding: 4px 8px; border: 0; border-top: 1px solid var(--line); border-radius: 0; text-align: left; background: transparent; }
    .change-row:hover { background: var(--hover); }
    .change-path { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--muted); }
    .change-path strong { color: var(--fg); font-weight: 500; }
    .delta-add { color: var(--good); }.delta-del { color: var(--danger); margin-left: 6px; }
    .message-actions { height: 24px; display: flex; align-items: center; gap: 2px; margin-top: 5px; opacity: 0; transition: opacity .15s ease; }
    .message.assistant:hover .message-actions, .message-actions:focus-within { opacity: 1; }
    .message-action { height: 24px; padding: 0 7px; border: 0; border-radius: 6px; color: var(--muted); background: transparent; font-size: 11px; }
    .message-action:hover { color: var(--fg); background: var(--hover); }
    .composer-wrap { position: relative; padding: 7px 4px 6px; background: linear-gradient(to bottom, transparent, var(--bg) 12px); }
.goal-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 6px; margin: 0 2px 6px; font-size: 11px; color: var(--muted); }
.goal-bar.hidden { display: none; }
.goal-bar .goal-intent { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 100%; }
.goal-crit { border: 1px solid var(--border, rgba(128,128,128,.35)); border-radius: 10px; padding: 0 7px; line-height: 17px; }
.goal-crit.met { color: var(--vscode-testing-iconPassed, #73c991); }
.goal-crit.failed, .goal-crit.stale, .goal-crit.unchecked { color: var(--vscode-errorForeground, #f48771); }
    .composer { padding: 8px 8px 6px 10px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface); box-shadow: 0 3px 14px rgba(0,0,0,.10); transition: border-color .15s ease, box-shadow .15s ease; }
    .composer:focus-within { border-color: color-mix(in srgb, var(--fg) 24%, transparent); box-shadow: 0 5px 22px rgba(0,0,0,.14); }
    textarea { width: 100%; min-height: 34px; max-height: 150px; resize: none; padding: 0 2px 5px; border: 0; outline: 0; background: transparent; line-height: 1.42; }
    textarea::placeholder { color: var(--muted); opacity: .8; }
    .composer-bottom { display: grid; grid-template-columns: minmax(0,1fr) auto; align-items: center; gap: 8px; }
    .context { display: flex; gap: 2px; min-width: 0; overflow: auto; }
    .context button { height: 25px; max-width: 220px; padding: 0 7px; overflow: hidden; border: 0; border-radius: 6px; color: var(--muted); background: transparent; text-overflow: ellipsis; white-space: nowrap; font-size: 11px; }
    .context button:hover { color: var(--fg); background: var(--hover); }
    .send { width: 28px; height: 28px; display: grid; place-items: center; padding: 0; border: 0; border-radius: 50%; color: var(--bg); background: var(--fg); font-size: 15px; }
    .send:disabled { opacity: .45; }
    .mic { width: 28px; height: 28px; display: grid; place-items: center; padding: 0; border: 0; border-radius: 50%; color: var(--muted); background: transparent; transition: color .15s ease, background .15s ease; }
    .mic:hover { color: var(--fg); background: var(--hover); }
    .mic.recording { color: var(--bg); background: var(--error, #f48771); animation: mic-pulse 1.4s ease-in-out infinite; }
    .mic:disabled { opacity: .45; cursor: not-allowed; }
    @keyframes mic-pulse { 0%,100% { opacity: 1; } 50% { opacity: .55; } }
    .composer-hint { padding: 4px 4px 0; color: var(--muted); text-align: center; font-size: 9px; opacity: .75; }
    .commands { position: absolute; left: 0; right: 0; bottom: calc(100% + 7px); padding: 5px; border: 1px solid var(--line); border-radius: 7px; background: var(--vscode-dropdown-background); box-shadow: 0 8px 24px rgba(0,0,0,.22); }
    .command-item { width: 100%; display: grid; grid-template-columns: 90px minmax(0,1fr); padding: 6px 8px; border: 0; border-radius: 4px; text-align: left; background: transparent; }
    .command-item:hover { background: var(--hover); }.command-desc { color: var(--muted); }
    .backdrop { position: fixed; inset: 0; z-index: 8; display: flex; justify-content: flex-end; background: rgba(0,0,0,.22); backdrop-filter: blur(1px); }
    .sheet { width: min(360px, 94vw); height: 100%; padding: 0 16px 20px; overflow: auto; border-left: 1px solid var(--line); background: var(--bg); box-shadow: -12px 0 32px rgba(0,0,0,.18); }
    .sheet-head { position: sticky; top: 0; z-index: 2; display: flex; align-items: center; justify-content: space-between; height: 44px; background: var(--bg); }
    .sheet-head h2 { margin: 0; font-size: 13px; font-weight: 650; }
    .sheet-tabs { position: sticky; top: 44px; z-index: 2; display: grid; grid-template-columns: repeat(3,1fr); gap: 2px; margin: 0 -2px 8px; padding: 2px; border-radius: 7px; background: var(--subtle); }
    .sheet-tab { height: 28px; border: 0; border-radius: 5px; color: var(--muted); background: transparent; font-size: 11px; }
    .sheet-tab:hover { color: var(--fg); }
    .sheet-tab.active { color: var(--fg); background: var(--input); box-shadow: 0 1px 3px rgba(0,0,0,.16); }
    .section { padding: 10px 0; }
    .section + .section { border-top: 1px solid var(--line); }
    .section-title { margin-bottom: 6px; font-size: 11px; font-weight: 650; letter-spacing: .01em; }
    .field { display: grid; gap: 4px; margin-bottom: 7px; color: var(--muted); font-size: 11px; }
    .model-current { margin: 2px 0 8px; font-size: 12px; overflow-wrap: anywhere; }
    .model-search { width: 100%; margin: 4px 0 6px; }
    .model-list { display: grid; gap: 2px; max-height: 240px; overflow: auto; margin-bottom: 8px; }
    .model-row { display: flex; align-items: stretch; gap: 2px; }
    .model-row .star { flex: none; width: 26px; color: var(--muted); }
    .model-row .star.on { color: var(--vscode-charts-yellow, #e2c08d); }
    .model-pick, .route-pick { flex: 1; display: grid; gap: 1px; min-width: 0; padding: 5px 8px; text-align: left; border: 1px solid transparent; border-radius: 6px; background: transparent; color: var(--fg); }
    .model-pick:hover, .route-pick:hover:not(:disabled) { background: var(--hover); }
    .model-row.active .model-pick, .route-pick.active { border-color: var(--vscode-focusBorder, #4daafc); }
    .route-pick:disabled { opacity: .45; }
    .model-name { font-size: 12px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .model-meta { font-size: 10.5px; color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .field input, .field select { width: 100%; height: 30px; padding: 0 7px; border: 1px solid var(--line); border-radius: 5px; background: var(--input); }
    .row { display: flex; gap: 6px; align-items: center; }
    .row > * { min-width: 0; }
    .secondary { height: 30px; padding: 0 9px; border: 1px solid var(--line); border-radius: 5px; background: transparent; }
    .secondary:hover { background: var(--hover); }
    .danger { color: var(--danger); }
    .segments { display: grid; grid-template-columns: repeat(3,1fr); gap: 2px; padding: 2px; border-radius: 6px; background: var(--subtle); }
    .segments button { height: 28px; border: 0; border-radius: 4px; background: transparent; }
    .segments button.active { background: var(--input); box-shadow: 0 1px 4px rgba(0,0,0,.18); }
    .detail-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 1px; overflow: hidden; border: 1px solid var(--line); border-radius: 7px; background: var(--line); }
    .detail { min-width: 0; display: flex; flex-direction: column; gap: 2px; padding: 9px 10px; background: var(--bg); font-size: 11px; }
    .detail.wide { grid-column: 1 / -1; }
    .detail span:first-child { color: var(--muted); font-size: 9px; text-transform: uppercase; letter-spacing: .04em; }
    .detail span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .action-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 5px; }
    .action-grid .secondary { width: 100%; height: 34px; text-align: left; }
    .session-actions { margin-top: 7px; }
    .session-actions > * { flex: 1; }
    @media(max-width:520px) { .chats { padding: 12px 10px 22px; }.thread { padding: 9px 3px 16px; }.composer-wrap { padding-left: 3px; padding-right: 3px; }.context .model-label, .composer-hint { display:none; }.message.user .body { max-width: 88%; } }
    ${fs.readFileSync(path.join(__dirname, "product.css"), "utf8")}
  </style>
</head>
<body>
  <div class="app">
    <header id="header" class="header">
      <button id="back" class="icon" title="Chats" aria-label="Back to chats"><svg viewBox="0 0 24 24"><path d="m15 18-6-6 6-6"/></svg></button>
      <div class="title-wrap">
        <div id="title" class="title">Cortex</div>
        <div id="status" class="status">Ready</div>
      </div>
      <div class="header-actions">
        <button id="new" class="icon" title="New chat" aria-label="New chat"><svg viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg></button>
        <button id="controls" class="icon" title="Cortex controls" aria-label="Cortex controls"><svg viewBox="0 0 24 24"><circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/></svg></button>
      </div>
    </header>
    <main class="main">
      <section id="chats" class="view chats hidden"></section>
      <section id="thread" class="view thread"></section>
    </main>
    <div id="composerWrap" class="composer-wrap">
      <div id="goal" class="goal-bar hidden" role="status" aria-live="polite"></div>
      <div id="commandMenu" class="commands hidden"></div>
      <div class="composer">
        <textarea id="prompt" placeholder="Ask Cortex to build, debug, or explain…" aria-label="Message Cortex"></textarea>
        <div class="composer-bottom">
          <div class="context">
            <button id="cwd" title="Working directory">Work locally</button>
            <button id="model" class="model-label" title="Model">model</button>
          </div>
          <button id="mic" class="mic" title="Dictate (microphone)" aria-label="Dictate" aria-pressed="false"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0"/><path d="M12 17v4"/><path d="M8 21h8"/></svg></button>
          <button id="send" class="send" title="Send">&#8593;</button>
          <button id="stop" class="send hidden" title="Stop">&#9632;</button>
        </div>
      </div>
      <div class="composer-hint">Cortex can make mistakes. Review code and commands before using them.</div>
    </div>
  </div>
  <div id="backdrop" class="backdrop hidden"><aside id="sheet" class="sheet"></aside></div>
  <script nonce="${nonce}">
    const vscode = acquireVsCodeApi();
    const $ = (id) => document.getElementById(id);
    const els = { goal:$("goal"), header:$("header"), back:$("back"), title:$("title"), status:$("status"), chats:$("chats"), thread:$("thread"), composer:$("composerWrap"), prompt:$("prompt"), send:$("send"), stop:$("stop"), cwd:$("cwd"), model:$("model"), commandMenu:$("commandMenu"), backdrop:$("backdrop"), sheet:$("sheet"), mic:$("mic") };
    let state = { messages:[], busy:false, meta:{} };
    const savedView = vscode.getState?.() || {};
    let page = savedView.page === "chats" ? "chats" : "thread";
    els.prompt.value = savedView.draft || "";
    let firstHydrate = true;
    let sheetSection = "session";
    const disclosureState = new Map();
    const slashCommands = [
      ["/new","Start a new session"],["/undo","Restore the last managed edit"],["/cd","Change working directory"],
      ["/pwd","Show working directory"],["/session","Session details"],["/model","Select model"],
      ["/pruner","Select pruner"],["/switch","Switch session"],["/trace","Open trace"],
      ["/config","Open config"],["/tui","Open Cortex TUI"],["/quit","Stop Cortex runtime"],["/help","All controls"]
    ];
    function post(type,payload={}) { vscode.postMessage({type,...payload}); }
    function send() { const prompt=els.prompt.value.trim(); if(!prompt||state.busy)return; post("ask",{prompt}); els.prompt.value=""; autoGrow(); renderCommandMenu(); els.send.disabled=true; }
    els.send.onclick=send; els.stop.onclick=()=>post("cancel");
    // Dictation relays the browser mic to the Android Remote Workstation
    // gateway's speech service (ws://host:8765). The host owns the WS so the
    let dictating=false, micStream=null, micCtx=null, micProc=null, micSource=null, dict=null;
    // Partials carry the whole transcript so far, so dictation owns one span of
    // the prompt (between before and after) and rewrites it on every update.
    function dictBegin(){ const v=els.prompt.value; const a=els.prompt.selectionStart==null?v.length:els.prompt.selectionStart; const b=els.prompt.selectionEnd==null?a:els.prompt.selectionEnd; dict={before:v.slice(0,a),after:v.slice(b)}; }
    function dictWrite(text,final){ if(!dict) dictBegin(); const t=String(text||"").trim(); const pre=t&&dict.before&&dict.before.slice(-1).trim()?" ":""; const post=final&&t&&dict.after&&dict.after.charAt(0).trim()?" ":""; const head=dict.before+pre+t+post; els.prompt.value=head+dict.after; els.prompt.selectionStart=els.prompt.selectionEnd=head.length; autoGrow(); renderCommandMenu(); els.send.disabled=!els.prompt.value.trim()||state.busy; if(final){ dict=null; els.prompt.focus(); } }
    function setMicState(on,disabled,host){ if(on&&!dictating) dictBegin(); dictating=on; els.mic.classList.toggle("recording",on); els.mic.setAttribute("aria-pressed",String(on)); els.mic.disabled=Boolean(disabled); if(!on||host) stopMicCapture(); else if(!micStream) startMicCapture(); }
    els.mic.onclick=()=>{ if(dictating) post("dictationStop"); else post("dictationStart"); };
    async function startMicCapture(){
      try { micStream=await navigator.mediaDevices.getUserMedia({audio:{channelCount:1,echoCancellation:true,noiseSuppression:true,autoGainControl:true},video:false}); }
      catch(e){ setMicState(false,false); post("dictationAbort"); return; }
      micCtx=new AudioContext({sampleRate:48000});
      micSource=micCtx.createMediaStreamSource(micStream);
      const bufSize=4096; const ratio=48000/16000;
      micProc=micCtx.createScriptProcessor(bufSize,1,1);
      micProc.onaudioprocess=(e)=>{
        const input=e.inputBuffer.getChannelData(0);
        const outLen=Math.floor(input.length/ratio); const out=new Int16Array(outLen);
        for(let i=0;i<outLen;i++){ const idx=Math.floor(i*ratio); let s=Math.max(-1,Math.min(1,input[idx])); out[i]=s<0?s*0x8000:s*0x7FFF; }
        let bytes=""; for(let i=0;i<out.length;i++) bytes+=String.fromCharCode(out[i]&0xff,(out[i]>>8)&0xff);
        post("dictationChunk",{data:btoa(bytes)});
      };
      micSource.connect(micProc); micProc.connect(micCtx.destination);
    }
    function stopMicCapture(){ if(micProc){micProc.disconnect();micProc=null;} if(micSource){micSource.disconnect();micSource=null;} if(micStream){micStream.getTracks().forEach(t=>t.stop());micStream=null;} if(micCtx){micCtx.close();micCtx=null;} }
    window.addEventListener("message",({data:msg})=>{
      if(msg.type==="dictationState") setMicState(Boolean(msg.recording),msg.disabled,msg.host);
      else if(msg.type==="dictationPartial") dictWrite(msg.text,false);
      else if(msg.type==="dictationFinal") dictWrite(msg.text,true);
      else if(msg.type==="dictationError"){ setMicState(false,false); }
    });
    els.back.onclick=()=>{ page="chats"; render(); };
    $("new").onclick=()=>{ page="thread"; post("newChat"); els.prompt.focus(); };
    $("controls").onclick=()=>openSheet("session");
    els.cwd.onclick=()=>openSheet("workspace"); els.model.onclick=()=>openSheet("model");
    els.backdrop.onclick=(event)=>{ if(event.target===els.backdrop) closeSheet(); };
    els.prompt.addEventListener("input",()=>{ autoGrow(); renderCommandMenu(); els.send.disabled=!els.prompt.value.trim()||state.busy; });
    els.prompt.addEventListener("keydown",(event)=>{ if(event.key==="Escape") return closeSheet(); if(event.key==="Enter"&&!event.shiftKey&&!event.altKey&&!event.ctrlKey&&!event.metaKey&&!event.isComposing){event.preventDefault();send();} });
    els.commandMenu.onclick=(event)=>{ const b=event.target.closest("button[data-command]"); if(!b)return; els.prompt.value=b.dataset.command+(b.dataset.command==="/cd"?" ":""); renderCommandMenu(); if(b.dataset.command!=="/cd") send(); else els.prompt.focus(); };
    els.chats.onclick=(event)=>{ const b=event.target.closest("button[data-session]"); if(b){page="thread";post("selectSession",{path:b.dataset.session});render();return;} const c=event.target.closest("button[data-command]");if(c)post("command",{command:c.dataset.command}); };
    els.thread.onclick=(event)=>{ const b=event.target.closest("button[data-open-tool]");if(b)post("openToolPath",{tool:JSON.parse(decodeURIComponent(b.dataset.openTool))});const d=event.target.closest("button[data-diff]");if(d)post("openDiff",{path:decodeURIComponent(d.dataset.diff)}); };
    els.thread.addEventListener("toggle",(event)=>{const key=event.target?.dataset?.disclosureKey;if(key)disclosureState.set(key,event.target.open);},true);
    window.addEventListener("message",({data:msg})=>{
      if(msg.type==="hydrate"){state=msg.state;if(firstHydrate){page=savedView.page==="chats"?"chats":"thread";firstHydrate=false;}render();}
      if(msg.type==="message"){state.messages.push(msg.message);renderThread(true);}
      if(msg.type==="modelResults"){modelData=msg.data||{};refreshSheet();}
      if(msg.type==="endpointResults"){routeData=msg.data||null;refreshSheet();}
      if(msg.type==="assistantDelta"){const m=state.messages.find(x=>x.id===msg.id);if(m)m.content+=msg.text;renderThread(true);}
      if(msg.type==="messageUpdate"){const i=state.messages.findIndex(x=>x.id===msg.message.id);if(i>=0)state.messages[i]=msg.message;renderThread(true);}
      if(msg.type==="sessionHistory"){state.messages=Array.isArray(msg.messages)?msg.messages:[];page="thread";render();}
      if(msg.type==="meta"){state.meta=msg.meta||state.meta;state.busy=Boolean(msg.busy);render();}
      if(msg.type==="showControls")openSheet(msg.section||"session");
      if(msg.type==="showChats"){page="chats";render();}
    });
    function renderGoal(goal){const bar=els.goal;if(!goal||page==="chats"){bar.classList.add("hidden");bar.replaceChildren();return;}bar.classList.remove("hidden");const intent=document.createElement("span");intent.className="goal-intent";intent.textContent="Goal: "+goal.intent;intent.title=goal.intent;const items=[intent];const label={met:"✓",failed:"✗",stale:"↻",open:"·",unverifiable:"?"};if(goal.unchecked){const c=document.createElement("span");c.className="goal-crit unchecked";c.textContent="no check recorded";c.title="Files changed but no criteria were recorded";items.push(c);}for(const k of goal.criteria||[]){const c=document.createElement("span");c.className="goal-crit "+k.state;c.textContent=k.id+" "+(label[k.state]||k.state);c.title=k.text+" — "+k.state+(k.evidence?" (#"+k.evidence+")":"")+(k.oracle?" · oracle: "+k.oracle:"")+(k.note?" · "+k.note:"");c.setAttribute("aria-label",k.id+" "+k.state+": "+k.text);items.push(c);}bar.replaceChildren(...items);}
    function render(){ const meta=state.meta||{}; const status=meta.error?"Unavailable":meta.undoing?"Undoing edit":state.busy?"Working":(meta.status||"Ready"); els.title.textContent=page==="chats"?"Chats":(meta.sessionTitle||"Cortex"); els.status.textContent=page==="chats"?(meta.sessions?.length||0)+" conversations":status;els.status.className="status "+(meta.error?"error":state.busy||meta.undoing?"busy":"");els.header.classList.toggle("chats-page",page==="chats");els.back.classList.toggle("hidden",page==="chats");els.chats.classList.toggle("hidden",page!=="chats"); els.thread.classList.toggle("hidden",page!=="thread"); els.composer.classList.toggle("hidden",page!=="thread"); els.cwd.textContent=shortPath(meta.cwd||"Work locally"); els.model.textContent=meta.model||"Model"; els.send.classList.toggle("hidden",state.busy);els.stop.classList.toggle("hidden",!state.busy);els.send.disabled=!els.prompt.value.trim()||meta.undoing; renderChats();renderThread();if(!els.backdrop.classList.contains("hidden"))renderSheet(); }
    function renderChats(){ const meta=state.meta||{}; const sessions=meta.sessions||[]; const query=(els.chats.querySelector("input")?.value||"").toLowerCase(); const root=document.createDocumentFragment();const search=document.createElement("input");search.className="search";search.placeholder="Search chats";search.value=query;search.oninput=()=>renderChats();root.append(search);const quick=div("quick");[["/undo","Undo"],["/session","Session"],["/model","Model"],["/pruner","Pruner"],["/trace","Trace"],["/config","Config"],["/tui","TUI"]].forEach(([cmd,label])=>{const b=button(label,"text-button");b.dataset.command=cmd;quick.append(b);});root.append(quick);let lastGroup="";for(const s of sessions.filter(x=>!query||((x.title||"")+" "+(x.cwd||"")).toLowerCase().includes(query))){const group=dateGroup(s.started_at);if(group!==lastGroup){const label=div("group-label");label.textContent=group;root.append(label);lastGroup=group;}const b=button("","chat-row"+(s.current?" active":""));b.dataset.session=s.path;const main=document.createElement("span");const title=div("chat-title");title.textContent=s.title||"Untitled chat";const sub=div("chat-sub");sub.textContent=shortPath(s.cwd||s.path||"");main.append(title,sub);const turn=div("chat-turn");turn.textContent=s.turn?String(s.turn):"";b.append(main,turn);root.append(b);}els.chats.replaceChildren(root); }
    function renderThread(forceBottom=false){ const atBottom=els.thread.scrollTop+els.thread.clientHeight>=els.thread.scrollHeight-80; const root=document.createDocumentFragment();const task=state.meta?.task;if(task){const box=div("task");const goal=div("task-goal");goal.textContent=task.goal||"Current task";box.append(goal);(task.steps||[]).forEach((step,i)=>{const row=div("task-step");row.textContent=(step.done?"✓ ":i===task.current_step?"› ":"  ")+(step.description||"");box.append(row);});root.append(box);}if(!state.messages.length){const empty=div("empty");const inner=document.createElement("div");const mark=div("empty-mark");mark.textContent="What can I help you build?";const copy=div("empty-sub");copy.textContent=state.meta?.error||"Ask Cortex to work in your codebase, explain a problem, or make a change.";inner.append(mark,copy);empty.append(inner);root.append(empty);}else state.messages.forEach(m=>{try{root.append(renderMessage(m));}catch(error){const fallback=document.createElement("article");fallback.className="message "+(m.role||"assistant");const body=div("body");body.textContent=m.content||"Historical activity";fallback.append(body);root.append(fallback);}});els.thread.replaceChildren(root);if(forceBottom||atBottom)els.thread.scrollTop=els.thread.scrollHeight; }
    function renderMessage(message){const wrap=document.createElement("article");wrap.className="message "+message.role;const body=div("body");if(message.role==="user"){body.textContent=message.content||"";}else{if(message.reasoning){const label=div("reasoning-label");label.textContent="Reasoning";const rb=div("reasoning-body");rb.textContent=message.reasoning;body.append(label,rb);}const content=div("content");if(message.content)renderText(content,message.content);else if(message.status==="running"){const w=div("working");w.append(document.createElement("i"),document.createElement("i"),document.createElement("i"));content.append(w);}body.append(content);const changes=(message.events||[]).filter(e=>e.kind==="tool"&&e.name==="write"&&e.change);if(changes.length)body.append(renderChanges(changes));const activity=message.events||[];if(activity.length)body.append(renderActivity(message.id,activity));if(message.notice){const n=div("notice");n.textContent=message.notice;body.append(n);}if(message.content&&message.status!=="running"){const actions=div("message-actions");const copy=button("Copy","message-action");copy.title="Copy response";copy.onclick=async()=>{await copyText(message.content);copy.textContent="Copied";setTimeout(()=>copy.textContent="Copy",1200);};actions.append(copy);body.append(actions);}}wrap.append(body);return wrap; }
    function renderChanges(events){const unique=new Map();events.forEach(e=>unique.set(e.change.path,e.change));const changes=[...unique.values()];const box=div("changes");const head=div("changes-head");const title=div("changes-title");title.textContent="Edited "+changes.length+" file"+(changes.length===1?"":"s");const actions=div("change-actions");const totals=div("");const add=document.createElement("span");add.className="delta-add";add.textContent="+"+changes.reduce((n,c)=>n+(c.added||0),0);const del=document.createElement("span");del.className="delta-del";del.textContent="-"+changes.reduce((n,c)=>n+(c.removed||0),0);totals.append(add,del);const undo=button(state.meta?.undoing?"Undoing…":"Undo","change-undo");undo.disabled=state.busy||state.meta?.undoing;undo.title=undoTarget();undo.onclick=(event)=>{event.stopPropagation();post("undo");};actions.append(totals,undo);head.append(title,actions);box.append(head);changes.forEach(change=>{const row=button("","change-row");row.dataset.diff=encodeURIComponent(change.path);const p=div("change-path");const name=document.createElement("strong");name.textContent=change.name;const dir=document.createElement("span");const slash=change.relative.lastIndexOf("/");dir.textContent=slash>=0?"  "+change.relative.slice(0,slash+1):"";p.append(name,dir);const delta=div("");const a=document.createElement("span");a.className="delta-add";a.textContent="+"+(change.added||0);const d=document.createElement("span");d.className="delta-del";d.textContent="-"+(change.removed||0);delta.append(a,d);row.append(p,delta);box.append(row);});return box; }
    function renderActivity(messageId,events){const tools=events.filter(e=>e.kind==="tool");const running=events.some(e=>e.status==="running");const details=disclosure("activity:"+messageId,"activity",events.length>0);const summary=document.createElement("summary");summary.textContent=running?"Working":tools.length?"Tool calls · "+tools.length:"Activity";details.append(summary);const list=div("activity-list");events.forEach((event,index)=>{const row=disclosure("tool:"+messageId+":"+(event.id||event.name||index),"tool",false);const head=document.createElement("summary");head.className="tool-head";const status=document.createElement("span");status.className="tool-state "+(event.status||"");status.textContent=event.status==="done"?"✓":event.status==="error"?"!":event.status==="reverted"?"↩":"·";const main=document.createElement("span");const name=document.createElement("span");name.className="tool-name";name.textContent=event.name||event.title||event.kind;const sub=document.createElement("span");sub.className="tool-summary";sub.textContent=summarize(event);main.append(name,sub);const end=div("tool-status");end.textContent=event.status||"";head.append(status,main,end);row.append(head);const body=div("tool-body");if(event.args){body.append(toolLabel("Input"));const pre=document.createElement("pre");pre.textContent=formatJSON(event.args);body.append(pre);}body.append(toolLabel(event.status==="error"?"Error":"Output"));if(event.result||event.detail){const pre=document.createElement("pre");pre.textContent=formatJSON(event.result||event.detail);body.append(pre);}else{const empty=div("tool-empty");empty.textContent=event.status==="running"?"Waiting for tool output…":"No output returned.";body.append(empty);}const args=parseJSON(event.args);const filePath=args.path||args.file;if(filePath){const actions=div("tool-actions");const open=button("Open file","secondary");open.dataset.openTool=encodeURIComponent(JSON.stringify(event));actions.append(open);if(event.name==="write"){if(event.change?.path){const diff=button("Open diff","secondary");diff.dataset.diff=encodeURIComponent(event.change.path);actions.append(diff);}const undo=button(event.status==="reverted"?"Reverted":"Undo "+fileName(filePath),"secondary");undo.disabled=state.busy||state.meta?.undoing||event.status==="reverted"||!event.change?.undoable;undo.title=event.status==="reverted"?"This write was reverted":event.change?.undoable?"Restore this write byte for byte":"Undo newer writes before this one";undo.onclick=(click)=>{click.stopPropagation();post("undo",{path:event.change?.path||filePath});};actions.append(undo);}body.append(actions);}row.append(body);list.append(row);});details.append(list);return details; }
    function renderText(container,text){
      const fence=String.fromCharCode(96).repeat(3),lines=String(text).split(/\\r?\\n/);let paragraph=[],code=[],inCode=false,language="",list=null;
      const flushParagraph=()=>{if(!paragraph.length)return;const p=document.createElement("p");paragraph.forEach((line,index)=>{appendInline(p,line.trimEnd());if(index<paragraph.length-1)p.append(line.endsWith("  ")?document.createElement("br"):document.createTextNode(" "));});container.append(p);paragraph=[];};
      const flushList=()=>{if(list){container.append(list);list=null;}};
      const flushCode=()=>{const pre=document.createElement("pre"),el=document.createElement("code");if(language)el.className="language-"+language;el.textContent=code.join("\\n");pre.append(el);container.append(pre);code=[];language="";};
      const flush=()=>{flushParagraph();flushList();};
      for(let i=0;i<lines.length;i++){const line=lines[i];
        if(line.trimStart().startsWith(fence)){if(inCode){flushCode();inCode=false;}else{flush();inCode=true;language=line.trim().slice(3).trim().split(/\\s+/)[0]||"";}continue;}
        if(inCode){code.push(line);continue;}
        if(!line.trim()){flush();continue;}
        const heading=line.match(/^(#{1,6})\\s+(.+?)\\s*#*$/);if(heading){flush();const h=document.createElement("h"+Math.min(3,heading[1].length));appendInline(h,heading[2]);container.append(h);continue;}
        if(/^\\s{0,3}([-*_])(?:\\s*\\1){2,}\\s*$/.test(line)){flush();container.append(document.createElement("hr"));continue;}
        if(/^\\s*>/.test(line)){flush();const quote=document.createElement("blockquote"),quoted=[];while(i<lines.length&&/^\\s*>/.test(lines[i])){quoted.push(lines[i].replace(/^\\s*>\\s?/,""));i++;}i--;renderText(quote,quoted.join("\\n"));container.append(quote);continue;}
        if(line.includes("|")&&i+1<lines.length&&/^\\s*\\|?\\s*:?-+:?\\s*(\\|\\s*:?-+:?\\s*)+\\|?\\s*$/.test(lines[i+1])){flush();const rows=[line];i+=2;while(i<lines.length&&lines[i].includes("|")&&lines[i].trim()){rows.push(lines[i]);i++;}i--;container.append(renderTable(rows));continue;}
        const bullet=line.match(/^\\s*[-*+]\\s+(.+)$/),ordered=line.match(/^\\s*\\d+[.)]\\s+(.+)$/);if(bullet||ordered){flushParagraph();const tag=ordered?"ol":"ul";if(!list||list.tagName.toLowerCase()!==tag){flushList();list=document.createElement(tag);}const li=document.createElement("li"),value=(bullet||ordered)[1],task=value.match(/^\\[([ xX])\\]\\s+(.+)$/);if(task){const check=document.createElement("input");check.type="checkbox";check.disabled=true;check.checked=task[1].toLowerCase()==="x";check.className="task-check";li.append(check);appendInline(li,task[2]);}else appendInline(li,value);list.append(li);continue;}
        paragraph.push(line);
      }
      flush();if(inCode)flushCode();
    }
    function renderTable(rows){const table=document.createElement("table"),head=document.createElement("thead"),body=document.createElement("tbody");rows.forEach((row,index)=>{const tr=document.createElement("tr");splitTableRow(row).forEach(value=>{const cell=document.createElement(index?"td":"th");appendInline(cell,value);tr.append(cell);});(index?body:head).append(tr);});table.append(head,body);return table;}
    function splitTableRow(row){return row.trim().replace(/^\\||\\|$/g,"").split(/(?<!\\\\)\\|/).map(value=>value.replace(/\\\\\\|/g,"|").trim());}
    function appendInline(container,text){const tick=String.fromCharCode(96);const pattern=/(\\[[^\\]]+\\]\\(https?:\\/\\/[^\\s)]+\\)|\`[^\`]+\`|\\*\\*[^*]+\\*\\*|~~[^~]+~~|\\*[^*]+\\*|https?:\\/\\/[^\\s]+)/g;let last=0;for(const match of String(text).matchAll(pattern)){if(match.index>last)container.append(document.createTextNode(text.slice(last,match.index)));const token=match[0];let el;const link=token.match(/^\\[([^\\]]+)\\]\\((https?:\\/\\/[^)]+)\\)$/);if(link){el=document.createElement("a");el.href=link[2];el.textContent=link[1];}else if(token.startsWith(tick)){el=document.createElement("code");el.textContent=token.slice(1,-1);}else if(token.startsWith("**")){el=document.createElement("strong");el.textContent=token.slice(2,-2);}else if(token.startsWith("~~")){el=document.createElement("s");el.textContent=token.slice(2,-2);}else if(token.startsWith("*")){el=document.createElement("em");el.textContent=token.slice(1,-1);}else{el=document.createElement("a");el.href=token;el.textContent=token;}if(el.tagName==="A"){el.target="_blank";el.rel="noopener noreferrer";}container.append(el);last=match.index+token.length;}if(last<text.length)container.append(document.createTextNode(text.slice(last)));}
    function renderCommandMenu(){const value=els.prompt.value.trimStart();if(!value.startsWith("/")||value.includes(" ")){els.commandMenu.classList.add("hidden");return;}const matches=slashCommands.filter(([cmd])=>cmd.startsWith(value));els.commandMenu.replaceChildren(...matches.map(([cmd,desc])=>{const b=button("","command-item");b.dataset.command=cmd;const c=document.createElement("code");c.textContent=cmd;const d=div("command-desc");d.textContent=desc;b.append(c,d);return b;}));els.commandMenu.classList.toggle("hidden",!matches.length); }
    function openSheet(section){sheetSection=section==="workspace"||section==="model"?"setup":section;els.backdrop.classList.remove("hidden");renderSheet();}
    function closeSheet(){els.backdrop.classList.add("hidden");}
    function renderSheet(){const m=state.meta||{};const root=document.createDocumentFragment();const head=div("sheet-head");const h=document.createElement("h2");h.textContent="Cortex";const close=button("×","icon");close.title="Close";close.setAttribute("aria-label","Close controls");close.onclick=closeSheet;head.append(h,close);root.append(head);const tabs=div("sheet-tabs");[["setup","Setup"],["session","Session"],["actions","Actions"]].forEach(([key,label])=>{const b=button(label,"sheet-tab"+(sheetSection===key?" active":""));b.onclick=()=>{sheetSection=key;renderSheet();};tabs.append(b);});root.append(tabs);if(sheetSection==="setup")root.append(sectionWorkspace(m),sectionModels(m));else if(sheetSection==="actions")root.append(sectionCommands());else root.append(sectionSession(m));els.sheet.replaceChildren(root); }
    function sectionWorkspace(m){const s=section("Workspace");const label=document.createElement("label");label.className="field";label.textContent="Working directory";const row=div("row");const input=document.createElement("input");input.value=m.cwd||"";const apply=button("Apply","secondary");apply.onclick=()=>post("changeCwd",{path:input.value});row.append(input,apply);label.append(row);s.append(label);return s; }
    let modelData={},routeData=null,modelQuery="",modelFilter="all",modelTimer=null,modelAsked=false,routeAsked="",sheetKey="";
    function refreshSheet(){if(els.backdrop.classList.contains("hidden")||sheetSection!=="setup")return;const typing=document.activeElement?.classList?.contains("model-search");renderSheet();if(typing){const i=els.sheet.querySelector(".model-search");if(i){i.focus();i.setSelectionRange(i.value.length,i.value.length);}}}
    function refreshSheetOnChoice(){const m=state.meta||{};const key=[m.model,m.route,m.routeAuto,(m.favorites||[]).join(",")].join("|");if(key!==sheetKey){sheetKey=key;refreshSheet();}}
    function perM(v){return v>0?"$"+(v*1e6).toFixed(2):"free";}
    function isFav(id){return (state.meta?.favorites||[]).includes(id);}
    function modelList(list,m){const box=div("model-list");box.setAttribute("role","list");for(const x of list){const row=div("model-row"+(x.id===m.model?" active":""));row.setAttribute("role","listitem");const fav=isFav(x.id);const star=button(fav?"★":"☆","icon star"+(fav?" on":""));star.setAttribute("aria-label",(fav?"Remove from favorites: ":"Add to favorites: ")+x.id);star.onclick=()=>{post("toggleFavorite",{model:x.id,on:!fav});post("modelsSearch",{query:modelQuery,filter:modelFilter});};const pick=button("","model-pick");pick.title=x.id;pick.setAttribute("aria-label","Use "+x.id);const name=document.createElement("span");name.className="model-name";name.textContent=x.name||x.id;const meta=document.createElement("span");meta.className="model-meta";meta.textContent=x.id+(x.variable?" · variable pricing: bills the model it routes to":x.prompt!==undefined?" · in "+perM(x.prompt)+" · out "+perM(x.completion)+"/M":"");pick.append(name,meta);pick.onclick=()=>post("selectModel",{provider:m.provider||"openrouter",model:x.id});row.append(star,pick);box.append(row);}return box;}
    function sectionRoute(m){const s=div("route");const t=div("section-title");t.textContent="Provider";s.append(t);if(!routeData||routeData.model!==m.model){if(routeAsked!==m.model){routeAsked=m.model;post("loadEndpoints",{model:m.model});}const w=div("model-meta");w.textContent="Loading providers…";s.append(w);return s;}const eps=[...(routeData.endpoints||[])].sort((a,b)=>(b.eligible-a.eligible)||(a.cost_per_request-b.cost_per_request));const auto=eps.find(e=>e.tag===routeData.auto);const p=routeData.profile||{};const note=div("model-meta");note.textContent="Cost per request for your usage: ~"+Math.round((p.input||0)/1000)+"K in, ~"+Math.round((p.output||0)/100)/10+"K out, "+Math.round((p.hit_rate||0)*100)+"% cache hits";s.append(note);const box=div("model-list");const row=(label,sub,active,disabled,route)=>{const b=button("","route-pick"+(active?" active":""));b.disabled=disabled;b.setAttribute("aria-pressed",String(active));const a=document.createElement("span");a.className="model-name";a.textContent=label;const c=document.createElement("span");c.className="model-meta";c.textContent=sub;b.append(a,c);b.onclick=()=>post("selectRoute",{route});box.append(b);};row("Auto: cheapest for your usage",auto?auto.tag+" · $"+auto.cost_per_request.toFixed(4)+"/request":"no eligible provider",m.routeAuto,false,"");for(const e of eps)row(e.tag,"$"+e.cost_per_request.toFixed(4)+"/request · in "+perM(e.prompt)+" · cache "+perM(e.cache_read)+" · out "+perM(e.completion)+"/M"+(e.uptime>=0?" · up "+Math.round(e.uptime)+"%":"")+(e.eligible?"":" · not usable"),!m.routeAuto&&m.route===e.tag,!e.eligible,e.tag);s.append(box);return s;}
    function sectionModels(m){const s=section("Model");if(!modelAsked){modelAsked=true;post("modelsSearch",{query:modelQuery,filter:modelFilter});}const cur=div("model-current");cur.textContent=m.model?"Using "+m.model+(m.route?" via "+m.route:""):"No model selected";s.append(cur);if((modelData.favorites||[]).length){const f=div("section-title");f.textContent="Favorites";s.append(f,modelList(modelData.favorites,m));}const search=document.createElement("input");search.type="search";search.className="model-search";search.placeholder="Search OpenRouter models";search.setAttribute("aria-label","Search OpenRouter models");search.value=modelQuery;search.oninput=()=>{modelQuery=search.value;clearTimeout(modelTimer);modelTimer=setTimeout(()=>post("modelsSearch",{query:modelQuery,filter:modelFilter}),250);};const filters=div("segments");filters.setAttribute("role","group");filters.setAttribute("aria-label","Model filter");[["all","All"],["free","Free"]].forEach(([key,label])=>{const b=button(label,modelFilter===key?"active":"");b.setAttribute("aria-pressed",String(modelFilter===key));b.onclick=()=>{modelFilter=key;post("modelsSearch",{query:modelQuery,filter:modelFilter});renderSheet();};filters.append(b);});const count=div("model-meta");count.textContent=(modelData.models||[]).length+" models";s.append(search,filters,count,modelList(modelData.models||[],m));if(m.openrouter)s.append(sectionRoute(m));const pp=m.prunerProvider||m.provider||"openrouter";const prunerProviders=(modelData.free||[]).length?{...m.providers,[pp]:[...new Set([...(m.providers?.[pp]||[]),...modelData.free.map(x=>x.id)])]}:m.providers;s.append(modelField("Context pruner",m.prunerProvider,m.pruner,"selectPruner",prunerProviders,m.prunerModels));const label=div("section-title");label.textContent="Prune mode";s.append(label);const seg=div("segments");["low","moderate","extreme"].forEach(mode=>{const b=button(mode,mode===m.pruneMode?"active":"");b.onclick=()=>post("setPruneMode",{mode});seg.append(b);});s.append(seg);return s; }
    function modelField(label,currentProvider,currentModel,type,providers,pool){const wrap=document.createElement("label");wrap.className="field";wrap.textContent=label;const select=document.createElement("select");if(pool?.length>1){const option=document.createElement("option");option.value="";option.disabled=true;option.selected=true;option.textContent="Free review pool: "+pool.join(" + ");select.append(option);wrap.title="Every pool model must agree before a block is removed. Choosing one model replaces the pool.";}for(const [provider,models] of Object.entries(providers||{})){const group=document.createElement("optgroup");group.label=provider;for(const model of models){if(type==="selectPruner"&&!model.endsWith(":free"))continue;const option=document.createElement("option");option.value=provider+"\u0000"+model;option.textContent=model;option.selected=provider===currentProvider&&model===currentModel;group.append(option);}select.append(group);}select.onchange=()=>{const [provider,model]=select.value.split("\u0000");post(type,{provider,model});};wrap.append(select);return wrap; }
    function sectionSession(m){const s=section("Current session");const grid=div("detail-grid");[["Title",m.sessionTitle,"wide"],["Turn",m.turn],["Messages",m.messageCount],["Undo stack",m.edits?.length||0],["Tokens",(m.usage?.prompt||0)+" in · "+(m.usage?.completion||0)+" out"],["Next undo",editLabel(m.edits?.at?.(-1)),"wide"],["Session file",m.sessionPath,"wide"]].forEach(([k,v,size])=>{const d=div("detail"+(size?" "+size:""));const a=document.createElement("span");a.textContent=k;const b=document.createElement("span");b.textContent=v??"";b.title=String(v??"");d.append(a,b);grid.append(d);});s.append(grid);const row=div("row session-actions");const undo=button(m.undoing?"Undoing…":"Undo last edit","secondary");undo.disabled=state.busy||m.undoing;undo.title=undoTarget();undo.onclick=()=>post("undo");const reset=button("Reset session","secondary danger");reset.disabled=state.busy||m.undoing;reset.onclick=()=>post("resetSession");row.append(undo,reset);s.append(row);return s; }
    function sectionCommands(){const s=section("Open & manage");const row=div("action-grid");[["showChats","Chats"],["openTrace","Trace log"],["openSession","Session JSON"],["openConfig","Configuration"],["openTerminal","Cortex TUI"],["restart","Restart runtime"]].forEach(([action,label])=>{const b=button(label,"secondary");b.onclick=()=>{if(action==="showChats"){page="chats";closeSheet();render();}else post(action);};row.append(b);});s.append(row);return s; }
    function section(title){const s=div("section");const h=div("section-title");h.textContent=title;s.append(h);return s;}
    function disclosure(key,className,defaultOpen){const el=document.createElement("details");el.className=className;el.dataset.disclosureKey=key;el.open=disclosureState.has(key)?disclosureState.get(key):Boolean(defaultOpen);return el;}
    function editLabel(edit){const value=edit?.Path||edit?.path||"";return value?shortPath(value):"Runtime managed edit";}
    function undoTarget(){const edits=state.meta?.edits||[];const target=editLabel(edits[edits.length-1]);return "Restore "+target+" byte for byte";}
    function toolLabel(text){const label=div("tool-section-label");label.textContent=text;return label;}
    function fileName(value){return String(value||"").split(/[\\/]/).filter(Boolean).pop()||"write";}
    function div(className){const el=document.createElement("div");el.className=className;return el;}
    function button(text,className){const el=document.createElement("button");el.className=className;el.textContent=text;return el;}
    function autoGrow(){els.prompt.style.height="auto";els.prompt.style.height=Math.min(150,Math.max(34,els.prompt.scrollHeight))+"px";}
    function shortPath(value){if(!value)return "";const parts=String(value).replaceAll(String.fromCharCode(92),"/").split("/").filter(Boolean);return parts.length>2?"…/"+parts.slice(-2).join("/"):value;}
    function dateGroup(value){const date=new Date(value);if(Number.isNaN(date.getTime()))return "Older";const days=Math.floor((Date.now()-date.getTime())/86400000);return days<1?"Today":days<7?"Previous 7 days":"Older";}
    function parseJSON(value){if(!value)return{};if(typeof value==="object")return value;try{return JSON.parse(value);}catch{return{};}}
    function formatJSON(value){if(typeof value==="string"){try{return JSON.stringify(JSON.parse(value),null,2);}catch{return value;}}return JSON.stringify(value,null,2);}
    function summarize(event){const args=parseJSON(event.args);if(Array.isArray(args.files)&&args.files.length)return args.files.length===1?String(args.files[0]?.path||args.files[0]):args.files.length+" files: "+args.files.map(f=>fileName(f?.path||f)).join(", ");return args.path||args.command||args.pattern||args.query||args.action||event.detail||"";}
    async function copyText(value){if(navigator.clipboard?.writeText){await navigator.clipboard.writeText(value);return;}const area=document.createElement("textarea");area.value=value;area.style.position="fixed";area.style.opacity="0";document.body.append(area);area.select();document.execCommand("copy");area.remove();}
    ${fs.readFileSync(path.join(__dirname, "product.js"), "utf8")}
    post("ready");
  </script>
</body></html>`;
}

function readSessionHistory(sessionPath) {
  const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
  const messages = [];
  const calls = new Map();
  let assistant;
  for (const item of session.messages || []) {
    if (item.role === "system") {
      const reverted = sessionContent(item.content).match(/^\[the edit to (.+) was reverted;/);
      if (reverted) {
        const revertedPath = reverted[1];
        const write = messages.flatMap((message) => message.events || []).reverse().find((event) =>
          event.kind === "tool" && event.name === "write" && path.resolve(toolFilePath(event, session.cwd || "")) === path.resolve(revertedPath)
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
      assistant = { id: item.id || uid("assistant"), role: "assistant", content: "", reasoning: "", events: [], status: "done", createdAt: session.started_at || "" };
      messages.push(assistant);
      const content = sessionContent(item.content);
      if (content) assistant.content = content;
      if (item.reasoning) assistant.reasoning = item.reasoning;
      for (const call of item.tool_calls || []) {
        const name = call.function?.name || call.name || "tool";
        const event = { id: call.id || uid("tool"), kind: "tool", name, args: call.function?.arguments || call.arguments || "", result: "", status: "done" };
        assistant.events.push(event);
        if (call.id) calls.set(call.id, event);
      }
      continue;
    }
    if (item.role === "tool") {
      const event = calls.get(item.tool_call_id);
      if (event) {
        event.result = sessionContent(item.content);
        event.status = /exit_code:\s*[1-9]|timed out|error/i.test(event.result) ? "error" : "done";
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
  const writes = messages.flatMap((message) => (message.events || []).filter((event) => event.kind === "tool" && event.name === "write"));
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
  return { prompt: usage.PromptTokens || usage.prompt_tokens || 0, completion: usage.CompletionTokens || usage.completion_tokens || 0 };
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
  const configPath = expandHome(config.get("configPath", ""));
  return configPath ? ["-config", configPath] : [];
}

// resolveExecutable turns cortex.executablePath into something spawnable. A
// configured path that does not exist falls back to the usual install places
// and PATH instead of failing every start with ENOENT; warn says so.
function resolveExecutable(value, warn = () => {}) {
  let expanded = expandHome(value || "cortex");
  if (process.platform === "win32" && !path.extname(expanded)) expanded += ".exe";
  const hasDir = expanded.includes(path.sep) || expanded.includes("/");
  if (hasDir && fs.existsSync(expanded)) return expanded;
  const name = path.basename(expanded);
  const realHome = process.env.SNAP_REAL_HOME || os.homedir();
  const candidates = [path.join(realHome, ".local", "bin", name), path.join(realHome, "go", "bin", name)];
  const found = candidates.find(fs.existsSync) || onPath(name);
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
