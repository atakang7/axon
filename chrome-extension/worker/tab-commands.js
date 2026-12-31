// Commands that open, list, select, navigate and close tabs.

function formatPagesBlock(tabs, selectedId) {
  if (!tabs.length) return "Pages in Axon Tab Group: (none)";
  const lines = ["Pages in Axon Tab Group:"];
  for (const t of tabs) {
    lines.push(`  pageId=${t.id}${t.id === selectedId ? " [selected]" : ""} — ${t.title || "(untitled)"} (${t.url || ""})`);
  }
  return lines.join("\n");
}

async function listPages(params, { groupKey }) {
  const tabs = await listGroupTabs(groupKey, false, true);
  return { text: formatPagesBlock(tabs, mem.selectedTab[groupKey]) };
}

async function newPage(params, { groupKey, groupTitle, groupColor }) {
  const targetUrl = params.url || "about:blank";
  const startedAt = Date.now();
  if (targetUrl !== "about:blank") {
    try { new URL(targetUrl); } catch { throw new Error(`Invalid URL: ${targetUrl}`); }
  }
  // Reuse an existing blank tab in the group instead of accumulating blanks, or create a grouped tab
  const tab = await createGroupedTab({
    groupKey,
    groupTitle,
    groupColor,
    label: params.tabLabel || "",
    url: targetUrl,
    collapsed: false,
  });
  try { await chrome.tabs.update(tab.id, { autoDiscardable: false }); } catch { /* ignore */ }
  await primeTab(tab.id);
  const settled = await settlePage(tab.id, { since: startedAt - 50, capMs: Math.min(params.timeout || 12000, 12000), blankOk: targetUrl === "about:blank" });
  await primeTab(tab.id);
  if (!settled.documentPending) await within(ensurePageTelemetry(tab.id), 1500);
  const updated = await chrome.tabs.get(tab.id);
  const tabs = await listGroupTabs(groupKey, false);
  const wr = settled.errorPage ? settled : settled.settled ? await within(waitReady(updated.id, 1500), 2000) : null;
  if (wr && wr.errorPage) {
    throw new Error(`Failed to open ${targetUrl}: page could not be reached (${wr.error || "DNS/network error"})`);
  }
  return withMedia(await withAutoSnapshot(`Opened ${updated.url} in Tab Group "${SHARED_GROUP_TITLE}" (pageId=${updated.id}).${stillLoadingNote(settled)}\n` + formatPagesBlock(tabs, updated.id), "URL ->", { pageId: updated.id }), updated.id);
}

async function selectPage(params, { groupKey }) {
  const pageId = Number(params.pageId);
  const tab = await assertOwnedTab(pageId, groupKey);
  mem.selectedTab[groupKey] = tab.id;
  mem.selectedTab.__last = tab.id;
  await saveState();
  const tabs = await listGroupTabs(groupKey, true);
  return { text: `Selected pageId=${tab.id} (${tab.url}).\n` + formatPagesBlock(tabs, tab.id) };
}

// The one command that visibly activates a tab: for pages that only work in front.
async function focusTab(params, { groupKey }) {
  const tab = params.pageId != null && params.pageId !== "" ? await assertOwnedTab(Number(params.pageId), groupKey) : await resolveTargetTab(params, groupKey);
  await chrome.tabs.update(tab.id, { active: true });
  try { await chrome.windows.update(tab.windowId, { focused: true }); } catch { /* window gone */ }
  mem.selectedTab[groupKey] = tab.id;
  mem.selectedTab.__last = tab.id;
  await saveState();
  const res = await within(
    chrome.scripting.executeScript({ target: { tabId: tab.id }, func: () => ({ visibilityState: document.visibilityState, hasFocus: document.hasFocus() }) }).catch(() => [null]),
    1500
  );
  const r = Array.isArray(res) ? res[0] : null;
  return { text: `Focused pageId=${tab.id} (${tab.url}); it is in front now${r?.result ? ` (visibility=${r.result.visibilityState}, focus=${r.result.hasFocus})` : ""}.` };
}

async function navigatePage(params, { groupKey }) {
  const navType = params.type || "url";
  if (navType === "url" && params.url && params.url !== "about:blank") {
    try { new URL(params.url); } catch { throw new Error(`Invalid URL: ${params.url}`); }
  }
  if (params.url && navType === "url" && params.pageId == null && !(await listGroupTabs(groupKey, false)).length) return handleCommand("new_page", params);
  const tab = await resolveTargetTab(params, groupKey);
  const navStart = Date.now();
  if (navType === "reload") {
    await chrome.tabs.reload(tab.id, { bypassCache: Boolean(params.ignoreCache) });
  } else if (navType === "back") {
    await stepHistory(tab.id, -1);
  } else if (navType === "forward") {
    await stepHistory(tab.id, 1);
  } else if (params.url) {
    await primeTab(tab.id);
    await chrome.tabs.update(tab.id, { url: params.url });
  }
  // back/forward can restore a cached page that keeps its old timeOrigin
  const settled = await settlePage(tab.id, { since: /back|forward/.test(navType) ? 0 : navStart - 50, capMs: Math.min(params.timeout || 12000, 12000) });
  await primeTab(tab.id);
  if (!settled.documentPending) await within(ensurePageTelemetry(tab.id), 1500);
  const updated = await chrome.tabs.get(tab.id);
  const wr = settled.errorPage ? settled : settled.settled ? await within(waitReady(updated.id, 1500), 2000) : null;
  if (wr && wr.errorPage) {
    throw new Error(`Navigation failed for ${params.url || updated.url}: page could not be reached (${wr.error || "DNS/network error"})`);
  }
  return withMedia(await withAutoSnapshot(`Navigated pageId=${updated.id} to ${updated.url} (${updated.title || ""}).${stillLoadingNote(settled)}`, "URL ->", { pageId: updated.id }), updated.id);
}

async function closePage(params, { groupKey }) {
  const pageId = params.pageId != null && params.pageId !== "" ? Number(params.pageId) : (await resolveTargetTab(params, groupKey)).id; // no pageId = the selected page
  await assertOwnedTab(pageId);
  await safeRemove(pageId);
  const tabs = await listGroupTabs(groupKey, false);
  if (tabs.length) {
    mem.selectedTab[groupKey] = tabs[tabs.length - 1].id;
    mem.selectedTab.__last = tabs[tabs.length - 1].id;
    await saveState();
  }
  return { text: `Closed pageId=${pageId}.\n` + formatPagesBlock(tabs, mem.selectedTab[groupKey]) };
}

async function readCloseLog() {
  return { log: closeLog };
}

// release_tabs: the session ended; close its tabs except the one it ended on (the reaper takes that later).
async function releaseTabs(params, { groupKey }) {
  await loadState();
  const keep = mem.selectedTab[groupKey];
  const tabs = await listGroupTabs(groupKey, false);
  let n = 0;
  for (const t of tabs) { if (!params.all && t.id === keep) continue; try { await safeRemove(t.id); n++; } catch { /* gone */ } delete mem.ownedTabs[String(t.id)]; }
  await saveState();
  return { text: `Released ${n} tab(s).` };
}

Object.assign(commands, {
  list_pages: listPages,
  new_page: newPage,
  select_page: selectPage,
  focus_tab: focusTab,
  navigate_page: navigatePage,
  close_page: closePage,
  close_log: readCloseLog,
  release_tabs: releaseTabs,
});
