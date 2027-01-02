// Which axon session this process serves, and the keys its tabs and chat go by.

"use strict";

const crypto = require("node:crypto");

// All axon sessions share one Chrome tab group ("Axon"); each owns its
// tabs by key and labels their titles with its id. axon passes a per-agent id,
// so two agents in one folder never share tabs.
const SESSION_TAG = String(process.env.AXON_AGENT_ID || "").replace(/[^\w-]/g, "").slice(0, 8) ||
  crypto.createHash("sha1").update(String(process.env.AXON_SESSION_KEY || process.cwd())).digest("hex").slice(0, 4);
const tabLabel = (role) => `${SESSION_TAG}·${role}`;
const COUNCIL_KEY = `axon-council:${SESSION_TAG}`;
const COUNCIL_TITLE = `Axon · Council ${SESSION_TAG}`;

const BROTHER_KEY = `axon-brother:${SESSION_TAG}`;
const BROTHER_TITLE = `Axon · Brother ${SESSION_TAG}`;

// Brother's chat belongs to one axon session (agent), not to the folder:
// two agents in one workspace are unrelated unless an orchestrator links them.
const brotherThreadKey = () => process.env.AXON_AGENT_ID
  ? `agent:${String(process.env.AXON_AGENT_ID).replace(/[^\w-]/g, "")}#brother`
  : (process.env.AXON_SESSION_KEY || process.cwd()) + "#brother";

module.exports = {
  SESSION_TAG,
  tabLabel,
  COUNCIL_KEY,
  COUNCIL_TITLE,
  brotherThreadKey,
  BROTHER_KEY,
  BROTHER_TITLE,
};
