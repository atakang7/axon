// The extension's entry: what VS Code turns on, and the commands it can run.
const vscode = require("vscode");

const { resolveExecutable } = require("./axon-cli");
const { openConfig } = require("./chat/slash-commands");
const { Chats } = require("./chats");
const feedback = require("./feedback");
const { openTimemap } = require("./timemap");
const { Updater } = require("./updater");

const UPDATE_CHECK_MS = 60 * 1000;

let chats;

function activate(context) {
  const output = vscode.window.createOutputChannel("Axon");
  chats = new Chats(context, output);
  context.subscriptions.push(output, chats, ...chats.registerSidebar());
  startUpdater(context, output);
  feedback.plug(vscode, context);

  // A command acts on the chat that is showing, so it never surprises the other one.
  const onActive = (action) => () => chats.active && action(chats.active);
  const commands = {
    focusChat: () => vscode.commands.executeCommand("axon.secondaryChatView.focus"),
    newChat: () => chats.openNew(),
    openTimemap: () => openTimemap(vscode, output),
    ask: onActive(askFromInput),
    cancel: onActive((chat) => chat.cancel()),
    undo: onActive((chat) => chat.sessions.undo()),
    openTrace: onActive((chat) => chat.openTrace()),
    openSession: onActive((chat) => chat.openSession()),
    openConfig: onActive(openConfig),
    openTerminal: onActive((chat) => chat.openTerminal())
  };
  for (const [name, run] of Object.entries(commands)) context.subscriptions.push(vscode.commands.registerCommand(`axon.${name}`, run));
}

function deactivate() {
  chats?.dispose();
}

async function askFromInput(chat) {
  const prompt = await vscode.window.showInputBox({ title: "Ask Axon", prompt: "Message", ignoreFocusOut: true });
  if (prompt) await chat.ask(prompt);
}

// The UI asks before it changes axon: it starts the runtime with axon's own
// update off, checks for releases itself, and installs only what is picked.
function startUpdater(context, output) {
  const updater = chats.updater = new Updater({
    executable: () => resolveExecutable(vscode.workspace.getConfiguration("axon").get("executablePath", "axon"), (message) => output.appendLine(message)),
    extensionVersion: String(context.extension.packageJSON.version || "0.0.0"),
    memory: context.globalState,
    storageDir: context.globalStorageUri.fsPath,
    installExtension: (file) => vscode.commands.executeCommand("workbench.extensions.installExtension", vscode.Uri.file(file)),
    onChange: () => { for (const chat of chats.all) { chat.meta.update = updater.state; chat.postMeta(); } },
    onInstalled: () => { for (const chat of chats.all) chat.restartWhenIdle(); }
  });
  if (process.env.AXON_NO_AUTO_UPDATE === "1" || context.extensionMode !== vscode.ExtensionMode.Production) return;
  updater.check();
  const timer = setInterval(() => updater.poll(), UPDATE_CHECK_MS);
  context.subscriptions.push({ dispose: () => clearInterval(timer) });
}

module.exports = { activate, deactivate };
