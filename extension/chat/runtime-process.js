// The axon process behind one chat: starting it, reading its JSON lines, and
// matching each command with its answer. It knows nothing about messages or views.
const childProcess = require("child_process");

const START_TIMEOUT_MS = 30000;
const COMMAND_TIMEOUT_MS = 30000;

class RuntimeProcess {
  // on: { message, trace, failed, closed, log, output }
  constructor(on) {
    this.on = on;
    this.child = undefined;
    this.ready = false;
    this.startPromise = undefined;
    this.pending = new Map();
    this.sequence = 0;
    this.stdoutCarry = "";
    this.stderrCarry = "";
  }

  get running() { return Boolean(this.child && this.ready); }

  start(executable, args, options) {
    const child = childProcess.spawn(executable, args, { ...options, shell: false, windowsHide: true, stdio: ["pipe", "pipe", "pipe"] });
    this.child = child;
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
    return this.startPromise;
  }

  command(type, payload = {}) {
    const id = `cmd-${++this.sequence}`;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (!this.pending.delete(id)) return;
        reject(new Error(`Axon did not acknowledge ${type} within 30 seconds.`));
      }, COMMAND_TIMEOUT_MS);
      this.pending.set(id, { resolve, reject, timer });
      this.child.stdin.write(`${JSON.stringify({ id, type, ...payload })}\n`, (error) => {
        if (!error) return;
        this.pending.delete(id);
        clearTimeout(timer);
        reject(error);
      });
    });
  }

  // Lets the runtime finish on its own.
  end() { this.child?.stdin.end(); }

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

  // The chat applies a message first, so whoever awaits the answer sees its state.
  receive(message) {
    if (message.type === "ready") {
      clearTimeout(this.startTimer);
      this.ready = true;
    }
    this.on.message(message);
    if (message.type === "ready") this.resolveStart?.();
    if (message.type === "response") this.settle(message);
  }

  settle(message) {
    const pending = this.pending.get(message.id);
    if (!pending) return;
    this.pending.delete(message.id);
    clearTimeout(pending.timer);
    if (message.ok) pending.resolve(message);
    else pending.reject(new Error(message.error || "Axon command failed."));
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
