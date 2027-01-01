// One chat: its state, its turn and its runtime. Each chat owns an axon process,
// a session file and an event journal, so two chats run at the same time without
// sharing a turn, a model or a session.
//
// The parts below get the chat and use its meta, busy, post, postMeta, hydrate
// and command; none of them reaches into another part's state.
const childProcess = require("child_process");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { configArgs, expandHome, resolveExecutable, shellQuote } = require("../axon-cli");
const { syncMentorBridgeScript } = require("../browser-bridge");
const { claudeToken } = require("../claude-token");
const { Dictation } = require("../dictation");
const { errorMessage, openDiff, openPath } = require("../editor");
const { EventLedger } = require("../event-ledger");
const { buildMessageAttachments, parseArgs } = require("../session-history");
const { Attachments } = require("./attachments");
const { Chrome } = require("./chrome");
const { Downloads } = require("./downloads");
const { EnvOffer } = require("./env-offer");
const { Models } = require("./models");
const { applyRuntimeEvent } = require("./runtime-events");
const { RuntimeProcess } = require("./runtime-process");
const { metaFromState } = require("./runtime-state");
const { MAIN_VIEW, Sessions } = require("./sessions");
const { Settings } = require("./settings");
const { runSlashCommand } = require("./slash-commands");
const { Transcript } = require("./transcript");

const traceKey = (id) => `axon.lastTracePath.${id}`;
const settings = () => vscode.workspace.getConfiguration("axon");
const realHome = () => process.env.SNAP_REAL_HOME || os.homedir();

// What a chat asks of the window it lives in.
const ALONE = { openSessionPaths: () => [], updateState: () => undefined };

class Chat {
  constructor(context, output, chatId = MAIN_VIEW, host = ALONE) {
    this.context = context;
    this.output = output;
    this.chatId = chatId;
    this.host = host;
    this.provider = undefined; // the view that shows this chat
    this.started = false;
    this.busy = false;
    this.bridgeState = {};
    this.tracePath = context.workspaceState.get(traceKey(chatId), "");
    this.ledger = undefined;
    this.ledgerKey = "";

    this.runtime = new RuntimeProcess({
      message: (message) => this.receive(message),
      trace: (tracePath) => this.setTrace(tracePath),
      failed: (error) => this.runtimeLost(error, "Unavailable", error.message),
      closed: (error, crashed) => this.runtimeLost(error, crashed ? "Unavailable" : "Stopped", this.busy || crashed ? error.message : ""),
      log: (line) => output.appendLine(line),
      output: (text) => output.append(text)
    });
    this.dictation = new Dictation({
      config: settings,
      post: (message) => this.post(message),
      log: (line) => output.appendLine(line),
      showError: (message) => vscode.window.showErrorMessage(message)
    });
    this.sessions = new Sessions(this);
    this.transcript = new Transcript(this);
    this.downloads = new Downloads(this);
    this.models = new Models(this);
    this.settings = new Settings(this);
    this.attachments = new Attachments(this);
    this.chrome = new Chrome(this);
    this.envOffer = new EnvOffer(this);
    this.meta = {
      status: "Starting",
      cwd: this.cwd(),
      sessionPath: this.sessionPath,
      tracePath: this.tracePath,
      sessions: [],
      providers: {},
      edits: [],
      usage: { prompt: 0, completion: 0 },
      update: host.updateState()
    };
  }

  dispose() {
    clearInterval(this.restartTimer);
    clearTimeout(this.eventTimer);
    clearTimeout(this.turnTimer);
    this.downloads.stop();
    this.chrome.stopPolling();
    this.ledger?.close();
    this.runtime.rejectPending(new Error("Axon runtime closed."));
    this.runtime.kill();
  }

  get sessionPath() { return this.sessions.current; }

  // ---- The view ----

  post(message) { this.provider?.post(message); }
  postMeta() { this.post({ type: "meta", meta: this.meta, busy: this.busy }); }
  hydrate() { this.post({ type: "hydrate", state: this.serialize() }); }

  serialize() {
    return { messages: this.transcript.messages, busy: this.busy, meta: this.meta, events: this.ledger?.rows || [] };
  }

  // ---- The runtime ----

  // A chat starts its runtime the first time it is shown, so two chats can be
  // open without paying for two processes until both are actually used.
  async initialize() {
    if (this.started) return;
    this.started = true;
    this.sessions.pin();
    await this.startOrExplain();
  }

  async startOrExplain() {
    try {
      await this.restart();
    } catch (error) {
      this.meta.status = "Unavailable";
      this.meta.error = errorMessage(error);
      this.hydrate();
    }
  }

  // A new axon was installed. A chat that is answering finishes on the old one.
  restartWhenIdle() {
    clearInterval(this.restartTimer);
    if (!this.started) return;
    const restart = () => {
      if (this.busy) return false;
      clearInterval(this.restartTimer);
      this.startOrExplain();
      return true;
    };
    if (!restart()) this.restartTimer = setInterval(restart, 1000);
  }

