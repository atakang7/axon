// The commands a user can type in the message box.
const fs = require("fs");
const os = require("os");
const path = require("path");
const vscode = require("vscode");

const { expandHome } = require("../axon-cli");
const { errorMessage, openPath } = require("../editor");
const { openTimemap } = require("../timemap");

const MENTOR_SITES = ["chatgpt", "claude", "gemini"];

const showSettings = (section) => (chat) => chat.post({ type: "showControls", section });

const commands = {
  "/new": (chat) => chat.sessions.startNew(),
  "/undo": (chat) => chat.sessions.undo(),
  "/cd": (chat, args) => chat.sessions.changeCwd(args.join(" ")),
  "/pwd": (chat) => chat.transcript.notice(chat.meta.cwd || chat.cwd()),
  "/session": showSettings("session"),
  "/model": showSettings("model"),
  "/pruner": showSettings("context"),
  "/explorer": showSettings("context"),
  "/help": showSettings("help"),
  "/switch": (chat) => chat.post({ type: "showChats" }),
  "/trace": (chat) => chat.openTrace(),
  "/timemap": (chat) => openTimemap(vscode, chat.output),
  "/config": (chat) => openConfig(chat),
  "/tui": (chat) => chat.openTerminal(),
  "/browser": (chat) => chat.chrome.setUp(),
  "/agile": (chat) => chat.settings.toggleAgile(),
  "/maximizer": (chat) => chat.settings.setMentor({ on: true, maximizer: !chat.meta.maximizer }),
  "/mentor": mentor,
  "/quit": (chat) => chat.stop()
};

const aliases = { "/chrome": "/browser", "/q": "/quit", "/exit": "/quit", "/h": "/help", "/?": "/help" };

function mentor(chat, [choice = ""]) {
  const site = choice.toLowerCase();
  if (site === "login") return chat.chrome.openMentorLogin();
  if (MENTOR_SITES.includes(site)) return chat.settings.setMentor({ on: true, provider: site });
  return chat.settings.setMentor({ on: !chat.meta.mentor });
}

async function openConfig(chat) {
  const configured = expandHome(vscode.workspace.getConfiguration("axon").get("configPath", ""));
  const configDir = path.join(process.env.SNAP_REAL_HOME || os.homedir(), ".config", "axon");
  const usual = [
    path.join(chat.cwd(), "axon.yaml"),
    process.env.AXON_SETTINGS || process.env.AXON_CONFIG || path.join(configDir, "settings.yaml"),
    path.join(configDir, "axon.yaml")
  ];
  await openPath(configured || usual.find((file) => fs.existsSync(file)), "No Axon config file was found.");
}

async function runSlashCommand(chat, input) {
  const [typed, ...args] = input.trim().split(/\s+/);
  const name = aliases[typed.toLowerCase()] || typed.toLowerCase();
  if (!Object.hasOwn(commands, name)) return chat.transcript.notice(`Unknown command ${name}`);
  try {
    await commands[name](chat, args);
  } catch (error) {
    vscode.window.showErrorMessage(errorMessage(error));
  }
}

module.exports = { openConfig, runSlashCommand };
