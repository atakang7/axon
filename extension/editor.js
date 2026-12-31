// Opening files, diffs and folders in VS Code.
const fs = require("fs");
const path = require("path");
const vscode = require("vscode");

const { SAFE_TO_OPEN } = require("./tool-files");

const LANGUAGES = { js: "javascript", jsx: "javascriptreact", ts: "typescript", tsx: "typescriptreact", py: "python", go: "go", rs: "rust", json: "json", yaml: "yaml", yml: "yaml", md: "markdown", html: "html", css: "css", sh: "shellscript" };

const exists = (filePath) => Boolean(filePath) && fs.existsSync(filePath);
const inform = (message) => void vscode.window.showInformationMessage(message);

async function openPath(filePath, missing) {
  if (!exists(filePath)) return inform(missing);
  const doc = await vscode.workspace.openTextDocument(vscode.Uri.file(filePath));
  await vscode.window.showTextDocument(doc, { preview: true });
}

async function openAttachment(filePath) {
  if (!exists(filePath)) return inform("Attachment file is no longer on disk.");
  await vscode.commands.executeCommand("vscode.open", vscode.Uri.file(filePath));
}

async function revealFile(filePath) {
  if (!exists(filePath)) return inform("That file is no longer on disk.");
  await vscode.commands.executeCommand("revealFileInOS", vscode.Uri.file(filePath));
}

// Opens a file in its own app. Programs and scripts are only revealed: a
// click in the chat must never run something just downloaded.
async function openFile(filePath) {
  if (!exists(filePath) || !SAFE_TO_OPEN.test(filePath)) return await revealFile(filePath);
  await vscode.env.openExternal(vscode.Uri.file(filePath));
}

async function openDiff(filePath, before) {
  if (!exists(filePath)) return;
  const language = LANGUAGES[path.extname(filePath).slice(1).toLowerCase()] || "plaintext";
  const beforeDoc = await vscode.workspace.openTextDocument({ content: before, language });
  await vscode.commands.executeCommand("vscode.diff", beforeDoc.uri, vscode.Uri.file(filePath), `${path.basename(filePath)} - Axon change`);
}

function errorMessage(error) { return error instanceof Error ? error.message : String(error); }

module.exports = { errorMessage, openAttachment, openDiff, openFile, openPath, revealFile };
