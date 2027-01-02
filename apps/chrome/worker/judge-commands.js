// mentor_ensure_tab and mentor_action: open a judge tab and run one operation on its
// page, in the background, without activating it.

async function ensureJudgeTab(params) {
  return await withUiLock(async () => {
    const mGroupKey = params.mentorGroupKey || "axon-council";
    const mTitle = params.groupTitle || "Axon · Council";
    const mColor = params.groupColor || "purple";
    const mLabel = params.tabLabel || "";
    const groupTabs = await listGroupTabs(mGroupKey, false);

    // At most ONE tab per AI host per owner. Only this owner's tabs: all
    // sessions share one Chrome group, so another host match is someone else's.
    let tab = null;
    if (params.hostMatch) {
      const matches = groupTabs
        .filter((t) => (t.url || "").includes(params.hostMatch));
      if (matches.length > 0) {
        tab = matches[0];
        for (const extra of matches.slice(1)) {
          delete mem.ownedTabs[String(extra.id)];
          try { await safeRemove(extra.id); } catch { /* ignore */ }
        }
        await saveState();
      }
    }

    const isAlreadyFreshHome = (currentUrl, freshUrl) => {
      if (!currentUrl || !freshUrl) return false;
      const cleanCur = currentUrl.split("?")[0].replace(/\/$/, "");
      const cleanFresh = freshUrl.split("?")[0].replace(/\/$/, "");
      return cleanCur === cleanFresh;
    };

    let didNavigate = false;
    let needsNewChat = false;
    if (!tab) {
      const cw = await ensureDedicatedCouncilWindow(null, params.targetUrl);
      if (cw.createdTab) {
        tab = cw.createdTab;
        await putTabInGroup(tab.id, mGroupKey, mTitle, mColor, false, mLabel);
        mem.selectedTab[mGroupKey] = tab.id;
        mem.selectedTab.__last = tab.id;
        await saveState();
      } else {
        tab = await createGroupedTab({
          groupKey: mGroupKey,
          groupTitle: mTitle,
          groupColor: mColor,
          label: mLabel,
          url: params.targetUrl,
          active: false,
          collapsed: false,
          windowId: cw.windowId,
        });
      }
      didNavigate = true;
    } else {
      const cw = await ensureDedicatedCouncilWindow(tab, params.targetUrl);
      if (tab.windowId !== cw.windowId) {
        await putTabInGroup(tab.id, mGroupKey, mTitle, mColor, false, mLabel);
      } else if (mLabel && mem.ownedTabs[String(tab.id)] && mem.ownedTabs[String(tab.id)].label !== mLabel) {
        mem.ownedTabs[String(tab.id)].label = mLabel;
        await saveState();
        labelTab(tab.id);
      }
      // A prewarmed tab already on the new-chat page needs no reload.
      if (params.newThread && isAlreadyFreshHome(tab.url, params.targetUrl)) {
        // warm: keep it
      } else if (params.newThread && params.clickNewChat && params.hostMatch && (tab.url || "").includes(params.hostMatch) && !params.forceNavigate) {
        // same site: the bridge clicks the site's own "New chat" (no page load)
        needsNewChat = true;
      } else if (params.newThread) {
        await chrome.tabs.update(tab.id, { url: params.targetUrl, active: false });
        didNavigate = true;
      } else if (params.reuseThreadUrl && !(tab.url || "").startsWith(params.reuseThreadUrl.split("?")[0])) {
        await chrome.tabs.update(tab.id, { url: params.reuseThreadUrl, active: false });
        didNavigate = true;
      }
    }
    try { await chrome.tabs.update(tab.id, { autoDiscardable: false }); } catch { /* ignore */ }
    return { tabId: tab.id, didNavigate, needsNewChat };
  }).then(async ({ tabId, didNavigate, needsNewChat }) => withKeyLock("tab:" + tabId, async () => {
    await waitForLoadEvent(tabId, 15000, didNavigate); // the caller waits for the composer itself
    await wakeBackgroundPage(tabId);
    const updated = await chrome.tabs.get(tabId);
    return { tabId: updated.id, url: updated.url, title: updated.title || "", navigated: didNavigate, needsNewChat: Boolean(needsNewChat) };
  }));
}

