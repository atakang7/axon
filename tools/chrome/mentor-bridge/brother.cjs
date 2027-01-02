// Brother: one ChatGPT chat per axon session, kept across questions.

"use strict";

const fs = require("node:fs");
const path = require("node:path");
const crypto = require("node:crypto");

const { SESSION_TAG, brotherThreadKey } = require("./session.cjs");
const { BROTHER_PATH, CONFIG_DIR } = require("./paths.cjs");
const { sleep, trace } = require("./trace.cjs");
const { callExtension } = require("./hub-client.cjs");
const { loadBoxes } = require("./judge-sites.cjs");
const { attachImagesToJudge, mentorAction, verifyAndLockFrontierTier } = require("./judge-page.cjs");
const { metrics } = require("./judge-tabs.cjs");
const { isStrongReply } = require("./judge-ask.cjs");

const BROTHER_DIR = path.join(CONFIG_DIR, "brother-threads");

// One file per axon: a shared file lost entries when two axons saved at once,
// and a lost entry means a second chat.
const brotherThreadFile = () => path.join(BROTHER_DIR, crypto.createHash("sha1").update(brotherThreadKey()).digest("hex").slice(0, 16) + ".json");
const BROTHER_MAX_TURNS = Math.max(4, Number(process.env.AXON_BROTHER_MAX_TURNS) || 16);
const BROTHER_MAX_CHARS = Math.max(20000, Number(process.env.AXON_BROTHER_MAX_CHARS) || 120000);
const CHAT_LIMIT_RE = /maximum length|conversation.*(limit|full|too long)|start a new chat|reached the maximum|message is too long|can't continue this conversation/i;

