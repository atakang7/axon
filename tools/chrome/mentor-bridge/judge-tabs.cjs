// The judge tabs this session owns: opening, warming, injecting a prompt, closing.

"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const {
  BROTHER_KEY,
  BROTHER_TITLE,
  COUNCIL_KEY,
  COUNCIL_TITLE,
  SESSION_TAG,
  brotherThreadKey,
  tabLabel,
} = require("./session.cjs");
const { BROTHER_PATH, THREADS_PATH } = require("./paths.cjs");
const { sleep, trace } = require("./trace.cjs");
const { callExtension, ensureHubRunning } = require("./hub-client.cjs");
const { startLease, stopLease } = require("./lease.cjs");
const { loadBoxes, saveBoxes } = require("./judge-sites.cjs");
const {
  attachImagesToJudge,
  backfireRepair,
  mentorAction,
  verifyAndLockFrontierTier,
} = require("./judge-page.cjs");

// In-memory session URL & active tab maps ONLY for explicit continue_thread=true or poll follow-ups.
// Never persisted to disk so fresh calls never reopen stale old chats!
const sessionLastUrls = {};
const sessionActiveTabs = {};
const sessionPollState = {};
const brotherTabIds = new Set();
const councilTabIds = new Set();

try { if (fs.existsSync(THREADS_PATH)) fs.unlinkSync(THREADS_PATH); } catch { /* ignore */ }

const PREWARM = process.env.AXON_PREWARM !== "0";

// Ownership (RAII): every tab belongs to this axon session and dies with it.
//   brother: sticky, 1 session = 1 chat = 1 tab
//   council: one-shot, used once then closed, a fresh spare warms behind it
// Warm = tab open, composer mounted, tier checked; an ask on a warm tab goes
// straight to inject. No warm-up message: its ACK cost a model round trip
// (4-17 s), and an early ask raced it into the same chat and got "ACK" back.
const warmPromises = {}; // "brother:chatgpt" -> Promise<tabId|null>
const warmState = {};    // same key -> { tabId, tier, used }
const closedTabs = new Set();
const metrics = [];      // { role, site, warm, sentMs } per ask: call start -> prompt injected

const roleOf = (opts) => (opts.brother ? "brother" : "council");

// A council tab is done after its answer: close it and warm the next spare.
async function closeJudgeTab(tabId, siteKey, sessionKey, opts = {}) {
  if (tabId == null || opts.brother || brotherTabIds.has(tabId)) return;
  for (const m of Object.values(sessionActiveTabs)) for (const [s, id] of Object.entries(m || {})) if (id === tabId) delete m[s];
  const extCall = opts.callExtension || callExtension;
  const k = `council:${siteKey}`;
  if (warmState[k]?.tabId === tabId) { delete warmState[k]; delete warmPromises[k]; }
  councilTabIds.delete(tabId);
  await extCall("close_page", { groupKey: opts.groupKey || COUNCIL_KEY, pageId: tabId }, 5000).catch(() => {});
  if (PREWARM && !opts.callExtension && warmStarted) warmJudge(siteKey, "council");
}