  // Starts the runtime on the current session, replacing one that is running.
  async restart() {
    this.runtime.kill();
    this.meta.status = "Starting";
    this.hydrate();
    syncMentorBridgeScript();
    this.chrome.startPolling();
    const config = settings();
    const executable = this.executable();
    this.envOffer.check(executable);
    this.readVersion(executable);
    const args = ["window", ...configArgs(config), ...config.get("extraArgs", [])];
    // Which session it opens is said when it is opened, so that the chat can
    // switch to another one later.
    const { AXON_SESSION_PATH: session = "", ...env } = this.effectiveEnv();
    return this.runtime.start(executable, args, { cwd: this.cwd(), env }, session);
  }

  executable() {
    return resolveExecutable(settings().get("executablePath", "axon"), (message) => this.output.appendLine(message));
  }

  readVersion(executable) {
    try {
      childProcess.execFile(executable, ["--version"], { windowsHide: true, timeout: 5000 }, (error, out) => {
        const version = !error && /\bv\d+\.\d+\.\d+\S*/.exec(String(out))?.[0];
        if (!version || this.meta.axonVersion === version) return;
        this.meta.axonVersion = version;
        this.hydrate();
      });
    } catch { /* the version label is optional */ }
  }

  async command(type, payload = {}) {
    if (!this.runtime.running) await (this.runtime.startPromise || this.restart());
    return this.runtime.command(type, payload);
  }

  stop() {
    this.runtime.end();
    this.meta.status = "Stopped";
    this.hydrate();
  }

  cwd() {
    return vscode.workspace.workspaceFolders?.[0]?.uri.fsPath || process.cwd();
  }

  effectiveEnv(sessionPath = this.sessionPath) {
    const config = settings();
    const home = realHome();
    const env = {
      ...process.env,
      HOME: home,
      AXON_DATA_DIR: expandHome(config.get("axonDataDir", ""), home) || path.join(home, ".local", "share", "agent"),
      AXON_NO_AUTO_UPDATE: "1"
    };
    // A Claude credential already on this machine for this user, so the runtime
    // does not fall back to a fresh interactive login.
    const token = claudeToken();
    if (token) env.ANTHROPIC_API_KEY = token;
    const session = sessionPath || expandHome(config.get("sessionPath", ""), home);
    if (session) env.AXON_SESSION_PATH = session;
    else delete env.AXON_SESSION_PATH;
    return env;
  }

  receive(message) {
    switch (message.type) {
      case "ready": return this.runtimeReady(message.state);
      case "event":
        this.recordEvent(message.event || {});
        return applyRuntimeEvent(this, message.event || {});
      case "response":
        if (!message.ok) this.recordEvent({ kind: "command_error", error: message.error || "Axon command failed" });
        if (message.state) this.applyState(message.state);
        return;
      case "turn_complete": return this.turnComplete(message);
      case "asked": return this.askedElsewhere(message.text);
      case "sessions":
        this.applyState({ ...this.bridgeState, session_items: message.items, busy: this.busy });
        return;
      case "notice":
        this.meta.notice = message.text || "";
        this.hydrate();
    }
  }

  runtimeReady(state) {
    this.meta.error = "";
    this.applyState(state);
    this.recordEvent({ kind: "runtime_ready", text: "Runtime connected", model: this.meta.model });
    this.sessions.loadHistory();
  }

  applyState(state = {}) {
    this.bridgeState = state;
    this.busy = Boolean(state.busy);
    this.sessions.current = state.session?.path || this.sessionPath;
    this.meta = { ...this.meta, ...metaFromState(state, this) };
    this.sessions.remember();
    this.ensureLedger();
    this.hydrate();
  }

  setTrace(tracePath) {
    this.tracePath = tracePath;
    this.meta.tracePath = tracePath;
    this.context.workspaceState.update(traceKey(this.chatId), tracePath);
    this.hydrate();
  }

  runtimeLost(error, status, shown) {
    this.recordEvent({ kind: "runtime_error", error: error.message });
    clearTimeout(this.turnTimer);
    if (this.transcript.active) Object.assign(this.transcript.active, { status: "failed", notice: error.message });
    this.transcript.activeId = "";
    this.busy = false;
    this.output.appendLine(error.message);
    this.meta.status = status;
    this.meta.error = shown;
    this.hydrate();
  }

  // ---- The event journal ----

