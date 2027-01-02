// Builds the chat page. VS Code gives a webview one HTML string, so the files in
// media/webview are inlined here: the scripts share one scope and run in this order.
const crypto = require("crypto");
const fs = require("fs");
const path = require("path");

const SCRIPTS = [
  "state", "dom", "frame", "format", "clipboard", "tool-text", "markdown", "messages",
  "pictures", "files", "thread", "dock", "composer", "dictation", "panels", "settings-models",
  "settings-session", "activity", "context", "view", "inspector", "render", "host",
];
// Later files refine earlier ones, so this order is part of the design.
const STYLES = [
  "theme", "topbar", "inspector", "conversation", "dock", "composer", "panels", "views",
  "surfaces", "palettes", "finish",
];

function bundle(names, extension) {
  return names.map((name) => fs.readFileSync(path.join(__dirname, "media", "webview", name + extension), "utf8")).join("\n");
}

function webviewHtml(webview) {
  const nonce = crypto.randomBytes(16).toString("hex");
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${webview.cspSource} data: blob:; style-src ${webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}';">
  <title>Axon</title>
  <style>
${bundle(STYLES, ".css")}
  </style>
</head>
<body>
  <script nonce="${nonce}">
(function () {
"use strict";
${bundle(SCRIPTS, ".js")}
})();
  </script>
</body>
</html>`;
}

module.exports = { SCRIPTS, STYLES, webviewHtml };
