// play_media: starts the player on a page and checks that it really plays.

// ---- Media: start it for real, and say so only when it really plays ----
// A tab the agent opens in the background has never been shown, so Chrome defers its
// media: play() stays pending, the player shows "Pause" and nothing is heard. Without a
// user gesture, autoplay is refused too. Rendering the tab (screencast) lifts the
// deferral and a CDP user gesture satisfies autoplay; playback then keeps going in the
// background. The tab is never brought to front (focus_tab does that, on request).
const MEDIA_FIND = `const __m = []; const __w = (r) => { try { __m.push(...r.querySelectorAll("video,audio")); for (const n of r.querySelectorAll("*")) if (n.shadowRoot) __w(n.shadowRoot); } catch {} }; __w(document);`;

async function mediaState(tabId) {
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId }, func: () => { const __m = []; const __w = (r) => { try { __m.push(...r.querySelectorAll("video,audio")); for (const n of r.querySelectorAll("*")) if (n.shadowRoot) __w(n.shadowRoot); } catch {} }; __w(document); return __m.map((x) => ({ t: x.currentTime, paused: x.paused, muted: x.muted || x.volume === 0, src: !!(x.currentSrc || x.src || x.srcObject) })); } });
    return r?.result || [];
  } catch { return []; }
}

async function mediaVerify(tabId, ms) {
  const a = await mediaState(tabId);
  await new Promise((r) => setTimeout(r, ms));
  const b = await mediaState(tabId);
  let audible = false; try { audible = !!(await chrome.tabs.get(tabId)).audible; } catch { /* gone */ }
  const moving = b.map((x, i) => ({ ...x, from: a[i]?.t ?? x.t })).filter((x) => !x.paused && x.t - x.from >= 0.2);
  const loud = moving.filter((x) => !x.muted);
  return { playing: loud.length > 0 || audible, audible, moving: loud[0] || moving[0] || null, muted: !loud.length && moving.length > 0, media: b };
}

// start=true: play the page's media (play_media). start=false: only rescue media the page
// already wants playing (autoplay stuck in a hidden tab); never starts or unmutes others.
async function mediaKick(tabId, start = false) {
  const m0 = await mediaState(tabId);
  const stuck = m0.filter((x) => !x.paused && !x.muted && x.src);
  if (!start && !stuck.length) return null;
  try { await keepRendering(tabId, 20000); } catch { /* no debugger */ }
  let v = m0.length ? await mediaVerify(tabId, 700) : { playing: false, media: [] }, how = "rendered";
  const gesture = async () => {
    const expr = `(async () => { ${MEDIA_FIND} const out = []; for (const x of __m.filter((x) => x.currentSrc || x.src || x.srcObject).slice(0, 4)) { if (${start}) { x.muted = false; if (!x.volume) x.volume = 1; } else if (x.paused || x.muted) continue; try { await Promise.race([x.play(), new Promise((r) => setTimeout(r, 1500))]); out.push("ok"); } catch (e) { out.push(String(e.name || e)); } } return out.join(","); })()`;
    try { await chrome.tabs.update(tabId, { muted: false }); } catch { /* ignore */ }
    try { return (await cdp(tabId, "Runtime.evaluate", { expression: expr, userGesture: true, awaitPromise: true, returnByValue: true }))?.result?.value || ""; } catch (e) { return "no debugger: " + e.message; }
  };
  let note = "";
  if (!v.playing && m0.length) { note = await gesture(); how = "user gesture"; v = await mediaVerify(tabId, 1000); }
  if (v.playing) {
    const mv = v.moving ? `currentTime ${v.moving.from.toFixed(1)}s -> ${v.moving.t.toFixed(1)}s, unmuted` : "";
    return { playing: true, text: `media: PLAYING (verified: ${[mv, v.audible ? "tab audible" : ""].filter(Boolean).join(", ")}; ${how})` };
  }
  const why = !v.media.length ? "no audio/video element on this page" : v.muted ? "plays but muted" : v.media.some((x) => !x.paused) ? "player says playing but time does not advance" : "paused";
  return { playing: false, text: `media: NOT PLAYING (${why}${note ? "; play(): " + note : ""}). Do not tell the user it is playing; try play_media, or the site's own play control, then check again.` };
}

async function withMedia(out, tabId) {
  const k = await mediaKick(tabId, false).catch(() => null);
  if (!k) return out;
  if (typeof out === "string") return out + "\n" + k.text;
  return { ...out, text: String(out?.text || "") + "\n" + k.text };
}

async function playMedia(params, { groupKey }) {
  let head = "";
  if (params.url) head = String((await handleCommand("navigate_page", { ...params, type: "url" }))?.text || "").split("\n")[0] + "\n";
  const tab = await resolveTargetTab(params, groupKey);
  const k = await mediaKick(tab.id, true);
  return { text: head + k.text };
}

Object.assign(commands, {
  play_media: playMedia,
});
