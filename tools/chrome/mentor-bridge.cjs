#!/usr/bin/env node
// Axon Chrome bridge: the entry point. It connects axon to the user's existing Chrome
// through the Axon Browser Bridge extension and a loopback hub (127.0.0.1:19335).
//
// - Never launches a separate automated Chrome instance.
// - Never requires chrome://inspect/#remote-debugging.
// - Keeps every tab inside the named "Axon" tab groups.
// - Runs under IsolateEnv: true, so no Axon API keys or .env secrets enter this process.
//
// The code lives in mentor-bridge/, one file per concern.

"use strict";

const { brotherThreadKey } = require("./mentor-bridge/session.cjs");
const { EXT_DIR } = require("./mentor-bridge/paths.cjs");
const { runHubDaemon } = require("./mentor-bridge/hub-daemon.cjs");
const {
  callExtension,
  discoverHubs,
  ensureHubRunning,
  hubGetStatus,
  neighborAddresses,
} = require("./mentor-bridge/hub-client.cjs");
const { DEFAULT_BOXES, loadBoxes, saveBoxes } = require("./mentor-bridge/judge-sites.cjs");
const { classifyTier } = require("./mentor-bridge/judge-page.cjs");
const {
  metrics,
  prewarmAll,
  releaseAll,
  warmPromises,
  warmState,
} = require("./mentor-bridge/judge-tabs.cjs");
const {
  pollJudgeViaExtension,
  sendPromptViaExtension,
  submitPromptViaExtension,
} = require("./mentor-bridge/judge-ask.cjs");
const { askBrother, loadBrotherThread } = require("./mentor-bridge/brother.cjs");
const { buildMentorEnvelope, packArtifacts, synthesizeMaximizer } = require("./mentor-bridge/council.cjs");
const { MENTOR_TOOLS, handleMentorTool } = require("./mentor-bridge/mentor-tools.cjs");
const { BROWSER_TOOLS } = require("./mentor-bridge/browser-schema.cjs");
const { downloadNote, startDownloadWatch, withDownloadNote } = require("./mentor-bridge/downloads.cjs");
const { handleBrowserTool } = require("./mentor-bridge/browser-tools.cjs");
const { startStdioServer } = require("./mentor-bridge/server.cjs");

async function openMentorTabsInExistingChrome() {
  const st = await ensureHubRunning();
  if (st && st.extensionConnected) {
    const sessionKey = process.env.AXON_SESSION_KEY || "mentor-login";
    for (const [idx, site] of ["chatgpt", "claude", "gemini"].entries()) {
      const cfg = DEFAULT_BOXES.sites[site];
      await callExtension("mentor_ensure_tab", {
        mentorGroupKey: `axon-mentor:${sessionKey}`,
        hostMatch: cfg.host,
        targetUrl: cfg.newUrl,
        focusTab: idx === 0,
      }, 15000).catch(() => {});
    }
    return { mode: "tabgroup" };
  }
  return { mode: "needs_extension", extensionPath: EXT_DIR };
}

if (require.main === module) {
  if (process.argv.includes("--hub")) {
    runHubDaemon();
  } else if (process.argv.includes("--status")) {
    ensureHubRunning().then((st) => {
      console.log(JSON.stringify(st || { ok: false, extensionConnected: false, extensionPath: EXT_DIR }));
      process.exit(0);
    });
  } else if (process.argv.includes("--open-login")) {
    openMentorTabsInExistingChrome()
      .then((res) => { console.log(JSON.stringify(res)); process.exit(0); })
      .catch((err) => { console.error(err.message); process.exit(1); });
  } else {
    const isBrowserMode = process.argv.includes("--mode=browser");
    startStdioServer(isBrowserMode ? "browser" : "mentor");
  }
}

module.exports = {
  brotherThreadKey,
  DEFAULT_BOXES,
  TOOLS: MENTOR_TOOLS,
  MENTOR_TOOLS,
  BROWSER_TOOLS,
  classifyTier,
  packArtifacts,
  buildMentorEnvelope,
  synthesizeMaximizer,
  loadBoxes,
  saveBoxes,
  handleMentorTool,
  askBrother,
  loadBrotherThread,
  sendPromptViaExtension,
  submitPromptViaExtension,
  pollJudgeViaExtension,
  ensureHubRunning,
  discoverHubs,
  neighborAddresses,
  hubGetStatus,
  callExtension,
  handleBrowserTool,
  startDownloadWatch,
  downloadNote,
  withDownloadNote,
  prewarmAll,
  warmPromises,
  warmState,
  metrics,
  releaseAll,
};