  ensureLedger(sessionPath = this.sessionPath) {
    const key = sessionPath || this.cwd();
    if (this.ledgerKey === key) return;
    this.ledger?.close();
    this.ledgerKey = key;
    this.ledger = new EventLedger(path.join(this.effectiveEnv().AXON_DATA_DIR, "events"), key);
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

  // ---- The turn ----

  requireIdle() {
    if (this.busy) throw new Error("Stop the active turn before changing sessions or settings.");
  }

  async ask(text, attached = {}) {
    const prompt = String(text || "").trim();
    const images = (attached.images || []).filter(Boolean);
    const files = (attached.files || []).filter(Boolean);
    const bare = !images.length && !files.length;
    if ((!prompt && bare) || this.busy) return;
    if (bare && prompt.startsWith("/") && !prompt.startsWith("//")) return await runSlashCommand(this, prompt);
    if (images.length && !this.meta.vision) {
      throw new Error(`Model ${this.meta.model || "selected"} does not support image input. Switch to a Vision model or attach as a file path.`);
    }

    const { user, assistant } = this.transcript.startTurn(prompt, buildMessageAttachments(images, files));
    this.downloads.watch();
    this.busy = true;
    this.meta.status = "Thinking";
    this.meta.error = "";
    this.post({ type: "message", message: user });
    this.post({ type: "message", message: assistant });
    this.postMeta();
    this.limitTurn(assistant);
    try {
      await this.command("step", { text: prompt, ...(images.length ? { images } : {}), ...(files.length ? { files } : {}) });
    } catch (error) {
      clearTimeout(this.turnTimer);
      Object.assign(assistant, { status: "failed", notice: errorMessage(error) });
      this.busy = false;
      this.meta.status = "Failed";
      this.output.appendLine(`Turn failed: ${errorMessage(error)}`);
      this.transcript.changed(assistant);
      this.postMeta();
    }
  }

  // Another window of this session, or Axon Voice, asked something.
  askedElsewhere(text) {
    this.transcript.startTurn(text, []);
    this.busy = true;
    this.meta.status = "Thinking";
    this.meta.error = "";
    this.hydrate();
  }

  limitTurn(assistant) {
    const seconds = settings().get("timeoutSeconds", 1800);
    const showTimeout = () => {
      this.busy = false;
      this.meta.status = "Timed out";
      this.hydrate();
    };
    clearTimeout(this.turnTimer);
    this.turnTimer = setTimeout(() => {
      if (!this.busy || this.transcript.activeId !== assistant.id) return;
      Object.assign(assistant, { status: "failed", notice: `Timed out after ${seconds} seconds.` });
      this.transcript.activeId = "";
      this.output.appendLine(assistant.notice);
      showTimeout();
      this.command("cancel")
        .catch((error) => this.output.appendLine(`Cancel failed: ${errorMessage(error)}`))
        .finally(showTimeout);
    }, seconds * 1000);
  }

  turnComplete({ ok, interrupted, error = "", state }) {
    this.recordEvent({ kind: interrupted ? "turn_cancelled" : ok ? "turn_complete" : "turn_failed", error });
    clearTimeout(this.turnTimer);
    if (state) this.applyState(state);
    const { transcript } = this;
    // An unfinished background review is cancelled with the turn.
    if (transcript.pruneId) transcript.finishPrune("skipped", "Turn ended before the checkpoint finished; nothing removed");
    const assistant = transcript.output();
    transcript.showAnswerFiles(assistant);
    this.downloads.scan();
    this.downloads.finish();
    if (assistant) {
      assistant.status = ok || interrupted ? "done" : "failed";
      if (interrupted) assistant.notice = "Stopped";
      if (error) assistant.notice = error;
    }
    transcript.activeId = "";
    this.busy = false;
    this.meta.status = error ? "Failed" : "Ready";
    this.meta.error = error;
    this.output.appendLine(error ? `Turn failed: ${error}` : "Turn complete.");
    this.sessions.loadHistory();
    this.hydrate();
  }

  async cancel() {
    this.meta.status = "Stopping";
    this.hydrate();
    try { await this.command("cancel"); } catch (error) { vscode.window.showErrorMessage(errorMessage(error)); }
  }

  // The next request as the model will see it. The runtime answers commands
  // only between turns, so during one the view says so and asks again after.
  async loadContext() {
    const data = this.busy ? null : (await this.command("context")).data || null;
    this.post({ type: "contextResults", data, busy: this.busy });
  }

  // ---- Opening what belongs to this chat ----

  openTrace() { return openPath(this.tracePath, "No Axon trace is available yet."); }
  openSession() { return openPath(this.sessions.path, "No Axon session is selected."); }
  openDiff(filePath) { return openDiff(filePath, this.sessions.contentBefore(filePath)); }

  openEventLog() {
    this.ensureLedger();
    return openPath(this.ledger.path, "The event journal is not available yet.");
  }

  async openToolPath(tool) {
    const args = parseArgs(tool.args);
    const file = args.path || args.file;
    if (file) await openPath(path.resolve(this.meta.cwd || this.cwd(), file), `File not found: ${file}`);
  }

  openTerminal() {
    const windows = process.platform === "win32";
    const terminal = vscode.window.createTerminal({ name: "Axon", ...(windows ? { shellPath: "powershell.exe" } : {}), cwd: this.meta.cwd || this.cwd(), env: this.effectiveEnv() });
    terminal.show();
    terminal.sendText((windows ? "& " : "") + shellQuote(this.executable()));
  }
}

module.exports = { Chat };
