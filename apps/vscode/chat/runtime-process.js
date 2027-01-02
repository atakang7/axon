// One chat's line to its agent: axon window, a bridge to the daemon that runs
// the agent. It opens a session over ACP, and matching each command with its answer. It knows nothing about views.
const childProcess = require("child_process");

const { Words, promptBlocks } = require("./acp-words");

const START_TIMEOUT_MS = 30000;
const COMMAND_TIMEOUT_MS = 30000;
const CHANGES_SESSIONS = new Set(["switch_session", "reset", "undo", "change_cwd"]);

class RuntimeProcess {
  // on: { message, trace, failed, closed, log, output }
  constructor(on) {
    this.on = on;
    this.child = undefined;
    this.ready = false;
    this.startPromise = undefined;
    this.pending = new Map();
    this.sequence = 0;
    this.sessions = []; // the saved ones, as last heard
    this.stdoutCarry = "";
    this.stderrCarry = "";
  }

  get running() { return Boolean(this.child && this.ready); }

  // session is the file of the session to open, "" for the one of this folder.
  start(executable, args, options, session = "") {
    const child = childProcess.spawn(executable, args, { ...options, shell: false, windowsHide: true, stdio: ["pipe", "pipe", "pipe"] });
    this.child = child;
    this.words = new Words();
    this.session = "";
    this.cwd = options.cwd;
    this.startPromise = new Promise((resolve, reject) => {
      this.resolveStart = resolve;
      this.rejectStart = reject;
    });
    this.startTimer = setTimeout(() => {
      if (child !== this.child || this.ready) return;
      const error = new Error("Axon runtime did not become ready within 30 seconds.");
      this.on.log(error.message);
      this.failed(child, error);
      child.kill("SIGTERM");
    }, START_TIMEOUT_MS);

    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (chunk) => this.readStdout(child, chunk.toString()));
    child.stderr.on("data", (chunk) => this.readStderr(chunk.toString()));
    child.on("error", (error) => this.failed(child, error));
    child.on("close", (code) => this.closed(child, code));
    this.hello(session).catch((error) => {
      if (child !== this.child) return;
      this.failed(child, error);
      child.kill("SIGTERM");
    });
    return this.startPromise;
  }

  async hello(session) {
    const { agentCapabilities } = await this.call("initialize", { protocolVersion: 1, clientInfo: { name: "axon-vscode", version: "1" }, clientCapabilities: { _meta: { axon: {} } } });
    if (!agentCapabilities?._meta?.axon) throw new Error("This Axon is too old for the extension. Please update Axon.");
    const { state, warnings } = await this.open(session);
    clearTimeout(this.startTimer);
    this.ready = true;
    this.on.message({ type: "ready", state });
    for (const text of warnings || []) this.on.message({ type: "notice", text });
    this.resolveStart();
    this.refreshSessions();
  }

  async open(path) {
    const opened = await this.call("session/new", { cwd: this.cwd, mcpServers: [], _meta: { axon: { path } } });
    this.session = opened.sessionId;
    const { state = {}, busy, warnings } = opened._meta?.axon || {};
    return { state: this.withSessions({ ...state, busy: Boolean(busy) }), warnings };
  }

  // What the chat asks for. It hears the answer as a message first, so whoever
  // awaits the command sees the new state.
  async command(type, payload = {}) {
    try {
      const message = { type: "response", ok: true, ...(await this.ask(type, payload)) };
      this.on.message(message);
      if (CHANGES_SESSIONS.has(type)) this.refreshSessions();
      return message;
    } catch (error) {
      this.on.message({ type: "response", ok: false, error: error.message });
      throw error;
    }
  }

  async ask(type, payload) {
    const sessionId = this.session;
    if (type === "cancel") return void this.send({ method: "session/cancel", params: { sessionId } });
    if (type === "step") return this.step(sessionId, payload);
    if (type === "switch_session") {
      const { state } = await this.open(payload.path);
      if (this.session !== sessionId) await this.call("session/close", { sessionId });
      return { state };
    }
    const { data, state } = await this.call(`_axon/${type}`, { sessionId, ...payload });
    return { data, ...(state ? { state: this.withSessions(state) } : {}) };
  }

  // A prompt is answered when the turn is over; the chat waits only until it
  // has begun.
  step(sessionId, payload) {
    return new Promise((resolve, reject) => {
      this.began = resolve;
      this.call("session/prompt", { sessionId, prompt: promptBlocks(payload) }, 0).then(() => resolve(), reject);
    });
  }

  withSessions(state) {
    if (state.trace) this.on.trace(state.trace);
    const open = this.openPath = state.session?.path;
    return { ...state, session_items: this.sessions.map((item) => ({ ...item, current: item.path === open })) };
  }

  async refreshSessions() {
    try {
      const { sessions = [] } = await this.call("session/list", {});
      this.sessions = sessions.map(({ sessionId, cwd, title, updatedAt, _meta }) => ({ id: sessionId, cwd, title, updated_at: updatedAt, ..._meta?.axon }));
      this.on.message({ type: "sessions", items: this.withSessions({ session: { path: this.openPath } }).session_items });
    } catch (error) {
      if (this.child) this.on.log(`Sessions could not be listed: ${error.message}`);
    }
  }

  call(method, params, timeout = COMMAND_TIMEOUT_MS) {
    const id = ++this.sequence;
    return new Promise((resolve, reject) => {
      const timer = timeout && setTimeout(() => {
        if (this.pending.delete(id)) reject(new Error(`Axon did not acknowledge ${method} within 30 seconds.`));
      }, timeout);
      this.pending.set(id, { resolve, reject, timer });
      this.send({ id, method, params }, (error) => {
        if (!this.pending.delete(id)) return;
        clearTimeout(timer);
        reject(error);
      });
    });
  }

  send(message, failed = () => undefined) {
    this.child?.stdin?.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`, (error) => { if (error) failed(error); });
  }

  // Lets the runtime finish on its own.
  end() {
    this.send({ method: "session/cancel", params: { sessionId: this.session } });
    this.child?.stdin?.end();
  }

  // Ends the process now. Its later exit is not reported: it is no longer ours.
  kill() {
    clearTimeout(this.startTimer);
    this.child?.kill("SIGTERM");
    this.child = undefined;
    this.ready = false;
    this.stdoutCarry = "";
    this.stderrCarry = "";
  }

  rejectPending(error) {
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.pending.clear();
  }

  readStdout(child, text) {
    if (child !== this.child) return;
    this.stdoutCarry += text;
    const lines = this.stdoutCarry.split(/\r?\n/);
    this.stdoutCarry = lines.pop() || "";
    for (const line of lines) {
      if (!line.trim()) continue;
      try {
        this.receive(JSON.parse(line));
      } catch (error) {
        this.on.log(`Protocol parse error: ${error instanceof Error ? error.message : error}`);
      }
    }
  }

  readStderr(text) {
    this.on.output(text);
    this.stderrCarry += text;
    const lines = this.stderrCarry.split(/\r?\n/);
    this.stderrCarry = lines.pop() || "";
    for (const line of lines) {
      const match = line.trim().match(/^axon:\s*trace:\s*(.+)$/);
      if (match) this.on.trace(match[1].trim());
    }
  }

  receive({ id, method, params = {}, result, error }) {
    if (!method) return this.settle(id, result, error);
    if (id !== undefined) return this.send({ id, error: { code: -32601, message: `${method} is not supported` } });
    if (params.sessionId !== this.session) return;
    if (method === "_axon/state") return this.stateChanged(params);
    const message = method === "session/update" ? this.words.update(params.update) : this.words.event(params.event);
    if (message) this.on.message(message);
  }

  stateChanged({ busy, state, interrupted = false, error }) {
    if (busy) return this.began?.();
    if (state) state = this.withSessions({ ...state, busy: false });
    if (busy === undefined) return this.on.message({ type: "response", ok: true, state });
    this.on.message({ type: "turn_complete", ok: !error && !interrupted, interrupted, error, state });
    this.refreshSessions();
  }

  settle(id, result, error) {
    const pending = this.pending.get(id);
    if (!pending) return;
    this.pending.delete(id);
    clearTimeout(pending.timer);
    if (error) pending.reject(new Error(error.message || "Axon command failed."));
    else pending.resolve(result || {});
  }

  failed(child, error) {
    if (child !== this.child) return;
    clearTimeout(this.startTimer);
    this.rejectStart?.(error);
    this.rejectPending(error);
    this.on.failed(error);
  }

  closed(child, code) {
    if (child !== this.child) return;
    this.child = undefined;
    this.ready = false;
    this.startPromise = undefined;
    clearTimeout(this.startTimer);
    const crashed = Boolean(code && code !== 0);
    const error = new Error(crashed ? `Axon runtime exited with code ${code}.` : "Axon runtime closed.");
    this.rejectStart?.(error);
    this.rejectPending(error);
    this.on.closed(error, crashed);
  }
}

module.exports = { RuntimeProcess };