function loadBrotherThread() {
  try {
    const t = JSON.parse(fs.readFileSync(brotherThreadFile(), "utf8"));
    return { chatId: "", turnKey: "", turns: 0, chars: 0, ...t };
  } catch { /* none yet */ }
  let url = "";
  try { url = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8"))[brotherThreadKey()] || ""; } catch { /* none yet */ }
  return { chatId: (/\/c\/([0-9a-f]{8}-[0-9a-f-]{27})/.exec(url) || [])[1] || "", turnKey: "", turns: 0, chars: 0 };
}

function saveBrotherThread(t) {
  fs.mkdirSync(BROTHER_DIR, { recursive: true });
  fs.writeFileSync(brotherThreadFile(), JSON.stringify({ key: brotherThreadKey(), ...t }) + "\n");
}

function resetBrotherThread(thread, persist) {
  thread.chatId = "";
  thread.turnKey = "";
  thread.turns = 0;
  thread.chars = 0;
  if (persist) saveBrotherThread(thread);
}

let brotherQueue = Promise.resolve(); // one question at a time per axon

function askBrother(action, text, opts = {}) {
  // A new-chat question owns its chat: it waits for no other question of this
  // axon (the tab lock alone keeps sends apart), so several run side by side.
  if (opts.newChat) return brotherTurn(action, text, opts);
  const run = brotherQueue.then(() => brotherTurn(action, text, opts));
  brotherQueue = run.catch(() => {});
  return run;
}

async function brotherTurn(action, text, opts) {
  const extCall = opts.callExtension || callExtension;
  const retryMs = opts.retryMs ?? 2000;   // tab taken: try again this often
  const checkMs = opts.checkMs ?? 10000;  // come back for the answer this often
  const stallMs = opts.brotherStallMs || 300000; // give up after this long with no change
  const boxes = loadBoxes();
  const cfg = boxes.sites.chatgpt;
  // new_chat: a fresh chat of its own, never saved as this axon's chat.
  const thread = opts.newChat ? { chatId: "", turnKey: "", turns: 0, chars: 0 } : loadBrotherThread();
  // Proactive chat-session rotation: ChatGPT Web degrades and hits hard
  // "maximum length for this conversation" limits on long threads. Rotate to a
  // fresh chat cleanly before sending once turns or cumulative chars exceed cap.
  if (action !== "poll" && !opts.newChat && thread.chatId && ((thread.turns || 0) >= BROTHER_MAX_TURNS || (thread.chars || 0) >= BROTHER_MAX_CHARS)) {
    trace(`brother proactive rotate: turns=${thread.turns} chars=${thread.chars} old=${thread.chatId}`);
    resetBrotherThread(thread, true);
  }
  const base = { site: "chatgpt", siteName: cfg.name, tier: "default", frontierVerified: true };
  const fail = (error) => ({ ...base, ok: false, status: "failed", error });

  // Hold the tab for fn. onlyIfOn: take it only while it still shows our chat.
  const withTab = async (fn, onlyIfOn = "") => {
    const giveUp = Date.now() + stallMs;
    let lock;
    for (;;) {
      lock = await extCall("brother_lock", { owner: SESSION_TAG, ...(onlyIfOn ? { onlyIfOn } : {}) }, 30000);
      if (lock?.ok) break;
      if (onlyIfOn) return null;
      if (Date.now() > giveUp) throw new Error(`the brother tab stayed locked by ${lock?.holder || "another axon"}`);
      await sleep(retryMs);
    }
    const held = (cmd, params, t) => extCall(cmd, { ...params, token: lock.token }, t);
    try { return await fn(held, lock.tabId); } finally { await extCall("brother_unlock", { token: lock.token }, 5000).catch(() => {}); }
  };
  const open = async (held, tabId) => {
    const o = await held("brother_step", { op: "open", chatId: thread.chatId }, 90000);
    trace("brother open " + JSON.stringify(o));
    if (o?.ok) return;
    const st = await mentorAction(tabId, "status", cfg, "", false, 15000, held).catch(() => null);
    throw new Error(st?.loginGate
      ? "ChatGPT is signed out: the user has to sign in on the brother tab"
      : `could not open this axon's own ChatGPT chat (${o?.reason || "no answer"}); nothing was sent`);
  };
  const read = (held, tabId) => mentorAction(tabId, "poll", { ...cfg, turnKey: thread.turnKey }, "", false, 15000, held);

  if (action !== "poll") {
    const tries = 2;
    let rotatedForLimit = false;
    for (let n = 1, waitFrom = Date.now(); ; ) {
      let sent = null, busy = false, err = "", maybeSent = false, hitLimit = false;
      try {
        await withTab(async (held, tabId) => {
          await open(held, tabId);
          // Still writing our last answer: sending now would cut it off.
          if (thread.chatId && (await mentorAction(tabId, "poll", cfg, "", false, 15000, held))?.streaming) { busy = true; return; }
          const st = await mentorAction(tabId, "status", cfg, "", false, 15000, held);
          // Detect ChatGPT conversation-length banner or missing composer on an existing thread.
          if (thread.chatId && (CHAT_LIMIT_RE.test(String(st?.error || st?.banner || st?.text || "")) || st?.chatLimit)) {
            hitLimit = true;
            return;
          }
          const tier = await verifyAndLockFrontierTier(tabId, cfg, st?.badge || "", held);
          base.tier = tier.badge; base.frontierVerified = tier.frontier;
          if (opts.images?.length) await attachImagesToJudge(tabId, opts.images, opts, held, cfg);
          maybeSent = true;
          sent = await held("brother_step", { op: "send", chatId: thread.chatId, cfg, text }, 90000);
          trace("brother send " + JSON.stringify(sent));
          maybeSent = Boolean(sent?.sent);
          if (!sent?.ok && thread.chatId && CHAT_LIMIT_RE.test(String(sent?.reason || ""))) {
            hitLimit = true;
            maybeSent = false;
            return;
          }
          // Saved before the tab is let go: this is the axon's only chat from now on.
          if (sent?.sent && sent.chatId) {
            thread.chatId = sent.chatId;
            thread.turnKey = sent.turnKey || "";
            thread.turns = (thread.turns || 0) + 1;
            thread.chars = (thread.chars || 0) + String(text || "").length;
            if (!opts.newChat) saveBrotherThread(thread);
          }
        });
      } catch (e) {
        err = e.message;
        if (/BROTHER_LOCK_LOST/.test(err) && !sent) maybeSent = false;
        if (thread.chatId && CHAT_LIMIT_RE.test(err)) { hitLimit = true; maybeSent = false; }
      }
      if (sent?.ok) break;
      if (hitLimit && !rotatedForLimit) {
        rotatedForLimit = true;
        trace(`brother session limit hit on ${thread.chatId}; rotating to new chat`);
        resetBrotherThread(thread, !opts.newChat);
        continue;
      }
      if (busy && Date.now() - waitFrom < stallMs) { await sleep(retryMs); continue; }
      err = err || (busy ? "the previous answer is still being written" : sent?.reason || "not sent");
      // If an existing thread failed to send (e.g. composer disabled at chat limit) without confirming send, rotate once.
      if (!maybeSent && !busy && thread.chatId && !rotatedForLimit && /composer|input|disabled|length|limit|cannot send|no send/i.test(err)) {
        rotatedForLimit = true;
        trace(`brother send blocked on ${thread.chatId} (${err}); rotating to new chat`);
        resetBrotherThread(thread, !opts.newChat);
        continue;
      }
      // Never sent twice: a retry only happens when the question certainly did not go out.
      if (maybeSent) return fail(`the question may have been sent, but ChatGPT did not confirm it (${err}); do not repeat it blindly`);
      if (busy || n++ >= tries) return fail(`brother question not sent: ${err}`);
      trace("brother retry: " + err);
    }
    if (opts.callStartMs) metrics.push({ role: "brother", site: "chatgpt", sentMs: Date.now() - opts.callStartMs });
    if (action === "send") return { ...base, ok: true, status: "submitted" };
  }
  if (!thread.chatId || !thread.turnKey) return fail("no question of this axon is waiting for an answer");

  let last = "", missing = 0, lastErr = "";
  let changed = Date.now(), visited = action === "poll" ? 0 : Date.now();
  for (;;) {
    if (action !== "poll" || visited) await sleep(retryMs);
    let snap = null;
    try {
      // Nobody moved the tab: look without switching. Otherwise go back to our chat.
      snap = await withTab(read, thread.chatId);
      if (!snap && Date.now() - visited >= checkMs) {
        snap = await withTab(async (held, tabId) => { await open(held, tabId); return read(held, tabId); });
        visited = Date.now();
      }
    } catch (e) { lastErr = e.message; visited = Date.now(); trace("brother check: " + lastErr); }
    if (snap?.missing) { if (++missing >= 5) return fail("this axon's question is no longer shown in its chat"); }
    else if (snap) {
      missing = 0; lastErr = "";
      const reply = String(snap.last || "").trim();
      if (reply !== last || snap.streaming) { if (reply) last = reply; changed = Date.now(); }
      if (reply && snap.finished && !snap.streaming) {
        if (!opts.newChat && thread.chatId) {
          thread.chars = (thread.chars || 0) + reply.length;
          if (CHAT_LIMIT_RE.test(reply)) resetBrotherThread(thread, true);
          else saveBrotherThread(thread);
        }
        return isStrongReply(reply) ? { ...base, ok: true, status: "done", reply } : fail(`weak/error reply: ${reply.slice(0, 120)}`);
      }
    }
    if (Date.now() - changed > stallMs) {
      return last ? { ...base, ok: true, status: "streaming", reply: last } : fail(`no answer from ChatGPT${lastErr ? " (" + lastErr + ")" : ""}`);
    }
  }
}

module.exports = { loadBrotherThread, askBrother };
