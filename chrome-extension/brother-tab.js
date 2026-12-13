/* The one shared brother tab (ChatGPT). Every axon keeps its own chat in it and
 * takes turns: lock -> open own chat from the sidebar -> send or read -> unlock.
 * The lock lives here because all axons, whatever process or machine, reach the
 * tab through this one extension; the tab's title label shows its state.
 * Loaded by service-worker.js (importScripts) and shares its globals.
 */
const BROTHER_TAB_KEY = "axon-shared:brother";
const BROTHER_URL = "https://chatgpt.com/";
const BROTHER_HOLD_MS = 15000;   // a holder silent this long is dead
const BROTHER_OP_MS = 90000;     // upper bound of one running step
const BROTHER_IDLE_MS = 60000;   // no axon alive and unused this long: close
// A chat started in this page keeps a temporary id there until a page load. The
// page itself remembers it (data-cx-chat-<chatId>), so an extension reload cannot lose it.
let brotherLock = null;          // { owner, token, until }

const brotherHolder = () => (brotherLock && brotherLock.until > Date.now() ? brotherLock : null);

function brotherTabId() {
  const e = Object.entries(mem.ownedTabs).find(([, t]) => t.groupKey === BROTHER_TAB_KEY);
  return e ? Number(e[0]) : null;
}

async function brotherLabel() {
  const id = brotherTabId();
  if (id == null) return;
  const h = brotherHolder();
  mem.ownedTabs[String(id)].label = h ? `brother · locked by ${h.owner}` : "brother · unlocked";
  // A slow page must not hold up the lock itself.
  await Promise.race([labelTab(id), new Promise((r) => setTimeout(r, 1000))]);
}

// Every step on the shared tab shows its token; a stale one is refused.
function assertBrotherToken(token) {
  const h = brotherHolder();
  if (!h || h.token !== token) throw new Error("BROTHER_LOCK_LOST: this axon does not hold the brother tab");
  return h;
}

