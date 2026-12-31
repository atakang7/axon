// Asks a judge and waits for its reply.

"use strict";

const { COUNCIL_KEY, COUNCIL_TITLE, tabLabel } = require("./session.cjs");
const { sleep, trace } = require("./trace.cjs");
const { callExtension } = require("./hub-client.cjs");
const { loadBoxes } = require("./judge-sites.cjs");
const { mentorAction } = require("./judge-page.cjs");
const {
  closedTabs,
  prepareAndInjectJudge,
  sessionActiveTabs,
  sessionLastUrls,
  sessionPollState,
} = require("./judge-tabs.cjs");

async function submitPromptViaExtension(siteKey, promptText, sessionKey, opts = {}) {
  const prep = await prepareAndInjectJudge(siteKey, promptText, sessionKey, opts);
  trace("prepared+injected", prep.ok, prep.error || "");
  if (!prep.ok) return prep;
  return {
    ok: true,
    status: "submitted",
    site: prep.site,
    siteName: prep.siteName,
    tabId: prep.tabId,
    tier: prep.tier,
    tierUpgraded: prep.tierUpgraded,
    frontierVerified: prep.frontierVerified,
    repairedSelectors: prep.repairedSelectors,
    prevCount: prep.prevCount,
    prevLastText: prep.prevLastText,
  };
}

async function pollJudgeViaExtension(siteKey, sessionKey, opts = {}) {
  const boxes = loadBoxes();
  const siteCfg = boxes.sites[siteKey];
  if (!siteCfg) throw new Error(`Unknown mentor site: ${siteKey}`);

  const saved = sessionPollState[sessionKey]?.[siteKey] || {};
  // Never re-poll a judge that already finished this turn — return its cached answer immediately!
  if (saved.completedResult) {
    return saved.completedResult;
  }

  const extCall = opts.callExtension || callExtension;
  let tabId = sessionActiveTabs[sessionKey]?.[siteKey] || saved.tabId;
  if (!tabId) {
    const tabInfo = await extCall("mentor_ensure_tab", {
      mentorGroupKey: opts.groupKey || COUNCIL_KEY,
      groupTitle: opts.groupTitle || COUNCIL_TITLE,
      groupColor: opts.groupColor || "purple",
    tabLabel: tabLabel(opts.brother ? "brother" : "council"),
      hostMatch: siteCfg.host,
      targetUrl: sessionLastUrls[sessionKey]?.[siteKey] || siteCfg.newUrl,
      reuseThreadUrl: sessionLastUrls[sessionKey]?.[siteKey] || "",
      newThread: false,
      focusTab: false,
    }, 15000);
    tabId = tabInfo.tabId;
    sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
    sessionActiveTabs[sessionKey][siteKey] = tabId;
  }

  const promptAnchor = saved.promptAnchor || String(opts.prompt || "").trim().slice(-60);
  const prevCount = saved.prevCount ?? 0;
  const prevLastText = saved.prevLastText ?? "";
  const tier = saved.tier || { badge: siteCfg.name, frontier: true, switched: false };
  const repairedSelectors = saved.repairedSelectors || [];
  const pollWaitMs = Math.min(opts.timeoutMs || 18000, 25000);
  const pollIntervalMs = opts.pollIntervalMs ?? 600;
  const deadline = Date.now() + pollWaitMs;
  let lastSnap = null;

  while (Date.now() < deadline) {
    const snap = await mentorAction(tabId, "poll", siteCfg, promptAnchor, false, 12000, extCall).catch((err) => ({ __err: err.message }));
    if (!snap || snap.__err) {
      return {
        ok: false,
        status: "failed",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier.badge,
        frontierVerified: tier.frontier,
        repairedSelectors,
        reply: "",
        streaming: false,
        error: snap?.__err || `Failed to poll ${siteCfg.name} (pageId=${tabId}).`,
      };
    }
    lastSnap = snap;

    const hasNewTurn = Boolean(
      snap.count > prevCount ||
      (snap.streaming && snap.last && snap.last !== prevLastText) ||
      (snap.last && snap.last !== prevLastText && snap.last.length > 0)
    );

    if (hasNewTurn && snap.last && !snap.streaming) {
      if (snap.url && !snap.url.endsWith("/new")) {
        sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
        sessionLastUrls[sessionKey][siteKey] = snap.url;
      }
      const doneRes = {
        ok: true,
        status: "done",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier.badge,
        tierUpgraded: tier.switched,
        frontierVerified: tier.frontier,
        repairedSelectors,
        streaming: false,
        threadUrl: snap.url,
        url: snap.url,
        reply: snap.last,
      };
      if (sessionPollState[sessionKey]?.[siteKey]) {
        sessionPollState[sessionKey][siteKey].completedResult = doneRes;
      }
      return doneRes;
    }

    if (!snap.streaming && !hasNewTurn) break;
    await sleep(pollIntervalMs);
  }

  const snap = lastSnap || {};
  const hasNewTurn = Boolean(
    snap.count > prevCount ||
    (snap.streaming && snap.last && snap.last !== prevLastText) ||
    (snap.last && snap.last !== prevLastText && snap.last.length > 0)
  );

  if (snap.streaming) {
    return {
      ok: Boolean(hasNewTurn && snap.last),
      status: "streaming",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      tier: tier.badge,
      frontierVerified: tier.frontier,
      repairedSelectors,
      streaming: true,
      url: snap.url,
      reply: hasNewTurn && snap.last ? snap.last : "",
    };
  }

  return {
    ok: false,
    status: "waiting",
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier.badge,
    frontierVerified: tier.frontier,
    repairedSelectors,
    streaming: false,
    url: snap.url,
    reply: "",
  };
}