// Trusted (CDP) prompt submit: focus composer, replace text via Input.insertText, real mouse click on send.
// Gemini rejects/errs on synthetic input, so it uses this as its primary path.
async function typeKeys(tabId, text) {
  text = text.replace(/\r\n?/g, "\n");
  // Real keystrokes only for a few chars at the start and end (what the site
  // checks for), the bulk in one trusted insert: any prompt lands in ~0.2 s.
  if (text.length > 16) {
    await typeKeys(tabId, text.slice(0, 8));
    await cdp(tabId, "Input.insertText", { text: text.slice(8, -4) });
    return typeKeys(tabId, text.slice(-4));
  }
  const pending = [];
  for (const ch of text) {
    const ev = ch === "\n"
      ? { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13, modifiers: 8, text: "\r", unmodifiedText: "\r" }
      : { key: ch, text: ch, unmodifiedText: ch };
    pending.push(cdp(tabId, "Input.dispatchKeyEvent", { type: "keyDown", ...ev }));
    pending.push(cdp(tabId, "Input.dispatchKeyEvent", { type: "keyUp", key: ev.key, code: ev.code, windowsVirtualKeyCode: ev.windowsVirtualKeyCode, modifiers: ev.modifiers || 0 }));
    if (pending.length >= 80) await Promise.all(pending.splice(0));
  }
  await Promise.all(pending);
}

async function trustedSubmit(tab, params) {
  const sendSel = params.cfg?.sendButton || params.cfg?.send || "button[aria-label*=Send i],button.send-button,button[data-testid=send-button]";
  const compSel = params.cfg?.composer || "[contenteditable=true]";
  const t0 = Date.now();
  // ChatGPT keeps earlier chats mounted but hidden: only the visible one may be typed into.
  const page = `(document.querySelector("[data-app-shell-active-page='true']")||document)`;
  const guard = params.guard || "true"; // false = another chat is open now: stop
  const ev = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `(()=>{if(!${guard})return null;const c=${page}.querySelector(${JSON.stringify(compSel)});if(!c)return null;c.focus();document.execCommand("selectAll");return 1})()` });
  if (!ev?.result?.value) return { ok: false, why: "no-composer" };
  const tFocus = Date.now();
  // Real keystrokes like Claude in Chrome: Gemini rejects a prompt pasted with no key events.
  if (params.text) await typeKeys(tab.id, String(params.text));
  const tTyped = Date.now();
  await new Promise((r) => setTimeout(r, 120));
  const lenExpr = `(()=>{const c=${page}.querySelector(${JSON.stringify(compSel)});return c?(c.innerText||c.value||"").trim().length:-1})()`;
  const btnExpr = `(()=>{if(!${guard})return "moved";const all=[...${page}.querySelectorAll(${JSON.stringify(sendSel)})].filter(x=>x.offsetParent);const b=all.find(x=>!x.disabled);if(!b)return all.length&&${Boolean(params.guard)}?"wait":null;const r=b.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`;
  let clicks = 0, method = "";
  // send, then check every 100 ms; if the composer has not cleared after 500 ms, send again
  for (let k = 0; k < 120; k++) {
    if (k % 5 === 0) {
      const bv = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: btnExpr });
      const pt = bv?.result?.value;
      if (pt === "moved") return { ok: false, why: "chat-changed", clicks };
      if (pt === "wait") { await new Promise((r) => setTimeout(r, 100)); continue; } // an image is still uploading
      if (pt) { for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) await cdp(tab.id, "Input.dispatchMouseEvent", { type, x: pt.x, y: pt.y, button: "left", clickCount: 1 }); method = "cdp-click"; }
      else { const key = { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }; for (const type of ["rawKeyDown", "char", "keyUp"]) await cdp(tab.id, "Input.dispatchKeyEvent", { type, ...key, ...(type === "char" ? { text: String.fromCharCode(13) } : {}) }); method = "cdp-enter"; }
      clicks++;
    }
    await new Promise((r) => setTimeout(r, 100));
    const lv = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: lenExpr });
    if (lv?.result?.value === 0) return { ok: true, method: `${method}x${clicks}`, ms: { focus: tFocus - t0, type: tTyped - tFocus, send: Date.now() - tTyped } };
  }
  const lf = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: lenExpr }).catch(() => null);
  return { ok: false, why: "not-cleared", len: lf?.result?.value, clicks };
}

// Real keystrokes for sites that ignore synthetic input (Gemini) or send a stale saved draft (ChatGPT).
const NEEDS_REAL_KEYS = /gemini\.google\.com|chatgpt\.com/;

async function submitWithRealKeys(tab, params, wakeMs) {
  let lastWhy = "";
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      if (attempt) {
        await cdp(tab.id, "Page.navigate", { url: params.cfg?.newUrl || "https://gemini.google.com/app" });
        for (let k = 0; k < 40; k++) { await new Promise((r) => setTimeout(r, 250)); const c = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `!!document.querySelector(${JSON.stringify(params.cfg?.composer || "[contenteditable=true]")})&&document.readyState==="complete"` }); if (c?.result?.value) break; }
        await new Promise((r) => setTimeout(r, 800));
      }
      const t = await trustedSubmit(tab, params);
      if (t.ok) return { result: { ok: true, method: t.method + (attempt ? "+reload" : ""), inputMethod: "cdp", ms: { wake: wakeMs, ...t.ms } } };
      lastWhy = `${t.why} len=${t.len} clicks=${t.clicks}`;
    } catch (e) { lastWhy = String(e?.message || e); }
  }
  return { result: { ok: false, reason: "send-not-submitted", method: "cdp-trusted", inputMethod: "cdp", cdpError: lastWhy } };
}

