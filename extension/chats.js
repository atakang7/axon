// The chats open in this window: two in the sidebar, and one more in a panel of
// its own each time every open chat is busy.
const vscode = require("vscode");

const { Chat } = require("./chat/chat");
const { MAIN_VIEW } = require("./chat/sessions");
const { connectView } = require("./chat/view-messages");
const { webviewHtml } = require("./webview-html");

const CHAT_VIEWS = [MAIN_VIEW, "axon.secondaryChatView"];
// Each chat is a real runtime process. The cap is only so a runaway loop
// cannot exhaust memory; it is far above any normal use.
const MAX_CHATS = 8;

class Chats {
  constructor(context, output) {
    this.context = context;
    this.output = output;
    this.open = new Map();
    this.active = undefined; // the chat last looked at: commands act on it
    this.updater = undefined;
    this.panels = 0;
  }

  get all() { return [...this.open.values()]; }

  dispose() {
    for (const chat of this.all) chat.dispose();
    this.open.clear();
    this.active = undefined;
  }

  // What a chat needs to know about the others.
  openSessionPaths(chat) { return this.all.filter((other) => other !== chat).map((other) => other.sessionPath); }
  updateState() { return this.updater?.state; }

  add(id, provider) {
    const chat = new Chat(this.context, this.output, id, this);
    chat.provider = provider;
    this.open.set(id, chat);
    return chat;
  }

  registerSidebar() {
    return CHAT_VIEWS.map((id) => {
      const view = new SidebarView(this);
      const chat = view.chat = this.add(id, view);
      this.active = this.active || chat;
      return vscode.window.registerWebviewViewProvider(id, view, { webviewOptions: { retainContextWhenHidden: true } });
    });
  }

  // A new chat never interrupts a running turn: it opens in a chat that is
  // idle, which is cheaper than a new process, and only when every open chat
  // is mid-turn in a panel of its own.
  async openNew() {
    const idle = idleChatFor(this.active, this.all);
    if (!idle) return this.openPanel();
    await this.focus(idle);
    await idle.initialize();
    await idle.sessions.startNew();
  }

  openPanel() {
    if (this.open.size >= MAX_CHATS) {
      vscode.window.showErrorMessage(`Axon is running ${MAX_CHATS} chats. Close one to start another.`);
      return;
    }
    const id = `${MAIN_VIEW}.${++this.panels}`;
    const panel = vscode.window.createWebviewPanel(id, "Axon", vscode.ViewColumn.Active, { enableScripts: true, retainContextWhenHidden: true });
    const chat = this.add(id, { post: (message) => panel.webview.postMessage(message), reveal: () => panel.reveal(panel.viewColumn) });
    this.active = chat;
    this.show(chat, panel.webview);
    panel.onDidDispose(() => {
      this.open.delete(id);
      chat.dispose();
      if (this.active === chat) this.active = this.all[0];
    });
  }

  show(chat, webview) {
    webview.html = webviewHtml(webview);
    connectView(chat, this, webview);
    chat.initialize().catch((error) => {
      this.output.appendLine(`Chat failed to start: ${error?.stack || error}`);
      chat.hydrate();
    });
  }

  async focus(chat) {
    if (chat === this.active) return;
    try {
      if (chat.provider.reveal) chat.provider.reveal();
      else await vscode.commands.executeCommand(`${chat.chatId}.focus`);
    } catch { /* the view may be gone; the switch still stands */ }
    this.active = chat;
  }
}

// A chat in the sidebar. VS Code may show the same view more than once.
class SidebarView {
  constructor(chats) {
    this.chats = chats;
    this.views = new Set();
  }

  resolveWebviewView(view) {
    const activate = () => { this.chats.active = this.chat; };
    this.views.add(view);
    view.onDidDispose(() => this.views.delete(view));
    activate();
    view.onDidChangeVisibility?.(() => { if (view.visible) activate(); });
    view.webview.options = { enableScripts: true };
    this.chats.show(this.chat, view.webview);
  }

  post(message) {
    for (const view of this.views) view.webview.postMessage(message);
  }
}

function idleChatFor(active, all) {
  return all.find((chat) => chat !== active && !chat.busy) || all.find((chat) => !chat.busy);
}

module.exports = { Chats, idleChatFor };