// A review counts only if it is real content, not the site's own error text.
function isStrongReply(reply) {
  const t = String(reply || "").trim();
  if (!t) return false;
  if (t.length < 300 && /something went wrong|encountering an error|try (your request )?again|network error|there was an error|unable to (respond|generate)|rate limit|too many requests|hard time fulfilling|help you with something else/i.test(t)) return false;
  return true;
}

async function sendPromptViaExtension(siteKey, promptText, sessionKey, opts = {}) {
  const callStartMs = Date.now();
  // brother writes plans and first versions and may think 20+ minutes: no
  // clock cuts it. It waits while ChatGPT streams or its text grows and gives
  // up only after brotherStallMs with no change at all. Judges stay short.
  const brotherStallMs = opts.brotherStallMs || 300000;
  const totalBudgetMs = opts.brother ? brotherStallMs : Math.min(opts.timeoutMs || 120000, 125000);
  const hardDeadline = callStartMs + totalBudgetMs;

  const prep = await prepareAndInjectJudge(siteKey, promptText, sessionKey, { ...opts, callStartMs });
  if (!prep.ok) return prep;

  const extCall = opts.callExtension || callExtension;
  const pollIntervalMs = opts.pollIntervalMs ?? 500;
  const initialDelayMs = opts.initialDelayMs ?? 500;
  const firstActivityMs = opts.firstActivityMs || 30000;
  const { tabId, prevCount, prevLastText, prevAsks, promptAnchor, tier, tierUpgraded, repairedSelectors, siteCfg } = prep;

  const postInjectMs = Date.now();
  const firstActivityDeadline = Math.min(postInjectMs + firstActivityMs, hardDeadline);
  let deadline = hardDeadline;
  let lastText = "";
  let stableTicks = 0;
  let sawStreaming = false;
  let sawActivity = false;
  let firstSeen = null, firstAt = 0;
  if (initialDelayMs > 0 && Date.now() + initialDelayMs < deadline) await sleep(initialDelayMs);

  while (Date.now() < deadline) {
    if (closedTabs.has(tabId) && !opts.warming) {
      if (opts._resent) return { ok: false, status: "failed", site: siteKey, siteName: siteCfg.name, tabId, reply: "", error: `${siteCfg.name} tab was closed twice mid-answer (by the user or Chrome); the prompt was resent once and is not retried again.` };
      trace(`tab ${tabId} closed mid-answer: resend on the reopened tab`);
      return sendPromptViaExtension(siteKey, promptText, sessionKey, { ...opts, _resent: true });
    }
    const snap = await mentorAction(tabId, "poll", siteCfg, promptAnchor, false, 12000, extCall).catch(() => null);
    if (!snap) {
      if (!sawActivity && Date.now() >= firstActivityDeadline) {
        return {
          ok: false,
          status: "failed",
          site: siteKey,
          siteName: siteCfg.name,
          tabId,
          tier: tier,
          frontierVerified: prep.frontierVerified,
          repairedSelectors,
          reply: "",
          error: `${siteCfg.name} did not start responding within ${Math.round(firstActivityMs / 1000)}s (pageId=${tabId}): the prompt was injected but no answer began. Likely a rate limit, a dialog over the chat, or the send did not fire.`,
        };
      }
      await sleep(pollIntervalMs);
      continue;
    }
    trace("poll", snap ? `streaming=${snap.streaming} count=${snap.count}/${prevCount} len=${(snap.last || "").length} last=${JSON.stringify((snap.last || "").slice(-60))}` : "null");
    if (snap?.streaming) sawStreaming = true;
    if (opts.brother && (snap.streaming || (snap.last || "") !== lastText)) deadline = Date.now() + brotherStallMs;
    // Right after a new chat opens the page can still show the old chat's
    // reply for a moment; never take that text as the answer.
    if (firstSeen === null) firstSeen = snap.streaming ? "" : (snap.last || "");
    // Once our prompt is rendered on the page, a reply under it is ours, not the old chat.
    // Long prompts are folded on the page, so their text proves nothing; one more
    // user message than before the send does.
    const ours = snap.promptSeen || snap.asks > prevAsks;
    const stale = !sawStreaming && !ours && snap.last && snap.last === firstSeen;

    const hasNewTurn = snap && !stale && (
      snap.count > prevCount ||
      (sawStreaming && snap.last && snap.last !== prevLastText) ||
      (snap.last && snap.last !== prevLastText && snap.last.length > 0) ||
      // It streamed after our inject and stopped: that is our reply, even when
      // it repeats the previous one word for word (count can stay flat).
      (sawStreaming && !snap.streaming && snap.last && snap.last.length > 0)
    );
    if (sawStreaming || hasNewTurn) sawActivity = true;

    if (!sawActivity && Date.now() >= firstActivityDeadline) {
      return {
        ok: false,
        status: "failed",
        site: siteKey,
        siteName: siteCfg.name,
        tabId,
        tier: tier,
        frontierVerified: prep.frontierVerified,
        repairedSelectors,
        reply: "",
        error: `${siteCfg.name} did not start responding within ${Math.round(firstActivityMs / 1000)}s (pageId=${tabId}): the prompt was injected but no answer began. Likely a rate limit, a dialog over the chat, or the send did not fire.`,
      };
    }

    if (hasNewTurn && !firstAt) firstAt = Date.now();
    if (hasNewTurn && snap.last) {
      if (!snap.streaming && snap.last === lastText && snap.last.length > 0) {
        stableTicks++;
        // A thinking judge shows a one-line status ("Checking the circle's
        // centering...") that sits still between steps; do not take it as the
        // answer. A short single line with no closing punctuation waits longer.
        const one = snap.last.trim();
        const ellipsis = /(\.\.\.|…)$/.test(one);
        const statusLike = one.length < 160 && !one.includes("\n") && !/[.!?:)\]`"']$/.test(one);
        const tickScale = pollIntervalMs < 750 ? 2 : 1;
        // The site's own "reply finished" bar settles it: no guessing from silence.
        if ((snap.finished && ours) || stableTicks >= (ellipsis ? 20 * tickScale : statusLike ? 18 * tickScale : tickScale)) {
          if (snap.url && !snap.url.endsWith("/new")) {
            sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
            sessionLastUrls[sessionKey][siteKey] = snap.url;
          }
          trace(`reply-done ${siteKey} firstToken=${firstAt ? firstAt - postInjectMs : -1}ms`);
          const doneRes = {
            ok: true,
            status: "done",
            site: siteKey,
            siteName: siteCfg.name,
            tabId,
            tier: tier,
            tierUpgraded,
            frontierVerified: prep.frontierVerified,
            repairedSelectors,
            threadUrl: snap.url,
            reply: snap.last,
          };
          if (sessionPollState[sessionKey]?.[siteKey]) {
            sessionPollState[sessionKey][siteKey].completedResult = doneRes;
          }
          return doneRes;
        }
      } else {
        lastText = snap.last;
        stableTicks = 0;
      }
    }
    await sleep(pollIntervalMs);
  }

  return {
    ok: Boolean(lastText),
    status: sawStreaming ? "streaming" : (lastText ? "done" : "failed"),
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier,
    frontierVerified: prep.frontierVerified,
    repairedSelectors,
    reply: lastText || "",
    error: lastText ? "" : `Timed out waiting for ${siteCfg.name} reply (pageId=${tabId}): the answer started but did not finish before the deadline; the model may still be thinking in the tab.`,
  };
}

module.exports = { submitPromptViaExtension, pollJudgeViaExtension, isStrongReply, sendPromptViaExtension };
