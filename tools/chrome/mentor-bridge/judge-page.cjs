// Acts on one open judge page: actions, model tier, selector repair and image upload.

"use strict";

const fs = require("node:fs");
const path = require("node:path");

const { COUNCIL_KEY } = require("./session.cjs");
const { sleep } = require("./trace.cjs");
const { callExtension } = require("./hub-client.cjs");
const { saveBoxes } = require("./judge-sites.cjs");

function classifyTier(badgeText, siteCfg) {
  const lower = String(badgeText || "").trim().toLowerCase();
  if (!lower) return { badge: "default", frontier: true, switched: false };
  const isWeak = (siteCfg.weakPatterns || []).some((w) => lower.includes(w));
  if (isWeak) return { badge: badgeText.trim(), frontier: false };
  const isFrontier = (siteCfg.frontierPatterns || []).some((f) => lower.includes(f));
  return { badge: badgeText.trim(), frontier: isFrontier || !isWeak };
}

async function mentorAction(tabId, op, cfg = {}, text = "", keepFocused = false, timeoutMs = 45000, extCall = callExtension) {
  const res = await extCall("mentor_action", { tabId, op, cfg, text, keepFocused }, timeoutMs);
  return res ? res.result : null;
}

async function backfireRepair(tabId, siteKey, boxes, extCall = callExtension) {
  const cfg = boxes.sites[siteKey];
  const discovered = await mentorAction(tabId, "backfire", cfg, "", false, 45000, extCall);
  const repaired = [];
  if (discovered && discovered.composer && !cfg.composer.includes(discovered.composer)) {
    cfg.composer = `${discovered.composer}, ${cfg.composer}`;
    repaired.push("composer");
  }
  if (discovered && discovered.sendButton && !cfg.sendButton.includes(discovered.sendButton)) {
    cfg.sendButton = `${discovered.sendButton}, ${cfg.sendButton}`;
    repaired.push("sendButton");
  }
  if (discovered && discovered.newChat && !String(cfg.newChat || "").includes(discovered.newChat)) {
    cfg.newChat = cfg.newChat ? `${discovered.newChat}, ${cfg.newChat}` : discovered.newChat;
    repaired.push("newChat");
  }
  if (discovered && discovered.assistantTurn && !cfg.assistantTurn.includes(discovered.assistantTurn)) {
    cfg.assistantTurn = `${discovered.assistantTurn}, ${cfg.assistantTurn}`;
    repaired.push("assistantTurn");
  }
  if (repaired.length) {
    cfg.lastBackfireAt = new Date().toISOString();
    saveBoxes(boxes);
  }
  return repaired;
}

async function verifyAndLockFrontierTier(tabId, siteCfg, initialBadge = "", extCall = callExtension) {
  const check = classifyTier(initialBadge, siteCfg);
  if (check.frontier) return { badge: check.badge || siteCfg.name + " Frontier", frontier: true, switched: false };
  const upgraded = await mentorAction(tabId, "upgrade_tier", siteCfg, "", false, 45000, extCall);
  if (upgraded) return { badge: upgraded, frontier: true, switched: true };
  return { badge: initialBadge || "unverified", frontier: false, switched: false };
}

const IMAGE_RE = /\.(png|jpe?g|webp|gif)$/i;

// Attach screenshots to a judge's composer, so a model that cannot see gets
// eyes: the judges read the picture, not a description of it.
async function attachImagesToJudge(tabId, images, opts, extCall, siteCfg = {}) {
  // Per-site method lives in mentor-boxes.json (attachMethod / attachButton / fileInput):
  // ChatGPT keeps an input[type=file] in the DOM; Gemini only creates one behind its upload menu,
  // so it takes the image as a paste into the composer, the way a user pastes a screenshot.
  const notes = [];
  const files = [];
  for (const p0 of images) {
    let p = String(p0);
    if (/^\/[a-z]\//i.test(p) && process.platform === "win32") p = p[1] + ":" + p.slice(2);
    try {
      const buf = fs.readFileSync(path.resolve(p));
      if (buf.length > 15 * 1024 * 1024) { notes.push(`${path.basename(p)}: too large`); continue; }
      const ext = path.extname(p).toLowerCase();
      const mime = { ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif" }[ext];
      files.push({ name: path.basename(p), mime, b64: buf.toString("base64") });
    } catch (e) {
      notes.push(`${path.basename(p)}: ${e.message}`);
    }
  }
  if (!files.length) return notes;
  let res = null;
  try {
    res = await mentorAction(tabId, "attach", siteCfg, JSON.stringify(files), false, 45000, extCall);
  } catch (e) {
    notes.push(`attach: ${e.message}`);
  }
  if (!res?.ok) {
    // Older extension (no attach op) or no file input: fall back to the generic upload_file, one file at a time.
    if (res) notes.push(`attach: ${res.reason || "failed"}`);
    for (const f of files) {
      try {
        const up = await extCall("upload_file", { pageId: tabId, groupKey: opts.groupKey || COUNCIL_KEY, fileName: f.name, mime: f.mime, b64: f.b64 }, 30000);
        if (process.env.AXON_COUNCIL_DEBUG) notes.push(`${f.name}: ${JSON.stringify(up).slice(0, 300)}`);
      } catch (e) {
        notes.push(`${f.name}: ${e.message}`);
      }
    }
  } else if (process.env.AXON_COUNCIL_DEBUG) {
    notes.push(`attached ${files.length} via ${res.method}`);
  }
  // The composer uploads in the background; sending before it finishes drops the image.
  await sleep(1800 + 900 * files.length);
  return notes;
}

module.exports = {
  classifyTier,
  mentorAction,
  backfireRepair,
  verifyAndLockFrontierTier,
  attachImagesToJudge,
  IMAGE_RE,
};
