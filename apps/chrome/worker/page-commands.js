// Commands that read a page: wait for text, run a script, console and network log.

// Runs inside the page.
function findTextOnPage(list) {
  const readDeep = (n) => {
    if (!n) return "";
    if (n.nodeType === Node.TEXT_NODE) return n.nodeValue || "";
    let s = n.shadowRoot ? readDeep(n.shadowRoot) + " " : "";
    for (const c of n.childNodes || []) s += readDeep(c);
    return s;
  };
  const hay = (document.title + "\n" + (document.body ? document.body.innerText : "") + "\n" + readDeep(document.body)).toLowerCase();
  return list.find((t) => hay.includes(String(t).toLowerCase())) || "";
}

async function waitForText(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const targets = (Array.isArray(params.text) ? params.text : [String(params.text || "")]).filter(Boolean);
  const tmo = Number(params.timeout) || 10000;
  const deadline = Date.now() + Math.min(tmo < 100 ? tmo * 1000 : tmo, 60000);
  while (Date.now() < deadline) {
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      args: [targets],
      func: findTextOnPage,
    });
    if (res?.result) return { text: `Found "${res.result}" on page.` };
    await new Promise((r) => setTimeout(r, 50));
  }
  throw new Error(`Timed out waiting for text: ${targets.join(", ")}`);
}

// Runs inside the page.
async function evaluateOnPage(fnSource) {
  // 1. Try native eval first (works on sites without strict Trusted Types / CSP unsafe-eval blocks)
  try {
    const evaluated = (0, eval)(`(${fnSource})`);
    const out = typeof evaluated === "function" ? await evaluated() : evaluated;
    return { ok: true, value: out === undefined ? "undefined" : (typeof out === "string" ? out : JSON.stringify(out, null, 2)) };
  } catch (firstErr) {
    // 2. Trusted-Types / CSP-safe fallback (works on gemini.google.com, docs.google.com, github.com, etc.)!
    const msg = String(firstErr && firstErr.message ? firstErr.message : firstErr);
    if (!/Trusted Type|Content Security Policy|unsafe-eval/i.test(msg)) {
      return { ok: false, error: msg };
    }
    const body = fnSource.replace(/^\(\s*\)\s*=>\s*/, "").replace(/^function\s*\(\s*\)\s*\{\s*return\s+([\s\S]*?);?\s*\}$/, "$1").trim();
    if (body === "document.title") return { ok: true, value: document.title };
    if (body === "location.href" || body === "window.location.href") return { ok: true, value: location.href };
    if (body.startsWith("document.body.innerText")) {
      const mainEl = document.querySelector("main, [role='main']") || document.body;
      const full = mainEl ? mainEl.innerText : "";
      const sliceMatch = body.match(/\.slice\((-?\d+)(?:,\s*(-?\d+))?\)/);
      const val = sliceMatch ? full.slice(Number(sliceMatch[1]), sliceMatch[2] ? Number(sliceMatch[2]) : undefined) : full.slice(-6000);
      return { ok: true, value: val };
    }
    const qsAll = body.match(/^document\.querySelectorAll\((['"`])([\s\S]+?)\1\)/);
    if (qsAll) {
      const texts = [...document.querySelectorAll(qsAll[2])].map((e) => (e.innerText || e.textContent || "").trim()).filter(Boolean);
      return { ok: true, value: JSON.stringify(texts, null, 2) };
    }
    const qsOne = body.match(/^document\.querySelector\((['"`])([\s\S]+?)\1\)/);
    if (qsOne) {
      const el = document.querySelector(qsOne[2]);
      return { ok: true, value: el ? (el.innerText || el.textContent || "").trim() : "null" };
    }
    return { ok: false, error: "evaluate_script is BLOCKED on this site (CSP/Trusted Types). Do not retry. Read with take_snapshot (selector to narrow); act with click/fill/press_key by uid or CSS selector - each reports the dialog/alert/URL change it caused." };
  }
}

async function evaluateScript(params, { groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  const expr = String(params.function || params.script || "").trim();
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    world: "MAIN",
    args: [expr],
    func: evaluateOnPage,
  });
  if (!res?.result?.ok && /BLOCKED/.test(res?.result?.error || "")) {
    // The page's CSP forbids eval; the debugger is not bound by it (as in DevTools).
    try {
      const r = await cdp(tab.id, "Runtime.evaluate", {
        expression: `(async () => { const f = (${expr}); const out = typeof f === "function" ? await f() : await f; return out === undefined ? "undefined" : (typeof out === "string" ? out : JSON.stringify(out, null, 2)); })()`,
        awaitPromise: true, returnByValue: true, userGesture: true,
      });
      if (r?.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text || "Script threw");
      return { text: String(r?.result?.value ?? "") };
    } catch (e) {
      if (!/attach|debugger|Cannot access/i.test(String(e?.message))) throw e;
    }
  }
  if (!res?.result?.ok) throw new Error(res?.result?.error || "Script execution failed");
  return { text: res.result.value };
}

// Runs inside the page.
function readPageLog(which) {
  const tel = window.__axonTelemetry || { logs: [], requests: [] };
  if (which === "list_console_messages") {
    return tel.logs.length
      ? tel.logs.map((l) => `[${l.level}] ${l.text}`).join("\n")
      : "No console messages captured on this tab.";
  }
  const perf = performance.getEntriesByType("resource").slice(-40).map((r) => `GET ${r.name.slice(0, 200)} (${Math.round(r.duration)}ms)`);
  const live = tel.requests.map((r) => `${r.method} ${r.url} -> ${r.status}`);
  const combined = [...perf, ...live];
  return combined.length ? combined.join("\n") : "No network requests captured.";
}

async function listPageLog(params, { cmd, groupKey }) {
  const tab = await resolveTargetTab(params, groupKey);
  await ensurePageTelemetry(tab.id);
  const [res] = await chrome.scripting.executeScript({
    target: { tabId: tab.id },
    world: "MAIN",
    args: [cmd],
    func: readPageLog,
  });
  return { text: res?.result || "" };
}

Object.assign(commands, {
  wait_for: waitForText,
  evaluate_script: evaluateScript,
  list_console_messages: listPageLog,
  list_network_requests: listPageLog,
});