async function ensureBrotherTab() {
  return withUiLock(async () => {
    await loadState();
    let id = brotherTabId();
    if (id != null) {
      try {
        const t = await chrome.tabs.get(id);
        if (/^https:\/\/chatgpt\.com\//.test(t.url || t.pendingUrl || "")) return id;
        await chrome.tabs.update(id, { url: BROTHER_URL, active: false });
        return id;
      } catch { delete mem.ownedTabs[String(id)]; }
    }
    const tab = await createGroupedTab({ groupKey: BROTHER_TAB_KEY, url: BROTHER_URL, label: "brother · unlocked" });
    try { await chrome.tabs.update(tab.id, { autoDiscardable: false }); } catch { /* ignore */ }
    return tab.id;
  });
}

// Runs in the page. Only the visible chat counts: ChatGPT keeps the chats it
// showed before mounted and hidden in the same document.
async function brotherOpenInPage(chatId, loaded) {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const until = async (ms, fn) => { const end = performance.now() + ms; for (;;) { const v = fn(); if (v) return v; if (performance.now() > end) return null; await sleep(50); } };
  const visible = (el) => el && el.getBoundingClientRect().width > 4;
  const alias = document.documentElement.getAttribute("data-cx-chat-" + chatId);
  const state = () => {
    const page = document.querySelector("[data-app-shell-active-page='true']") || document;
    const urlId = (location.pathname.match(/\/c\/([0-9a-f-]{36})$/) || [])[1] || "";
    const mark = page.querySelector("[data-above-composer-conversation-id]");
    const shown = mark ? mark.getAttribute("data-above-composer-conversation-id") : null;
    return { urlId, shown, turns: [...page.querySelectorAll("[data-turn-key]")].map((t) => t.getAttribute("data-turn-key")), box: [...page.querySelectorAll("#prompt-textarea, div.ProseMirror")].some(visible) };
  };
  const right = (s) => s.box && (chatId
    ? s.urlId === chatId && (s.shown === null || s.shown.endsWith(chatId) || s.shown === alias) && s.turns.length > 0
    : location.pathname === "/" && s.turns.length === 0);
  // Right chat and settled: its messages are drawn and stopped changing.
  const settled = async (ms) => {
    const end = performance.now() + ms;
    let prev = "";
    while (performance.now() < end) {
      const s = state(), k = right(s) ? "ok" + s.turns.join() : "";
      if (k && k === prev) return true;
      prev = k;
      await sleep(120);
    }
    return false;
  };
  if ((loaded || right(state())) && await settled(loaded ? 12000 : 1500)) return { ok: true, via: "already-open" };
  if (loaded) { const s = state(); return { ok: false, reason: `address-did-not-open (url ${s.urlId === chatId}, shown ${(s.shown || "").slice(0, 10)}, turns ${s.turns.length}, box ${s.box})` }; }

  const newChat = () => [...document.querySelectorAll("#app-shell-sidebar a, #app-shell-sidebar button, [data-testid='create-new-chat-button']")]
    .find((e) => visible(e) && /^new chat/i.test((e.getAttribute("aria-label") || e.textContent || "").trim()) && !/\/c\//.test(e.getAttribute("href") || ""));
  const rows = () => document.querySelectorAll("[data-sidebar-chatgpt-conversation-key]");
  const listed = () => (chatId ? rows().length > 0 : newChat());
  if (!listed()) {
    const show = await until(10000, () => listed() || [...document.querySelectorAll("button[aria-label='Show sidebar'], button[aria-label='Open sidebar']")].find(visible));
    if (show && !listed()) show.click();
    if (!await until(8000, listed)) return { ok: false, reason: "sidebar-empty" };
  }
  if (!chatId) {
    newChat().click();
    return await settled(10000) ? { ok: true, via: "sidebar" } : { ok: false, reason: "new-chat-did-not-open" };
  }
  const link = () => document.querySelector(`[data-sidebar-chatgpt-conversation-key='chatgpt:conversation:${chatId}'] a[href], a[data-interactive-row-link][href='/c/${chatId}']`);
  // "Show more" of the chat list, not the one under Projects.
  const more = () => {
    for (let p = rows()[0]; p && p.id !== "app-shell-sidebar"; p = p.parentElement) {
      const b = [...p.querySelectorAll("button, [role='button']")].find((e) => /^show more$/i.test(e.textContent.trim()));
      if (b) return b;
    }
    return null;
  };
  let pages = 0;
  for (; !link() && pages < 6; pages++) {
    const b = more(), n = rows().length;
    if (!b) break;
    b.click();
    if (!await until(3000, () => rows().length > n)) break;
  }
  const a = link();
  if (!a) return { ok: false, reason: "not-in-sidebar", listed: rows().length };
  a.click();
  return await settled(12000) ? { ok: true, via: "sidebar", pages } : { ok: false, reason: "chat-did-not-open" };
}

async function brotherOpen(tabId, chatId) {
  const run = async (loaded) => {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, args: [chatId, loaded], func: brotherOpenInPage });
    return r?.result || { ok: false, reason: "no-result" };
  };
  const first = await run(false);
  if (first.ok) return first;
  // The sidebar could not do it (chat too old for the list, layout changed):
  // load the address, and let the same check prove it is the right chat.
  await chrome.tabs.update(tabId, { url: BROTHER_URL + (chatId ? "c/" + chatId : ""), active: false });
  await waitForTabCompleteOld(tabId, 15000, true);
  await wakeBackgroundPage(tabId);
  const second = await run(true);
  return second.ok ? { ...second, via: "url", sidebar: first.reason } : { ok: false, reason: `${first.reason}, then ${second.reason}` };
}

// JS expressions for CDP: the visible chat's root, and "are we still in our chat".
const BROTHER_PAGE = `(document.querySelector("[data-app-shell-active-page='true']")||document)`;
const brotherGuard = (chatId) => chatId
  ? `(location.pathname==="/c/${chatId}"&&(m=>!m||m.getAttribute("data-above-composer-conversation-id").endsWith("${chatId}")||m.getAttribute("data-above-composer-conversation-id")===document.documentElement.getAttribute("data-cx-chat-${chatId}"))(${BROTHER_PAGE}.querySelector("[data-above-composer-conversation-id]")))`
  : `(location.pathname==="/"&&!${BROTHER_PAGE}.querySelector("[data-turn-key]"))`;

