// The site plugin of axon feedback: Alt+click or long-press anything, say what
// you want. Everything lives in one shadow root, so the page stays untouched.
(() => {
  if (window.__axonFeedback) return;
  window.__axonFeedback = true;

  const host = document.createElement("axon-feedback");
  host.style.cssText = "all:initial;position:fixed;inset:0;pointer-events:none;z-index:2147483647";
  const root = host.attachShadow({ mode: "open" });
  root.innerHTML = `<style>
    :host { color-scheme: light dark }
    .ring { position:fixed; border:2px solid #0a84ff; border-radius:6px; box-sizing:border-box }
    form, .note { position:fixed; font:16px/1.4 system-ui,sans-serif; color:light-dark(#111,#f5f5f5);
      background:light-dark(#fffffff2,#232326f2); backdrop-filter:blur(20px); border-radius:14px;
      box-shadow:0 8px 32px #0005, 0 0 0 .5px #8886; box-sizing:border-box }
    form { pointer-events:auto; width:min(340px, calc(100vw - 24px)); padding:4px }
    textarea { all:unset; display:block; box-sizing:border-box; width:100%; padding:10px 12px; font:inherit;
      field-sizing:content; min-height:1.4em; max-height:40vh; overflow:auto; white-space:pre-wrap; overflow-wrap:anywhere }
    .note { left:50%; bottom:max(24px, env(safe-area-inset-bottom)); transform:translateX(-50%); padding:10px 16px; max-width:calc(100vw - 48px) }
    [hidden] { display:none }
  </style>
  <div class=ring hidden></div>
  <form hidden><textarea rows=1 enterkeyhint=send aria-label="What should change?" placeholder="What should change?"></textarea></form>
  <div class=note role=status hidden></div>`;
  const ring = root.querySelector(".ring"), form = root.querySelector("form");
  const box = root.querySelector("textarea"), note = root.querySelector(".note");
  let target = null, noteTimer = 0, sending = false;

  const mount = () => { if (!host.isConnected) document.documentElement.append(host); };
  const say = (text, ms = 2500) => {
    mount();
    note.textContent = text;
    note.hidden = false;
    clearTimeout(noteTimer);
    noteTimer = setTimeout(() => { note.hidden = true; }, ms);
  };
  const outline = (el) => {
    const r = el.getBoundingClientRect();
    ring.style.cssText = `left:${r.left - 3}px;top:${r.top - 3}px;width:${r.width + 6}px;height:${r.height + 6}px`;
    ring.hidden = false;
    return r;
  };
  const close = () => { form.hidden = ring.hidden = true; target = null; };

  // What the maker needs to find the element in the source.
  const path = (el) => {
    const parts = [];
    for (let e = el; e && e !== document.documentElement && parts.length < 6; e = e.parentElement) {
      if (e.id) { parts.unshift("#" + CSS.escape(e.id)); break; }
      const same = e.parentElement ? [...e.parentElement.children].filter((x) => x.tagName === e.tagName) : [];
      parts.unshift(e.tagName.toLowerCase() + (same.length > 1 ? `:nth-of-type(${same.indexOf(e) + 1})` : ""));
    }
    return parts.join(" > ");
  };
  const describe = (el) => {
    const tag = el.cloneNode(false).outerHTML.replace(/<\/[^>]*>$/, "").slice(0, 400);
    const text = (el.innerText || el.value || el.alt || "").trim().replace(/\s+/g, " ").slice(0, 160);
    const picked = String(getSelection() || "").trim().slice(0, 300);
    return [
      `${tag} at ${path(el)}`,
      text && `showing "${text}"`,
      picked && `with "${picked}" selected`,
      `on the page ${location.pathname}${location.search}, window ${innerWidth}x${innerHeight}`,
    ].filter(Boolean).join(", ");
  };

  const ask = (el, x, y) => {
    if (sending) return;
    mount();
    target = el;
    outline(el);
    form.hidden = false;
    const r = form.getBoundingClientRect();
    const top = y + 14 + r.height > innerHeight ? y - r.height - 14 : y + 14;
    form.style.left = Math.max(12, Math.min(x - 24, innerWidth - r.width - 12)) + "px";
    form.style.top = Math.max(12, top) + "px";
    box.focus();
  };
  const send = async () => {
    const text = box.value.trim();
    if (!text || sending) return;
    sending = true;
    const about = describe(target);
    form.hidden = true;
    try {
      const res = await fetch("/.axon/feedback", {
        method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ text, about }),
      });
      const body = await res.text();
      if (!res.ok) throw new Error(body.trim());
      box.value = "";
      close();
      say(JSON.parse(body).line);
    } catch (err) {
      form.hidden = false; // the words are never lost
      box.focus();
      say(err instanceof TypeError ? "That didn't get through. Press Enter to try again." : err.message, 6000);
    } finally { sending = false; }
  };

  const eat = (e) => { e.preventDefault(); e.stopImmediatePropagation(); };
  const mine = (e) => e.composedPath().includes(host);
  const at = (e) => e.composedPath().find((n) => n instanceof Element) || document.body;

  addEventListener("keydown", (e) => {
    if (mine(e)) {
      if (e.key === "Escape") close();
      if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
      e.stopImmediatePropagation(); // the page's shortcuts are not for these words
    }
  }, true);
  addEventListener("pointermove", (e) => {
    if (!form.hidden || mine(e)) return;
    if (e.altKey && e.pointerType === "mouse") { mount(); outline(at(e)); } else ring.hidden = true;
  }, true);
  addEventListener("keyup", (e) => { if (e.key === "Alt" && form.hidden) ring.hidden = true; }, true);
  for (const type of ["pointerdown", "mousedown", "pointerup", "mouseup"])
    addEventListener(type, (e) => { if (e.altKey && !mine(e)) eat(e); }, true);
  addEventListener("click", (e) => {
    if (mine(e)) return;
    if (e.altKey) { eat(e); ask(at(e), e.clientX, e.clientY); } else if (!form.hidden) close();
  }, true);

  // A long press, for a phone. Moving or lifting early is a scroll or a tap.
  let press = 0, from = null;
  const cancel = () => { clearTimeout(press); from = null; };
  addEventListener("touchstart", (e) => {
    cancel();
    if (mine(e) || e.touches.length !== 1) return;
    const { clientX: x, clientY: y } = e.touches[0], el = at(e);
    from = [x, y];
    press = setTimeout(() => { from = null; navigator.vibrate?.(10); ask(el, x, y); }, 550);
  }, { capture: true, passive: true });
  addEventListener("touchmove", (e) => {
    if (from && Math.hypot(e.touches[0].clientX - from[0], e.touches[0].clientY - from[1]) > 10) cancel();
  }, { capture: true, passive: true });
  for (const type of ["touchend", "touchcancel"]) addEventListener(type, cancel, { capture: true, passive: true });
  addEventListener("contextmenu", (e) => { if (!form.hidden && !mine(e)) eat(e); }, true);

  // Said once per page address, then never again.
  try {
    if (!localStorage.getItem("axon-feedback-hint")) {
      localStorage.setItem("axon-feedback-hint", "1");
      say(matchMedia("(pointer:coarse)").matches ? "Press and hold anything to change it" : "Alt+click anything to change it", 5000);
    }
  } catch {}
})();
