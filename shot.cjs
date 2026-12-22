// shot.cjs URL OUTDIR WAIT_MS NAME:WxH[:mobile] ...
// Opens URL in real headless Chrome per viewport (true device emulation, not
// --window-size), waits, screenshots, and reports console errors, page
// exceptions and failed requests as one JSON line.
const { spawn } = require("child_process");
const fs = require("fs"), os = require("os"), path = require("path");

const [url, outDir, waitMs, ...views] = process.argv.slice(2);
const chrome = process.env.AXON_CHROME || [
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "C:/Program Files (x86)/Google/Chrome/Application/chrome.exe",
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  "/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser",
].find((p) => fs.existsSync(p));
// No Chrome on this machine: use a running one by its control address (host:port).
const cdp = chrome ? "" : process.env.AXON_CHROME_CDP || "";
if (!chrome && !cdp) { console.log(JSON.stringify({ error: "no Chrome found; set AXON_CHROME" })); process.exit(0); }

const prof = cdp ? "" : fs.mkdtempSync(path.join(os.tmpdir(), "axon-shot-"));
const proc = cdp ? null : spawn(chrome, ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + prof,
  "--no-first-run", "--no-default-browser-check", "--hide-scrollbars", "--enable-webgl", "--ignore-gpu-blocklist", "about:blank"], { stdio: "ignore" });
if (proc) proc.on("error", (e) => { console.log(JSON.stringify({ error: "Chrome did not start: " + e.message })); process.exit(0); });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const done = (o) => { console.log(JSON.stringify(o)); if (cdp) process.exit(0); try { proc.kill(); } catch {} setTimeout(() => { try { fs.rmSync(prof, { recursive: true, force: true }); } catch {} process.exit(0); }, 300); };