async function brotherSend(tab, params, chatId) {
  const look = async () => (await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `({id:(location.pathname.match(/\\/c\\/([0-9a-f]{8}-[0-9a-f-]{27})$/)||[])[1]||"",shown:${BROTHER_PAGE}.querySelector("[data-above-composer-conversation-id]")?.getAttribute("data-above-composer-conversation-id")||"",keys:[...${BROTHER_PAGE}.querySelectorAll("[data-turn-key]")].map(t=>t.getAttribute("data-turn-key"))})` }))?.result?.value || { id: "", keys: [] };
  const before = new Set((await look()).keys);
  const r = await trustedSubmit(tab, { cfg: params.cfg, text: params.text, guard: brotherGuard(chatId) });
  // A new chat gets its address right after the click, which can look like "chat-changed".
  if (!r.ok && !(r.why === "chat-changed" && r.clicks)) return { ok: false, reason: r.why, sent: false };
  // Our question's own id (and, in a new chat, the chat's) is how the answer is found later.
  let now = { id: "", keys: [] }, key = "";
  for (let i = 0; i < (chatId ? 100 : 200); i++) {
    now = await look();
    key = now.keys.filter((k) => !before.has(k)).pop() || "";
    if (chatId && now.id !== chatId) return { ok: false, reason: "chat-changed-after-send", sent: true };
    if (key && now.id) break;
    await new Promise((res) => setTimeout(res, 200));
  }
  if (now.id && key && now.shown) await cdp(tab.id, "Runtime.evaluate", { expression: `document.documentElement.setAttribute("data-cx-chat-${now.id}",${JSON.stringify(now.shown)})` });
  return { ok: Boolean(now.id && key), reason: !now.id ? "no-chat-id" : key ? "" : "question-not-shown", sent: true, chatId: now.id, turnKey: key, ms: r.ms };
}

async function handleBrotherCommand(cmd, params) {
  if (cmd === "brother_warm") return { tabId: await ensureBrotherTab() };

  if (cmd === "brother_lock") {
    const owner = String(params.owner || "");
    if (!owner) throw new Error("brother_lock: owner required");
    const held = brotherHolder();
    if (held) return { ok: false, holder: held.owner };
    // Taken before the first await, so two axons can never both get it.
    const mine = brotherLock = { owner, token: crypto.randomUUID(), until: Date.now() + 2 * BROTHER_HOLD_MS };
    const drop = () => { if (brotherLock === mine) brotherLock = null; };
    try {
      await loadState();
      if (params.onlyIfOn) {
        const id = brotherTabId();
        const t = id == null ? null : await chrome.tabs.get(id).catch(() => null);
        if (!t || !(t.url || "").endsWith("/c/" + params.onlyIfOn)) { drop(); return { ok: false, holder: "", moved: true }; }
      }
      const tabId = await ensureBrotherTab();
      touchTab(tabId);
      await brotherLabel();
      mine.until = Date.now() + BROTHER_HOLD_MS;
      return { ok: true, token: mine.token, tabId };
    } catch (e) { drop(); throw e; }
  }

  if (cmd === "brother_unlock") {
    if (brotherLock && brotherLock.token === params.token) { brotherLock = null; await brotherLabel(); return { ok: true }; }
    return { ok: false };
  }

  if (cmd === "brother_step") {
    const lock = assertBrotherToken(params.token);
    const tabId = brotherTabId();
    if (tabId == null) throw new Error("brother tab was closed");
    const chatId = String(params.chatId || "");
    if (chatId && !/^[0-9a-f-]{36}$/.test(chatId)) throw new Error("brother_step: bad chat id");
    lock.until = Date.now() + BROTHER_OP_MS;
    try {
      const tab = await chrome.tabs.get(tabId);
      touchTab(tabId);
      return await withKeyLock("tab:" + tabId, async () => {
        await wakeBackgroundPage(tabId);
        if (params.op === "open") { await waitForTabCompleteOld(tabId, 15000, false); return brotherOpen(tabId, chatId); }
        if (params.op === "send") return brotherSend(tab, params, chatId);
        throw new Error("brother_step: unknown op " + params.op);
      });
    } finally { lock.until = Date.now() + BROTHER_HOLD_MS; }
  }
  throw new Error(`Unknown extension command: ${cmd}`);
}

// A dead holder's label is corrected, and the tab goes when no axon is left.
async function sweepBrotherTab() {
  await loadState();
  const id = brotherTabId();
  if (id == null || brotherHolder()) return;
  if (brotherLock) { brotherLock = null; }
  const t = mem.ownedTabs[String(id)];
  if (!/unlocked$/.test(t.label || "")) await brotherLabel();
  if (!Object.keys(leases).length && Date.now() - Math.max(tabUsed[id] || 0, t.used || 0, t.createdAt || 0) > BROTHER_IDLE_MS) {
    try { await safeRemove(id); } catch { /* gone */ }
    delete mem.ownedTabs[String(id)];
    await saveState();
  }
}
