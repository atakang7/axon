// What the chat page can ask for, one handler per message type.
const fs = require("fs");
const os = require("os");
const vscode = require("vscode");

const { errorMessage, openAttachment, openFile, revealFile } = require("../editor");
const { readToolImage } = require("../tool-files");
const { openConfig, runSlashCommand } = require("./slash-commands");

// Each handler gets the message and { chat, chats, webview }.
const handlers = {
  ready: (_, { chat }) => chat.hydrate(),
  webviewError: (m, { chat }) => chat.output.appendLine(`Webview error: ${m.message}`),
  reloadWindow: () => void vscode.commands.executeCommand("workbench.action.reloadWindow"),
  copyToClipboard: copy,

  // The turn
  ask: (m, { chat }) => chat.ask(m.prompt, { images: m.images, files: m.files }),
  command: (m, { chat }) => runSlashCommand(chat, m.command),
  cancel: (_, { chat }) => chat.cancel(),
  loadContext: (_, { chat }) => chat.loadContext(),
  dictationStart: (_, { chat }) => chat.dictation.start(),
  dictationStop: (_, { chat }) => chat.dictation.stop(),
  dictationAbort: (_, { chat }) => chat.dictation.abort(),
  dictationChunk: (m, { chat }) => chat.dictation.forward(m.data || ""),

  // Sessions
  newChat: (_, { chats }) => chats.openNew(),
  resetSession: (_, { chat }) => chat.sessions.reset(),
  selectSession: (m, { chat }) => chat.sessions.select(m.path),
  changeCwd: (m, { chat }) => chat.sessions.changeCwd(m.path),
  undo: (m, { chat }) => chat.sessions.undo(m.path || ""),

  // Models and settings
  modelsSearch: (m, { chat }) => chat.models.search(m.query, m.filter, m.provider),
  toggleFavorite: (m, { chat }) => chat.models.toggleFavorite(m.model, m.on),
  loadEndpoints: (m, { chat }) => chat.models.loadEndpoints(m.model, m.provider),
  selectRoute: (m, { chat }) => chat.models.selectRoute(m.route),
  selectModel: (m, { chat }) => chat.settings.selectModel(m.provider, m.model),
  selectPruner: (m, { chat }) => chat.settings.selectPruner(m.provider, m.model),
  selectExplorer: (m, { chat }) => chat.settings.selectExplorer(m.provider, m.model),
  setReasoningEffort: (m, { chat }) => chat.settings.setReasoningEffort(m.effort),
  setModelOpts: (m, { chat }) => chat.settings.setModelOpts(m),
  setPruneMode: (m, { chat }) => chat.settings.setPruneMode(m.mode),
  setContextLimit: (m, { chat }) => chat.settings.setContextLimit(m.tokens),
  setBrowser: (m, { chat }) => chat.settings.setBrowser(m.on),
  setMentor: (m, { chat }) => chat.settings.setMentor(m),
  toggleAgile: (_, { chat }) => chat.settings.toggleAgile(),

  // Files
  pickAttachments: (_, { chat }) => chat.attachments.pick(),
  stageAttachment: (m, { chat }) => chat.attachments.stage(m),
  loadImage,
  openAttachment: (m) => openAttachment(m.path),
  openFile: (m) => openFile(m.path),
  revealFile: (m) => revealFile(m.path),
  openDiff: (m, { chat }) => chat.openDiff(m.path),
  openToolPath: (m, { chat }) => chat.openToolPath(m.tool || {}),
  openTrace: (_, { chat }) => chat.openTrace(),
  openEventLog: (_, { chat }) => chat.openEventLog(),
  openSession: (_, { chat }) => chat.openSession(),
  openConfig: (_, { chat }) => openConfig(chat),
  openTerminal: (_, { chat }) => chat.openTerminal(),

  // This machine
  openMentorLogin: (_, { chat }) => chat.chrome.openMentorLogin(),
  setupChromeExtension: (_, { chat }) => chat.chrome.setUp(),
  envInstall: (_, { chat }) => chat.envOffer.answer(true),
  envDecline: (_, { chat }) => chat.envOffer.answer(false),
  stopRuntime: (_, { chat }) => chat.stop(),
  restart: (_, { chat }) => chat.restart(),
  checkReleases: (_, { chats }) => void chats.updater?.check(),
  installRelease: (m, { chats }) => void chats.updater?.install(String(m.tag || "")),
  skipRelease: (_, { chats }) => void chats.updater?.skip()
};

function loadImage({ path, key }, { chat, webview }) {
  const preview = readToolImage(path);
  if (!preview) chat.output.appendLine(`Picture not readable on ${os.hostname()}: ${path} (${fs.existsSync(path) ? fs.statSync(path).size + " bytes" : "missing"})`);
  webview.postMessage({ type: "image", key, preview });
}

async function copy({ id, text }, { webview }) {
  try {
    await vscode.env.clipboard.writeText(String(text ?? ""));
    webview.postMessage({ type: "copyResult", id, ok: true });
  } catch (error) {
    webview.postMessage({ type: "copyResult", id, ok: false, error: errorMessage(error) });
  }
}

// The chat is bound in, so a message always reaches the chat it came from and
// never the other one.
function connectView(chat, chats, webview) {
  webview.onDidReceiveMessage(async (message) => {
    if (!Object.hasOwn(handlers, message.type)) return;
    try {
      await handlers[message.type](message, { chat, chats, webview });
    } catch (error) {
      chat.output.appendLine(`${message.type} failed: ${error?.stack || errorMessage(error)}`);
      vscode.window.showErrorMessage(errorMessage(error));
      // A failed switch or new chat must still leave a painted chat behind.
      if (message.type !== "ready") try { chat.hydrate(); } catch { /* already reported */ }
    }
  });
}

module.exports = { connectView, handlers };
