// What the council is sent and how its answers are combined.

"use strict";

const fs = require("node:fs");
const path = require("node:path");

const { IMAGE_RE } = require("./judge-page.cjs");

function packArtifacts(brief, artifactPaths = []) {
  const parts = [String(brief || "").trim()];
  for (const p of artifactPaths || []) {
    try {
      const abs = path.resolve(String(p));
      const st = fs.statSync(abs);
      if (IMAGE_RE.test(abs)) continue; // images go to the judges as attachments
      if (st.isFile() && st.size <= 120000) {
        parts.push(`\n--- Artifact: ${p} ---\n${fs.readFileSync(abs, "utf8")}`);
      }
    } catch { /* skip */ }
  }
  return parts.filter(Boolean).join("\n");
}

function buildMentorEnvelope(phase, brief, artifacts) {
  if (phase === "chat") return packArtifacts(brief, artifacts);
  const header = phase === "direction"
    ? "[AXON PERSISTENT ARCHITECTURAL THREAD — PHASE 1: NORTH-STAR DIRECTION]\nYou are the persistent Frontier Architect & Reviewer for a fast coding executor. Hold the ideal architecture for this session. Reply concisely with:\n1. NORTH STAR (1-2 sentences, plain language)\n2. DIRECTION CHECKPOINTS (3-5 high-level milestones, plain language, zero code walls)\n3. TRAPS TO AVOID (key edge cases & exact verification check)\n\n"
    : phase === "verify"
      ? "[AXON PERSISTENT ARCHITECTURAL THREAD — FINAL GATE VERIFICATION]\nAudit the executor's completed work and test proof against our agreed North Star. Do NOT rubber-stamp. Reply with:\n1. VERDICT: APPROVED or NEEDS_CHANGES\n2. GAPS / RISKS (if any, exact flaw)\n3. CONFIDENCE (0-100%)\n\n"
      : "[AXON PERSISTENT ARCHITECTURAL THREAD — MILESTONE CHECK-IN]\nSteer the executor concisely against our North Star:\n\n";
  return header + packArtifacts(brief, artifacts);
}

function synthesizeMaximizer(results, mode = "ask") {
  const ok = results.filter((r) => r.ok && r.reply);
  const submitted = results.filter((r) => r.status === "submitted");
  const streamingNoReply = results.filter((r) => !r.reply && (r.status === "streaming" || r.status === "waiting"));
  const failed = results.filter((r) => !r.ok && r.status !== "submitted" && r.status !== "streaming" && r.status !== "waiting");

  if (mode === "send" || (submitted.length && ok.length === 0)) {
    const lines = [`# Frontier Council — ${submitted.length}/${results.length} Submitted`, ""];
    for (const s of submitted) {
      lines.push(`## ${s.siteName} (${s.tier || "default"}) — Submitted (pageId=${s.tabId})`);
    }
    for (const f of failed) {
      lines.push(`## ${f.site} — Unavailable${f.tabId ? ` (pageId=${f.tabId})` : ""}`, f.error || "No reply", "");
    }
    if (submitted.length) {
      lines.push("", `*(Call \`council({ action: "poll" })\` to collect responses without re-sending.)*`);
    }
    return lines.join("\n");
  }

  const lines = [`# Frontier Council — ${ok.length}/${results.length} Brothers Responded`, ""];
  for (const r of ok) {
    const statusSuffix = r.status === "streaming" ? ` · Partial: still writing when the wait ran out (pageId=${r.tabId}); do not re-send or rephrase, that interrupts it; call the same tool with action "poll" to collect it` : "";
    lines.push(`## ${r.siteName} (${r.tier}${r.frontierVerified ? " · Frontier Verified" : " · WARNING: Unverified Tier"}${statusSuffix})`);
    if (r.repairedSelectors?.length) lines.push(`*(Backfirer auto-repaired: ${r.repairedSelectors.join(", ")})*`);
    lines.push(r.reply, "");
  }
  for (const s of streamingNoReply) {
    lines.push(s.status === "waiting" && !s.tabId
      ? `## ${s.site} — Skipped (another judge already answered — proceed with the review above, do not re-call council to poll)`
      : `## ${s.siteName || s.site} — Timed out after 120s${s.tabId ? ` (pageId=${s.tabId})` : ""}`, s.tabId ? `Did not finish within 120s.` : "", "");
  }
  for (const f of failed) {
    lines.push(`## ${f.site} — Unavailable${f.tabId ? ` (pageId=${f.tabId})` : ""}`, f.error || "No reply", "");
  }
  if (failed.length || streamingNoReply.length) {
    lines.push(`*(Note: ${ok.length} judge(s) succeeded. Only inspect a failed/timed-out pageId above with browser tools if you actually need to debug that judge; otherwise proceed with the answers above.)*`);
  }
  return lines.join("\n");
}

module.exports = { packArtifacts, buildMentorEnvelope, synthesizeMaximizer };