function brotherSavedUrl(siteKey) {
  let url = sessionLastUrls[brotherThreadKey()]?.[siteKey] || "";
  if (!url) { try { url = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8"))[brotherThreadKey()] || ""; } catch { /* none yet */ } }
  return url;
}

function warmJudge(siteKey, role) {
  if (role !== "brother") return Promise.resolve(null); // only brother is prewarmed; council opens on demand
  const k = `${role}:${siteKey}`;
  if (warmPromises[k]) return warmPromises[k];
  if (!loadBoxes().sites[siteKey]) return Promise.resolve(null);
  const brother = role === "brother";
  warmPromises[k] = (async () => {
    const t0 = Date.now();
    const url = brother ? brotherSavedUrl(siteKey) : "";
    const sessionKey = brother ? brotherThreadKey() : (process.env.AXON_SESSION_KEY || process.cwd()) + "#warm";
    if (brother && url) {
      sessionLastUrls[sessionKey] = sessionLastUrls[sessionKey] || {};
      sessionLastUrls[sessionKey][siteKey] = url;
    }
    const r = await prepareAndInjectJudge(siteKey, "", sessionKey, {
      warming: true,
      brother,
      groupKey: brother ? BROTHER_KEY : COUNCIL_KEY,
      groupTitle: brother ? BROTHER_TITLE : COUNCIL_TITLE,
      groupColor: brother ? "blue" : "purple",
      continueThread: brother && Boolean(url),
    });
    if (!r?.ok || r.tabId == null) {
      // never leave a half-open tab behind: close it before the retry opens a new one
      if (r?.tabId != null) {
        brotherTabIds.delete(r.tabId); councilTabIds.delete(r.tabId);
        await callExtension("close_page", { groupKey: brother ? BROTHER_KEY : COUNCIL_KEY, pageId: r.tabId }, 5000).catch(() => {});
      }
      throw new Error(r?.error || "tab not ready");
    }
    if (brother) {
      brotherTabIds.add(r.tabId);
      const now = sessionLastUrls[sessionKey]?.[siteKey];
      if (now && now !== url) { try { const saved = (() => { try { return JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8")); } catch { return {}; } })(); saved[sessionKey] = now; fs.writeFileSync(BROTHER_PATH, JSON.stringify(saved, null, 2) + "\n"); } catch { /* best effort */ } }
    } else councilTabIds.add(r.tabId);
    warmState[k] = { tabId: r.tabId, tier: r.tier || "", used: false };
    trace(`prewarm ${k} tab=${r.tabId} ${Date.now() - t0}ms`);
    kickWatch();
    return r.tabId;
  })().catch((e) => {
    trace(`prewarm ${k} failed: ${e.message}`);
    // retry in 5 s (tab strip busy, hub hiccup)
    setTimeout(() => { if (warmPromises[k] && !warmState[k]) { delete warmPromises[k]; if (warmStarted) warmJudge(siteKey, role); } }, 5000).unref?.();
    return null;
  });
  return warmPromises[k];
}

let warmStarted = false;
let warmBoot = null; // the start-up warm-up; an ask that beats it waits, never races it

function bootPrewarm() {
  if (PREWARM) warmBoot = prewarmAll().catch(() => {});
}

async function prewarmAll() {
  const st = await ensureHubRunning().catch(() => null);
  if (!st || !st.extensionConnected) return;
  warmStarted = true;
  startLease();
  const site = process.env.MENTOR_BROTHER || "chatgpt";
  if (site === "chatgpt") await callExtension("brother_warm", {}, 25000); // the one shared tab
  else await warmJudge(site, "brother");
}

async function releaseAll() {
  // shutting down: stop the close watcher and warm-ups so released tabs are not reopened
  warmStarted = false; watchGen++; stopLease();
  if (process.env.AXON_AGENT_ID) return callExtension("lease", { owner: SESSION_TAG, release: true }, 3000).catch(() => {});
  const toClose = [...new Set([...councilTabIds, ...brotherTabIds])];
  return Promise.all(toClose.map((pageId) => callExtension("close_page", { groupKey: COUNCIL_KEY, pageId }, 2500).catch(() => {})));
}

// Close events: the extension pushes a closed warm tab through a long poll;
// it is reopened at once (brother at its own chat, council as a new spare).
let watchGen = 0;

function kickWatch() {
  const gen = ++watchGen;
  (async () => {
    while (gen === watchGen) {
      const ids = Object.values(warmState).map((w) => w.tabId).filter((id) => id != null);
      if (!ids.length) return;
      const r = await callExtension("wait_tabs_closed", { tabIds: ids, timeoutMs: 20000 }, 26000).catch(() => null);
      if (!r) { await sleep(1000); continue; }
      for (const id of r.closed || []) {
        closedTabs.add(id);
        const k = Object.keys(warmState).find((key) => warmState[key].tabId === id);
        if (!k) continue;
        delete warmState[k]; delete warmPromises[k];
        brotherTabIds.delete(id); councilTabIds.delete(id);
        const [role, site] = k.split(":");
        if (!warmStarted) continue;
        trace(`warm tab closed ${k} tab=${id}: reopening`);
        warmJudge(site, role);
      }
    }
  })();
}

async function prepareAndInjectJudge(siteKey, promptText, sessionKey, opts = {}) {
  const boxes = loadBoxes();
  const siteCfg = boxes.sites[siteKey];
  if (!siteCfg) throw new Error(`Unknown mentor site: ${siteKey}`);

  const extCall = opts.callExtension || callExtension;
  // A call made while the agent is still warming up waits for that tab; a warm
  // tab skips open, mount and tier checks and goes straight to inject.
  const wk = `${roleOf(opts)}:${siteKey}`;
  let warm = null;
  if (!opts.callExtension && !opts.warming) {
    if (opts.brother) await warmBoot;
    if (!warmPromises[wk] && warmStarted) warmJudge(siteKey, roleOf(opts));
    await warmPromises[wk];
    const ws = warmState[wk];
    if (ws && !ws.used && !closedTabs.has(ws.tabId) && (opts.brother || !opts.continueThread)) { warm = ws; if (!opts.brother) ws.used = true; }
  }
  if (warm) return injectInto(warm.tabId, siteKey, promptText, sessionKey, { ...opts, __warm: true }, boxes, extCall, { hasComposer: true, badge: warm.tier }, { badge: warm.tier, frontier: true, switched: false }, []);
  const continueThread = Boolean(opts.continueThread);
  const savedUrl = continueThread ? (sessionLastUrls[sessionKey]?.[siteKey] || "") : "";
  const tabInfo = await extCall("mentor_ensure_tab", {
    mentorGroupKey: opts.groupKey || COUNCIL_KEY,
    groupTitle: opts.groupTitle || COUNCIL_TITLE,
    groupColor: opts.groupColor || "purple",
    tabLabel: tabLabel(opts.brother ? "brother" : "council"),
    hostMatch: siteCfg.host,
    targetUrl: savedUrl || siteCfg.newUrl,
    reuseThreadUrl: savedUrl,
    // A thread this process never started is someone else's (an old task's
    // drift checks): continuing it made brother answer "ON_TRACK" to a new
    // request. No saved URL means a fresh chat.
    newThread: !continueThread || !savedUrl,
    clickNewChat: true,
    focusTab: Boolean(opts.focusTab),
  }, 25000);

  trace("ensure_tab done " + siteKey);
  // New chat on a tab already on the site: click the memorized "New chat"
  // element (no page load). Not found or no effect: rediscover it once, then
  // fall back to loading the new-chat URL.
  if (tabInfo.needsNewChat) {
    let nc = await mentorAction(tabInfo.tabId, "new_chat", siteCfg, "", false, 10000, extCall).catch(() => null);
    if (!nc?.ok) {
      const repaired = await backfireRepair(tabInfo.tabId, siteKey, boxes, extCall).catch(() => []);
      if (repaired.includes("newChat")) nc = await mentorAction(tabInfo.tabId, "new_chat", boxes.sites[siteKey], "", false, 10000, extCall).catch(() => null);
    }
    trace(`new chat click ${siteKey}: ${nc?.ok ? "ok" : (nc?.reason || "failed") + " -> navigate"}`);
    if (!nc?.ok) {
      await extCall("mentor_ensure_tab", { mentorGroupKey: opts.groupKey || COUNCIL_KEY, groupTitle: opts.groupTitle || COUNCIL_TITLE, groupColor: opts.groupColor || "purple", tabLabel: tabLabel(opts.brother ? "brother" : "council"), hostMatch: siteCfg.host, targetUrl: siteCfg.newUrl, newThread: true, forceNavigate: true, focusTab: false }, 25000);
    }
  }
  const tabId = tabInfo.tabId;
  if (!opts.warming && warmState[wk]?.tabId === tabId && !opts.brother) { delete warmState[wk]; delete warmPromises[wk]; }
  sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
  sessionActiveTabs[sessionKey][siteKey] = tabId;
  if (tabId != null) {
    if (opts.brother) brotherTabIds.add(tabId);
    else councilTabIds.add(tabId);
  }

  // Wait up to 8s for SPA hydration (Claude ProseMirror / Gemini Quill / ChatGPT composer mount)
  let st = null;
  const mountDeadline = Date.now() + (opts.warming ? 25000 : 8000);
  while (Date.now() < mountDeadline) {
    st = await mentorAction(tabId, "status", siteCfg, "", false, 45000, extCall);
    if (st?.hasComposer || st?.loginGate) break;
    await sleep(150);
  }
  trace("composer ready " + siteKey);
  let backfired = [];
  if (!st?.hasComposer && !st?.loginGate) {
    backfired = await backfireRepair(tabId, siteKey, boxes, extCall);
    st = await mentorAction(tabId, "status", boxes.sites[siteKey], "", false, 45000, extCall);
  }

  if (!st?.hasComposer) {
    return {
      ok: false,
      status: "failed",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      url: st?.url || "",
      error: `${siteCfg.name} composer not ready or sign-in needed (pageId=${tabId}, url=${st?.url || tabInfo.url}): the input box never appeared. Usually a sign-in page, a captcha or an error page; the user has to open the tab and fix it.`,
    };
  }

  const tier = opts.skipTierLock
    ? { badge: st.badge || siteCfg.name, frontier: true, switched: false }
    : await verifyAndLockFrontierTier(tabId, boxes.sites[siteKey], st.badge || "", extCall);
  trace("tier locked " + siteKey);
  if (opts.warming) return { ok: true, tabId, tier: tier.badge };
  return injectInto(tabId, siteKey, promptText, sessionKey, opts, boxes, extCall, st, tier, backfired);
}

async function injectInto(tabId, siteKey, promptText, sessionKey, opts, boxes, extCall, st, tier, backfired) {
  const siteCfg = boxes.sites[siteKey];
  sessionActiveTabs[sessionKey] = sessionActiveTabs[sessionKey] || {};
  sessionActiveTabs[sessionKey][siteKey] = tabId;
  const imageNotes = opts.images?.length ? await attachImagesToJudge(tabId, opts.images, opts, extCall, boxes.sites[siteKey]) : [];
  if (imageNotes.length) { try { fs.appendFileSync(path.join(os.tmpdir(), "axon-council.log"), `${new Date().toISOString()} ${siteKey} image attach: ${imageNotes.join("; ")}
`); } catch {} }
  const beforePoll = await mentorAction(tabId, "poll", boxes.sites[siteKey], "", false, 45000, extCall);
  const prevCount = beforePoll?.count ?? (st.turnCount || 0);
  const prevLastText = beforePoll?.last || "";
  const prevAsks = beforePoll?.asks ?? 0;

  trace("before-poll done " + siteKey);
  let injected = await mentorAction(tabId, "inject", boxes.sites[siteKey], promptText, Boolean(opts.focusTab), 45000, extCall);
  trace("inject " + siteKey + " " + JSON.stringify(injected).slice(0, 300));
  if (!injected?.ok) {
    const extraRepaired = await backfireRepair(tabId, siteKey, boxes, extCall);
    for (const r of extraRepaired) {
      if (!backfired.includes(r)) backfired.push(r);
    }
    const prevMethod = boxes.sites[siteKey].preferredInjectMethod || "insertText";
    boxes.sites[siteKey].preferredInjectMethod = prevMethod === "paste" ? "insertText" : "paste";
    injected = await mentorAction(tabId, "inject", boxes.sites[siteKey], promptText, Boolean(opts.focusTab), 45000, extCall);
    if (injected?.ok) {
      saveBoxes(boxes);
    }
  }
  if (!injected?.ok) {
    return {
      ok: false,
      status: "failed",
      site: siteKey,
      siteName: siteCfg.name,
      tabId,
      tier: tier.badge,
      frontierVerified: tier.frontier,
      repairedSelectors: backfired,
      error: `Failed to submit prompt on ${siteCfg.name} (${injected?.reason || "inject-failed"}${injected?.method ? ", method=" + injected.method + ", input=" + injected.inputMethod + ", left=" + injected.remainingLen : ""}${injected?.cdpError ? ", cdpError=" + injected.cdpError : ""}, pageId=${tabId})`,
    };
  }

  if (opts.callStartMs && !opts.warming) metrics.push({ role: roleOf(opts), site: siteKey, warm: Boolean(opts.__warm), sentMs: Date.now() - opts.callStartMs });
  // Persist winning input method (insertText vs paste/paste-chip) so future calls hit it on attempt #1!
  const winningMethod = injected.inputMethod === "paste" || injected.inputMethod === "paste-chip"
    ? "paste"
    : injected.inputMethod === "insertText"
      ? "insertText"
      : "";
  if (winningMethod && boxes.sites[siteKey].preferredInjectMethod !== winningMethod) {
    boxes.sites[siteKey].preferredInjectMethod = winningMethod;
    saveBoxes(boxes);
  }

  const promptAnchor = String(promptText || "").trim().slice(-60);
  sessionPollState[sessionKey] = sessionPollState[sessionKey] || {};
  sessionPollState[sessionKey][siteKey] = {
    tabId,
    prevCount,
    prevLastText,
    promptAnchor,
    tier,
    repairedSelectors: backfired,
    completedResult: null,
  };

  return {
    ok: true,
    status: "submitted",
    site: siteKey,
    siteName: siteCfg.name,
    tabId,
    tier: tier.badge,
    tierUpgraded: tier.switched,
    frontierVerified: tier.frontier,
    repairedSelectors: backfired,
    prevCount,
    prevLastText,
    prevAsks,
    promptAnchor,
    siteCfg: boxes.sites[siteKey],
  };
}

module.exports = {
  closeJudgeTab,
  bootPrewarm,
  prewarmAll,
  releaseAll,
  prepareAndInjectJudge,
  sessionLastUrls,
  sessionActiveTabs,
  sessionPollState,
  warmPromises,
  warmState,
  closedTabs,
  metrics,
};