// Runs inside the page, in its own world.
function readEditorTexts() {
  return [...document.querySelectorAll(".cm-content")].map((el) => {
    const v = el.cmTile?.view || el.cmTile?.root?.view || el.cmView?.view || el.cmView?.rootView?.view;
    const doc = v?.state?.doc;
    return doc ? doc.toString() : null;
  });
}

// ChatGPT shows code in CodeMirror, which draws only the lines on screen. The whole text lives in the
// editor's document, reachable from the page's own world; one entry per .cm-content, in page order.
async function editorTexts(tabId) {
  try {
    const [res] = await chrome.scripting.executeScript({ target: { tabId }, world: "MAIN", func: readEditorTexts });
    return res?.result || [];
  } catch { return []; /* fall back to the drawn lines */ }
}

async function runOnJudgePage(tabId, op, params) {
  if (!Object.hasOwn(judgeOperations, op)) return null;
  const cfg = params.cfg || {};
  const codes = op === "poll" ? await editorTexts(tabId) : [];
  await chrome.scripting.executeScript({ target: { tabId }, args: [cfg, codes], func: defineJudgeTools });
  const [res] = await chrome.scripting.executeScript({ target: { tabId }, args: [cfg, params.text || ""], func: judgeOperations[op] });
  return res ? res.result : null;
}

// The page refused the synthetic send: type the prompt and send it with trusted input.
async function resendWithTrustedInput(tab, params, out) {
  try {
    const sendSel = params.cfg?.sendButton || params.cfg?.send || "button[aria-label*=Send i],button.send-button,button[data-testid=send-button]";
    const ev = await cdp(tab.id, "Runtime.evaluate", { returnByValue: true, expression: `(()=>{const c=document.querySelector(${JSON.stringify(params.cfg?.composer || "[contenteditable=true]")});c&&c.focus();document.execCommand("selectAll");const b=[...document.querySelectorAll(${JSON.stringify(sendSel)})].find(x=>x.offsetParent);if(!b)return null;const r=b.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()` });
    const pt = ev?.result?.value;
    if (params.text) await cdp(tab.id, "Input.insertText", { text: String(params.text) });
    await new Promise((r) => setTimeout(r, 300));
    if (pt) for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) await cdp(tab.id, "Input.dispatchMouseEvent", { type, x: pt.x, y: pt.y, button: "left", clickCount: 1 });
    await new Promise((r) => setTimeout(r, 400));
    const key = { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 };
    if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "rawKeyDown", ...key });
    if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "char", text: String.fromCharCode(13), ...key });
    if (!pt) await cdp(tab.id, "Input.dispatchKeyEvent", { type: "keyUp", ...key });
    for (let k = 0; k < 40; k++) {
      await new Promise((r) => setTimeout(r, 200));
      const [chk] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, args: [params.cfg?.composer || ""], func: (sel) => { const c = sel && document.querySelector(sel); return c ? (c.innerText || c.value || "").trim().length : -1; } });
      if (chk && chk.result === 0) { out.ok = true; delete out.reason; out.method = (out.method || "") + (pt ? "+cdp-click" : "+cdp-enter"); break; }
    }
  } catch (e) { out.cdpError = String(e?.message || e); }
}

async function runJudgeOperation(tab, op, params) {
  const startedAt = Date.now();
  if (op === "inject" || op === "poll" || op === "status") await wakeBackgroundPage(tab.id);
  const wakeMs = Date.now() - startedAt;
  if (op === "inject" && NEEDS_REAL_KEYS.test(tab.url || "")) return submitWithRealKeys(tab, params, wakeMs);
  const out = await runOnJudgePage(tab.id, op, params);
  if (op === "inject" && out?.reason === "send-not-submitted") await resendWithTrustedInput(tab, params, out);
  if (op === "status" && out && typeof out === "object") {
    try { out.windowState = (await chrome.windows.get(tab.windowId)).state; } catch { out.windowState = ""; }
  }
  return { result: out };
}

async function judgeAction(params) {
  const tab = await assertOwnedTab(Number(params.tabId));
  if (tab.id === brotherTabId()) assertBrotherToken(params.token).until = Date.now() + 2 * BROTHER_HOLD_MS;
  return withKeyLock("tab:" + tab.id, () => runJudgeOperation(tab, params.op || "", params));
}

Object.assign(commands, {
  mentor_ensure_tab: ensureJudgeTab,
  mentor_action: judgeAction,
});
