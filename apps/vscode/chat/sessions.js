// The saved chats behind a view: which one is open, starting and switching,
// reading its history back, and undoing its last edit.
const crypto = require("crypto");
const fs = require("fs");
const path = require("path");

const { errorMessage } = require("../editor");
const { attachToolSteps } = require("../event-format");
const { editPath, readSessionHistory } = require("../session-history");

const MAIN_VIEW = "axon.chatView";
const sessionKey = (chatId) => `axon.sessionOverride.${chatId}`;

class Sessions {
  constructor(chat) {
    this.chat = chat;
    this.current = chat.context.workspaceState.get(sessionKey(chat.chatId), "");
  }

  get path() { return this.chat.meta.sessionPath || this.current; }

  remember(sessionPath = this.current) {
    return this.chat.context.workspaceState.update(sessionKey(this.chat.chatId), sessionPath || "");
  }

  // The second chat must not share the first one's session. With no path set,
  // axon derives one session file per working directory, so two chats would
  // write the same file and overwrite each other. Chat one keeps that default
  // so existing sessions are still found; every other chat pins a file of its
  // own, named after the view.
  pin() {
    if (!this.current && this.chat.chatId !== MAIN_VIEW) this.current = this.fileFor(this.chat.chatId.split(".").pop());
  }

  fileFor(suffix) {
    const folder = path.basename(this.chat.cwd()).replace(/[^a-zA-Z0-9._-]+/g, "-") || "axon";
    return path.join(this.chat.effectiveEnv("").AXON_DATA_DIR, "sessions", `${folder}-${suffix}.json`);
  }

  async startNew() {
    const { chat } = this;
    chat.requireIdle();
    // A chat nobody has written in is already a new chat.
    if (this.current && !chat.transcript.messages.length && !chat.bridgeState?.session?.turn) return this.show();
    const next = this.unused() || this.fileFor(crypto.randomBytes(6).toString("hex"));
    await chat.command("switch_session", { path: next });
    this.current = next;
    this.remember();
    this.show();
  }

  // A saved chat of this folder with no turns, not open in another chat view.
  unused() {
    const open = new Set(this.chat.host.openSessionPaths(this.chat));
    const here = path.resolve(this.chat.cwd());
    return (this.chat.meta.sessions || []).find((s) => s.path && s.turn === 0 && s.cwd && path.resolve(s.cwd) === here && !open.has(s.path))?.path;
  }

  async reset() {
    this.chat.requireIdle();
    await this.chat.command("reset");
    this.show();
  }

  // A chat switch starts the view clean: nothing measured, shown or opened in
  // the previous chat carries over. The bridge state is already per session;
  // this is what only the extension holds.
  show(messages = []) {
    const { chat } = this;
    chat.transcript.replace(messages);
    Object.assign(chat.meta, { notice: "", error: "", direction: null });
    if (chat.meta.usage) chat.meta.usage = { ...chat.meta.usage, lastPrompt: 0, lastCompletion: 0 };
    chat.hydrate();
    chat.post({ type: "sessionHistory", path: this.current, messages });
  }

  async select(sessionPath) {
    this.chat.requireIdle();
    if (!sessionPath) return;
    if (sessionPath === this.current) return this.loadHistory(sessionPath);
    // The chosen chat shows at once; the runtime catches up behind it.
    const previous = this.current;
    this.current = sessionPath;
    this.loadHistory(sessionPath);
    try {
      await this.chat.command("switch_session", { path: sessionPath });
    } catch (error) {
      this.current = previous;
      this.loadHistory(previous);
      throw error;
    }
    await this.remember(sessionPath);
  }

  async changeCwd(cwd) {
    this.chat.requireIdle();
    if (!cwd) throw new Error("A working directory is required.");
    await this.chat.command("change_cwd", { path: cwd });
  }

  loadHistory(explicitPath = "") {
    const { chat } = this;
    const sessionPath = explicitPath || this.path;
    if (!sessionPath || !fs.existsSync(sessionPath)) {
      chat.transcript.messages = [];
      chat.hydrate();
      return;
    }
    try {
      const history = readSessionHistory(sessionPath);
      attachToolSteps(history.messages, chat.ledger?.rows || []);
      chat.transcript.messages = history.messages;
      Object.assign(chat.meta, {
        sessionTitle: history.title,
        cwd: history.cwd || chat.meta.cwd,
        turn: history.turn,
        messageCount: history.messageCount,
        edits: history.edits,
        direction: history.direction || null,
        sessionPath
      });
      // One post paints the chat once; a hydrate first would paint it twice.
      chat.post({ type: "sessionHistory", path: sessionPath, messages: history.messages, meta: chat.meta, busy: chat.busy });
    } catch (error) {
      chat.output.appendLine(`Session load error: ${errorMessage(error)}`);
    }
  }

  async undo(expectedPath = "") {
    const { chat } = this;
    if (chat.busy) throw new Error("Stop the active Axon turn before undoing an edit.");
    const target = editPath(last(chat.meta.edits) || last(this.savedEdits()));
    if (expectedPath && (!target || path.resolve(expectedPath) !== path.resolve(target))) {
      throw new Error("That write is no longer the latest edit. Undo newer writes first.");
    }
    chat.meta.status = "Undoing edit";
    chat.meta.undoing = true;
    chat.hydrate();
    try {
      await chat.command("undo");
      await chat.command("get_state");
      this.loadHistory();
      chat.transcript.notice(target ? `Restored ${target} byte for byte.` : "Restored the last Axon edit byte for byte.");
    } finally {
      chat.meta.undoing = false;
      chat.meta.status = chat.busy ? "Working" : "Ready";
      chat.hydrate();
    }
  }

  // What a file held before this chat's last edit to it.
  contentBefore(filePath) {
    const edit = last(this.savedEdits().filter((item) => (item.Path || item.path) === filePath));
    return edit?.Before ?? edit?.before ?? "";
  }

  savedEdits() {
    try { return JSON.parse(fs.readFileSync(this.path, "utf8")).edits || []; } catch { return []; }
  }
}

const last = (list) => (Array.isArray(list) ? list[list.length - 1] : undefined);

module.exports = { MAIN_VIEW, Sessions };