(async () => {
  let port;
  for (let i = 0; !cdp && i < 100 && !port; i++) {
    try { port = fs.readFileSync(path.join(prof, "DevToolsActivePort"), "utf8").split("\n")[0]; } catch { await sleep(100); }
  }
  if (!cdp && !port) return done({ error: "Chrome did not start" });
  // A Chrome that just wrote its port may not take a connection yet, most
  // of all on a busy machine: try again for a few seconds.
  let ws;
  for (let i = 0; ; i++) {
    try {
      const ver = await (await fetch(`http://${cdp || "127.0.0.1:" + port}/json/version`)).json();
      ws = new WebSocket(ver.webSocketDebuggerUrl);
      await new Promise((r, j) => { ws.onopen = r; ws.onerror = () => j(new Error("CDP connection refused")); });
      break;
    } catch (e) {
      if (i >= 30) return done({ error: "Chrome control socket: " + e.message });
      await sleep(150);
    }
  }
  let id = 0; const wait = new Map(); const listeners = [];
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data);
    if (m.id && wait.has(m.id)) { wait.get(m.id)(m); wait.delete(m.id); }
    else listeners.forEach((f) => f(m));
  };
  const send = (method, params = {}, sessionId) => new Promise((r) => { const i = ++id; wait.set(i, r); ws.send(JSON.stringify({ id: i, method, params, sessionId })); });

  // In a shared Chrome the shots get a private context that vanishes with this connection.
  const own = cdp ? { browserContextId: (await send("Target.createBrowserContext", { disposeOnDetach: true })).result.browserContextId, newWindow: true } : {};

  const shoot = async (v) => {
    const [name, size, kind] = v.split(":"); const [w, h] = size.split("x").map(Number); const mobile = kind === "mobile";
    const { result: { targetId } } = await send("Target.createTarget", { url: "about:blank", ...own });
    const { result: { sessionId } } = await send("Target.attachToTarget", { targetId, flatten: true });
    const problems = [];
    const reqUrls = new Map();
    let loaded = false;
    let domReadyAt = 0;
    const inflight = new Set();
    let netAt = Date.now();
    listeners.push((m) => {
      if (m.sessionId !== sessionId) return;
      const p = m.params || {};
      const noise = (u) => /\/favicon\.ico$/.test(u || "");
      if (m.method === "Network.requestWillBeSent" && p.requestId && p.request?.url) { reqUrls.set(p.requestId, p.request.url); if (!/^data:/.test(p.request.url)) inflight.add(p.requestId); netAt = Date.now(); }
      if ((m.method === "Network.loadingFinished" || m.method === "Network.loadingFailed") && inflight.delete(p.requestId)) netAt = Date.now();
      if (m.method === "Runtime.exceptionThrown") {
        const d = p.exceptionDetails || {};
        const msg = (d.exception?.description || d.text || "").split("\n")[0];
        const f = d.stackTrace?.callFrames?.[0];
        const loc = f?.url ? `${f.url}:${f.lineNumber + 1}:${f.columnNumber + 1}` : (d.url ? `${d.url}:${(d.lineNumber || 0) + 1}` : "");
        problems.push("exception: " + msg + (loc ? " at " + loc : ""));
      }
      if (m.method === "Runtime.consoleAPICalled" && p.type === "error") problems.push("console.error: " + p.args.map((a) => a.value ?? a.description ?? "").join(" ").slice(0, 200));
      if (m.method === "Log.entryAdded" && p.entry.level === "error" && !noise(p.entry.url)) problems.push("log: " + p.entry.text.slice(0, 200) + (p.entry.url ? " (" + p.entry.url + ")" : ""));
      if (m.method === "Network.responseReceived" && p.response.status >= 400 && !noise(p.response.url)) problems.push(`http ${p.response.status}: ${p.response.url}`);
      if (m.method === "Network.loadingFailed" && !p.canceled) {
        const u = reqUrls.get(p.requestId) || "";
        if (!noise(u)) problems.push("failed: " + p.errorText + (u ? " (" + u + ")" : ""));
      }
      if (m.method === "Page.domContentEventFired" && !domReadyAt) domReadyAt = Date.now();
      if (m.method === "Page.loadEventFired") loaded = true;
    });
    for (const d of ["Page.enable", "Runtime.enable", "Log.enable", "Network.enable"]) await send(d, {}, sessionId);
    await send("Emulation.setDeviceMetricsOverride", { width: w, height: h, deviceScaleFactor: 1, mobile }, sessionId);
    if (cdp) await send("Emulation.setFocusEmulationEnabled", { enabled: true }, sessionId); // animations run in covered windows too
    if (mobile) await send("Emulation.setTouchEmulationEnabled", { enabled: true }, sessionId);
    await send("Page.navigate", { url }, sessionId);
    for (const until = Date.now() + 5000; !loaded && Date.now() < until;) {
      if (domReadyAt && Date.now() - domReadyAt >= 2000) break;
      await sleep(100);
    }
    // Module scripts, CDN imports and textures load after the load event: a
    // fixed wait shot loading screens. Wait for the network to go quiet
    // (nothing in flight for 600 ms, at most 6 s), then the settle wait. A page
    // whose load event never fired has a hung resource: no quiet to wait for.
    for (const until = Date.now() + 6000; loaded && Date.now() < until; await sleep(100)) {
      if (inflight.size === 0 && Date.now() - netAt >= 600) break;
    }
    if (loaded || domReadyAt) await sleep(Number(waitMs) || 1500);
    if (!loaded && !domReadyAt) problems.push("load event not fired after 5s (a resource is hanging); shot taken anyway");
    let evalOut;
    const evalExpr = process.env.AXON_SHOT_EVAL;
    if (evalExpr) {
      const expr = `(async () => { const __v = (${evalExpr}); return typeof __v === "function" ? await __v() : await __v; })()`;
      const r = await Promise.race([
        send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true }, sessionId),
        sleep(8000).then(() => ({ _timeout: true })),
      ]);
      if (r?._timeout) {
        problems.push("eval timed out after 8s (Promise never resolved)");
      } else if (r.result?.exceptionDetails) {
        const d = r.result.exceptionDetails;
        problems.push("eval exception: " + (d.exception?.description || d.text || "").split("\n")[0]);
      } else {
        evalOut = r.result?.result?.value;
      }
    }
    // A page whose main thread never yields (a heavy WebGL scene on a software-GL
    // Chrome, an endless loop) never paints the frame a capture waits for.
    const captureMs = Number(process.env.AXON_SHOT_CAPTURE_MS) || 15000;
    const shot = await Promise.race([send("Page.captureScreenshot", { format: "png" }, sessionId), sleep(captureMs).then(() => null)]);
    if (!shot?.result?.data) {
      send("Target.closeTarget", { targetId });
      const why = shot ? "Chrome refused the capture: " + JSON.stringify(shot.error || shot).slice(0, 200)
        : `the page did not paint a frame in ${captureMs / 1000}s (its main thread is busy: an endless loop, or a scene too heavy for this Chrome's software GPU)`;
      return { viewport: `${name} ${w}x${h}${mobile ? " mobile" : ""}`, file: null, loaded, problems: [...new Set([...problems, "no screenshot: " + why])] };
    }
    const file = path.join(outDir, `${name}.png`);
    fs.mkdirSync(outDir, { recursive: true });
    fs.writeFileSync(file, Buffer.from(shot.result.data, "base64"));
    process.stderr.write("shot " + file + "\n"); // announced at once, before the other viewports finish
    send("Target.closeTarget", { targetId });
    const res = { viewport: `${name} ${w}x${h}${mobile ? " mobile" : ""}`, file, loaded, problems: [...new Set(problems)] };
    if (evalExpr) res.eval = evalOut;
    return res;
  };
  const results = await Promise.all(views.map(shoot));
  done({ url, results });
})().catch((e) => done({ error: String(e && e.message || e) }));
