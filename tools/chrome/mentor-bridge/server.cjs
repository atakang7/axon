// The MCP server on stdio, for the mentor and the browser tools.

"use strict";

const readline = require("node:readline");

const { ensureHubRunning } = require("./hub-client.cjs");
const { startLease } = require("./lease.cjs");
const { bootPrewarm } = require("./judge-tabs.cjs");
const { MENTOR_TOOLS, handleMentorTool } = require("./mentor-tools.cjs");
const { BROWSER_TOOLS } = require("./browser-schema.cjs");
const { callKey, callStats, refuseCall, withClock } = require("./call-stats.cjs");
const { apFormHint } = require("./form-autopilot.cjs");
const { handleBrowserTool } = require("./browser-tools.cjs");

function startStdioServer(mode) {
  ensureHubRunning().catch(() => {});
  // AXON_COUNCIL=0: council is off, brother stays.
  const councilOff = process.env.AXON_COUNCIL === "0";
  const tools = mode === "browser" ? BROWSER_TOOLS
    : councilOff ? MENTOR_TOOLS.filter((t) => !t.name.startsWith("council")) : MENTOR_TOOLS;
  const serverName = mode === "browser" ? "axon-chrome-tabgroup" : "axon-mentor-bridge";
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  // Session over: keep tabs open so user pages (music, docs, previews) survive agent exit/kill.
  if (mode === "browser") rl.on("close", () => process.exit(0));
  // Each agent warms its own brother and council tabs at start.
  if (mode === "mentor") bootPrewarm();
  if (mode === "mentor") {
    const leave = () => process.exit(0);
    rl.on("close", leave);
    process.on("SIGINT", leave);
    process.on("SIGTERM", leave);
  }
  startLease();
  const write = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");

  rl.on("line", async (line) => {
    if (!line.trim()) return;
    let req;
    try { req = JSON.parse(line); } catch { return; }
    if (!req.id) return;
    let startedAt = Date.now();
    try {
      if (req.method === "initialize") {
        write({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            protocolVersion: "2024-11-05",
            capabilities: { tools: {} },
            serverInfo: { name: serverName, version: "1.16.0" },
          },
        });
      } else if (req.method === "tools/list") {
        write({ jsonrpc: "2.0", id: req.id, result: { tools } });
      } else if (req.method === "tools/call") {
        const p = req.params || {};
        startedAt = Date.now();
        const refusal = mode === "browser" && refuseCall(p.name, p.arguments || {});
        if (refusal) { write({ jsonrpc: "2.0", id: req.id, result: { isError: true, content: [{ type: "text", text: refusal }] } }); return; }
        let text = mode === "browser"
          ? await handleBrowserTool(p.name, p.arguments || {})
          : await handleMentorTool(p.name, p.arguments || {});
        if (mode === "browser") { callStats.lastOk = /^(mcp tool error|Error|Timed out)/i.test(text) ? "" : callKey(p.name, p.arguments || {}); text = withClock(p.name, p.arguments || {}, startedAt, apFormHint(p.name, text), false); }
        write({ jsonrpc: "2.0", id: req.id, result: { content: [{ type: "text", text }] } });
      } else {
        write({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: `Method not found: ${req.method}` } });
      }
    } catch (err) { callStats.lastOk = "";
      write({
        jsonrpc: "2.0",
        id: req.id,
        result: { isError: true, content: [{ type: "text", text: mode === "browser" ? withClock(req.params?.name, req.params?.arguments || {}, startedAt, err instanceof Error ? err.message : String(err), true) : (err instanceof Error ? err.message : String(err)) }] },
      });
    }
  });
}

module.exports = { startStdioServer };
