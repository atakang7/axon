// What runs inside a judge page (ChatGPT, Claude, Gemini): reading replies, sending a
// prompt, attaching files, switching model.

// Puts the shared readers in the page; every operation below starts from them.
// codes holds the whole text of each code editor, which draws only its visible lines.
function defineJudgeTools(cfg, codes) {
  const editors = [...document.querySelectorAll(".cm-content")];
  // Read the visible chat only (ChatGPT keeps earlier ones hidden in the page),
  // or just one question and its answer when the caller names it.
  const page = document.querySelector("[data-app-shell-active-page='true']") || document;
  const turn = cfg.turnKey ? page.querySelector(`[data-turn-key="${CSS.escape(cfg.turnKey)}"]`) : null;
  const missing = cfg.turnKey && !turn ? { missing: true, url: location.href } : null;
  const scope = turn || page;
  const codeText = (el) => {
    const whole = codes[editors.indexOf(el)];
    const body = typeof whole === "string" ? whole : [...el.querySelectorAll(".cm-line")].map((l) => l.textContent).join("\n");
    let fence = "```";
    while (body.includes(fence)) fence += "`"; // code may hold fences of its own
    return "\n" + fence + "\n" + body.replace(/\n+$/, "") + "\n" + fence + "\n";
  };
  // Background/occluded tabs clamp setTimeout (1s, then 1min); MessageChannel ticks are not clamped.
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const cleanNodeText = (root) => {
    if (!root) return "";
    const walk = (n) => {
      if (!n) return "";
      if (n.nodeType === Node.TEXT_NODE) return n.nodeValue || "";
      if (n.nodeType !== Node.ELEMENT_NODE && n.nodeType !== Node.DOCUMENT_FRAGMENT_NODE) return "";
      if (n.nodeType === Node.ELEMENT_NODE) {
        const tag = n.tagName;
        if (/^(SCRIPT|STYLE|NOSCRIPT|SVG|BUTTON|NAV|ASIDE|FORM|TEXTAREA|INPUT)$/.test(tag)) return "";
        if (n.classList.contains("cm-content")) return codeText(n);
        if (n.isContentEditable || n.getAttribute("contenteditable") === "true") return "";
        if (n.getAttribute("aria-hidden") === "true") return "";
      }
      let s = n.shadowRoot ? walk(n.shadowRoot) + "\n" : "";
      for (const c of n.childNodes || []) s += walk(c);
      if (n.nodeType === Node.ELEMENT_NODE && /^(DIV|P|LI|PRE|BR|H[1-6]|TR|BLOCKQUOTE|ARTICLE|SECTION|MODEL-RESPONSE|MESSAGE-CONTENT)$/.test(n.tagName)) {
        s += "\n";
      }
      return s;
    };
    return walk(root)
      .replace(/[ \t]+\n/g, "\n")
      .replace(/\n{3,}/g, "\n\n")
      .replace(/^(?:ChatGPT said:|Gemini said|Claude responded:[^\n]*\n?)\s*/i, "")
      .replace(/\n+(?:just now|\d+\s+(?:seconds?|minutes?|hours?)\s+ago)\s*$/i, "")
      .trim();
  };

  const isThinkingStub = (txt) => {
    const s = String(txt || "").trim();
    if (!s) return true;
    return s.length < 48 && /^(?:thinking|thought for\b|searching|pondering|analyzing|reasoning|looking up)/i.test(s);
  };

  let sawThinkingStub = false;
  const findAssistantTurns = (promptSnippet) => {
    sawThinkingStub = false;
    const keepRealTurns = (arr) => {
      const nonEmpty = arr.filter(Boolean);
      if (nonEmpty.length && isThinkingStub(nonEmpty[nonEmpty.length - 1])) {
        sawThinkingStub = true;
      }
      return nonEmpty.filter((t) => !isThinkingStub(t));
    };
    // Tier 1: Memorized CSS selector
    if (cfg.assistantTurn) {
      const directEls = [...scope.querySelectorAll(cfg.assistantTurn)];
      const texts = keepRealTurns(directEls.map((el) => cleanNodeText(el)));
      if (texts.length) return texts;
    }
    // Tier 1.5: Stable semantic/data-* assistant containers (resilient to CSS-module hash changes)
    for (const sel of [
      "[data-response-body]",
      "[data-chatgpt-assistant-response]",
      "[data-dil-response]",
      "[data-markdown-text-style='assistant-message']",
      "[data-message-author-role='assistant']",
    ]) {
      const els = [...scope.querySelectorAll(sel)];
      if (els.length) {
        const texts = keepRealTurns(els.map((el) => cleanNodeText(el)));
        if (texts.length) return texts;
      }
    }
    // Tier 2: Semantic assistant action-bar anchors (ChatGPT 2026 Q&A pair / Claude / Gemini)
    if (turn) return [];
    const anchors = [...document.querySelectorAll(
      "button[aria-label='Read aloud'], button[aria-label='Good response'], button[aria-label*='positive feedback' i], button[aria-label='Retry'], button[aria-label*='Regenerate' i]"
    )];
    const seenRoots = new Set();
    const anchoredTurns = [];
    for (const btn of anchors) {
      let cur = btn.parentElement;
      let found = "";
      for (let depth = 0; depth < 12 && cur && cur !== document.body; depth++) {
        const hasUserEdit = Boolean(cur.querySelector("button[aria-label='Edit message'], button[aria-label='Copy message'], button[aria-label='Copy prompt']"));
        if (hasUserEdit) {
          // Q&A pair container: pick children that do NOT hold the user's Edit/Copy buttons
          const kids = [...cur.querySelectorAll(":scope > div > div, :scope > div")].filter((el) =>
            !el.querySelector("button[aria-label='Edit message'], button[aria-label='Copy message'], button[aria-label='Read aloud']") &&
            cleanNodeText(el).length > 0
          );
          if (kids.length) found = cleanNodeText(kids[kids.length - 1]);
          break;
        }
        const txt = cleanNodeText(cur);
        if (txt.length > 0) found = txt;
        cur = cur.parentElement;
      }
      if (found && !seenRoots.has(found)) {
        seenRoots.add(found);
        anchoredTurns.push(found);
      }
    }
    if (anchoredTurns.length) return anchoredTurns;

    // Tier 3: Live stream diff after the user's prompt inside main content area
    if (promptSnippet && promptSnippet.length >= 8) {
      const skipHref = document.querySelector("a[href^='#']")?.getAttribute("href");
      const root = (skipHref && document.getElementById(skipHref.slice(1))) ||
                   document.querySelector("main, [role='main']") ||
                   document.body;
      const full = cleanNodeText(root);
      const idx = full.lastIndexOf(promptSnippet);
      if (idx >= 0) {
        const after = full.slice(idx + promptSnippet.length)
          .replace(/\b(?:ChatGPT can make mistakes.*|Gemini is AI and can make mistakes.*|Claude can make mistakes.*)$/is, "")
          .replace(/^(?:ChatGPT said:|Gemini said)\s*/i, "")
          .trim();
        if (after) return [after];
      }
    }
    return [];
  };

  const isVisibleEl = (el) => {
    if (!el) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 4 || r.height < 4) return false;
    const st = getComputedStyle(el);
    return st.visibility !== "hidden" && st.display !== "none" && Number(st.opacity) !== 0;
  };
  const queryVisible = (sel) => {
    if (!sel) return null;
    for (const el of document.querySelectorAll(sel)) {
      if (isVisibleEl(el)) return el;
    }
    return null;
  };

  globalThis.__axonJudge = { missing, page, turn, scope, queryVisible, findAssistantTurns, sleep, sawThinkingStub: () => sawThinkingStub };
}

async function judgeStatus(cfg) {
  const { missing, queryVisible, findAssistantTurns } = globalThis.__axonJudge;
  if (missing) return missing;
  const comp = queryVisible(cfg.composer);
  const badgeEl = queryVisible(cfg.modelBadge);
  const turns = findAssistantTurns("");
  return {
    url: location.href,
    hasComposer: Boolean(comp),
    pageHidden: document.hidden,
    badge: badgeEl ? (badgeEl.innerText || badgeEl.textContent || badgeEl.getAttribute("aria-label") || "").trim() : "",
    turnCount: turns.length,
    lastTurn: turns.length ? turns[turns.length - 1] : "",
    loginGate: /log in|sign in|continue with google/i.test((document.body?.textContent || "").slice(0, 700)) && !comp,
  };
}

async function judgeBackfire(cfg) {
  const { missing } = globalThis.__axonJudge;
  if (missing) return missing;
  const visible = (el) => {
    if (!el) return false;
    const r = el.getBoundingClientRect();
    return r.width > 8 && r.height > 8 && getComputedStyle(el).visibility !== "hidden";
  };
  const cssPath = (el) => {
    if (!el) return "";
    if (el.id) return "#" + CSS.escape(el.id);
    const dt = el.getAttribute("data-testid") || el.getAttribute("data-test-id");
    if (dt) return el.tagName.toLowerCase() + "[data-testid='" + dt + "']";
    const al = el.getAttribute("aria-label");
    if (al) return el.tagName.toLowerCase() + "[aria-label='" + al.replace(/'/g, "\\'") + "']";
    if (el.classList.length) return el.tagName.toLowerCase() + "." + [...el.classList].slice(0, 2).map((c) => CSS.escape(c)).join(".");
    return el.tagName.toLowerCase();
  };
  const editables = [...document.querySelectorAll("div[contenteditable='true'], textarea")].filter(visible);
  editables.sort((a, b) => b.getBoundingClientRect().width - a.getBoundingClientRect().width);
  const buttons = [...document.querySelectorAll("button")].filter(visible);
  const sendEl = buttons.find((b) => /send|submit|up arrow/i.test((b.getAttribute("aria-label") || "") + " " + (b.getAttribute("data-testid") || ""))) || null;
  const links = [...document.querySelectorAll("a, button")];
  const newEl = links.find((el) => /new chat/i.test((el.getAttribute("aria-label") || "") + " " + (el.getAttribute("data-testid") || el.getAttribute("data-test-id") || "") + " " + (el.textContent || "").trim().slice(0, 30)) || /create-new-chat|new-chat/i.test(el.getAttribute("data-testid") || el.getAttribute("data-test-id") || "")) || null;
  return { composer: cssPath(editables[0] || null), sendButton: cssPath(sendEl), newChat: cssPath(newEl) };
}

async function judgeNewChat(cfg) {
  const { missing, queryVisible, sleep } = globalThis.__axonJudge;
  if (missing) return missing;
  const sel = cfg.newChat || "";
  const el = (sel && (queryVisible(sel) || document.querySelector(sel))) || null;
  if (!el) return { ok: false, reason: "no-new-chat-element" };
  const before = location.href;
  el.click();
  for (let i = 0; i < 30; i++) {
    await sleep(100);
    const turns = cfg.assistantTurn ? document.querySelectorAll(cfg.assistantTurn).length : 0;
    if (location.href !== before && !turns && queryVisible(cfg.composer)) return { ok: true, url: location.href };
  }
  return { ok: false, reason: "clicked-but-chat-not-empty", url: location.href };
}

async function judgeUpgradeTier(cfg) {
  const { missing, queryVisible, sleep } = globalThis.__axonJudge;
  if (missing) return missing;
  const btn = queryVisible(cfg.modelBadge);
  if (!btn) return "";
  btn.click();
  await sleep(450);
  const terms = cfg.preferredMenuTerms || [];
  const items = [...document.querySelectorAll("[role='menuitem'], [role='option'], [role='menuitemradio'], [data-testid*='model'] button, [role='menu'] div")];
  for (const term of terms) {
    const hit = items.find((el) => (el.textContent || "").includes(term));
    if (hit) { hit.click(); await sleep(300); return term; }
  }
  document.body.click();
  return "";
}

async function judgeInject(cfg, text) {
  const { missing, queryVisible, sleep } = globalThis.__axonJudge;
  if (missing) return missing;
  const comp = queryVisible(cfg.composer);
  if (!comp) return { ok: false, reason: "no-composer" };
  const getComposerText = () =>
    (comp.tagName === "TEXTAREA" || comp.tagName === "INPUT" ? comp.value : comp.textContent || "").trim();
  const preUrl = location.href;

  const activateEl = (el) => {
    const rect = el.getBoundingClientRect();
    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    el.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, clientX: cx, clientY: cy }));
    el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, clientX: cx, clientY: cy }));
    el.focus?.();
    el.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, clientX: cx, clientY: cy }));
    el.dispatchEvent(new MouseEvent("mouseup", { bubbles: true, clientX: cx, clientY: cy }));
    el.click?.();
  };

  const findEnabledSend = () => {
    const candidates = [
      ...(cfg.sendButton ? [...document.querySelectorAll(cfg.sendButton)] : []),
      ...document.querySelectorAll("button[data-testid='send-button'], button.send-button, button[aria-label*='Send' i]"),
    ];
    return candidates.find((btn) =>
      btn &&
      !btn.disabled &&
      btn.getAttribute("aria-disabled") !== "true" &&
      btn.getBoundingClientRect().width > 0
    ) || null;
  };

  // The composer must hold OUR prompt, not just any text (a restored draft looks non-empty).
  const normText = (v) => String(v || "").replace(/\s+/g, "");
  const promptHead = normText(text).slice(0, 40);
  const hasOurText = () => normText(getComposerText()).includes(promptHead);
  activateEl(comp);
  let usedInputMethod = "";
  let pasteHandled = false;

  if (comp.tagName === "TEXTAREA" || comp.tagName === "INPUT") {
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
    if (setter) setter.call(comp, text); else comp.value = text;
    comp.dispatchEvent(new InputEvent("input", { bubbles: true, data: text, inputType: "insertText" }));
    comp.dispatchEvent(new Event("change", { bubbles: true }));
    usedInputMethod = "textarea";
  } else {
    await sleep(80);
    const sel = window.getSelection();
    // Clear existing content ONLY if non-empty (avoid firing delete on fresh empty TipTap/ProseMirror <p>)
    if (getComposerText().length > 0) {
      const clearRange = document.createRange();
      clearRange.selectNodeContents(comp);
      sel.removeAllRanges();
      sel.addRange(clearRange);
      comp.dispatchEvent(new InputEvent("beforeinput", { bubbles: true, cancelable: true, inputType: "deleteContentBackward" }));
      document.execCommand("delete", false);
    }
    // Sites restore a saved draft (ChatGPT): make sure it is really gone.
    if (getComposerText().length > 0) {
      comp.focus();
      document.execCommand("selectAll", false);
      document.execCommand("delete", false);
      await sleep(60);
    }

    const placeCaret = () => {
      const caretTarget = comp.querySelector("p") || comp;
      const caretRange = document.createRange();
      caretRange.selectNodeContents(caretTarget);
      caretRange.collapse(true);
      sel.removeAllRanges();
      sel.addRange(caretRange);
    };

    const tryInsertText = (val = text) => {
      comp.focus();
      placeCaret();
      const ok = document.execCommand("insertText", false, val);
      if (ok || getComposerText().length > 0) {
        comp.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: val }));
      }
      return hasOurText();
    };

    const tryPaste = async () => {
      comp.focus();
      placeCaret();
      try {
        const dt = new DataTransfer();
        dt.setData("text/plain", text);
        const pasteEv = new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: dt });
        const notCancelled = comp.dispatchEvent(pasteEv);
        if (!notCancelled) pasteHandled = true;
      } catch { /* ignore */ }
      await sleep(220);
      return hasOurText() || (pasteHandled && getComposerText().length === 0 && Boolean(findEnabledSend()));
    };

    const isQuill = comp.classList.contains("ql-editor");
    if (isQuill) {
      // Quill (Gemini): use execCommand('insertText') ONLY — never overwrite comp.textContent, which wipes Angular's FormControl!
      const cleanVal = String(text).replace(/\r?\n+/g, " ");
      if (tryInsertText(cleanVal)) {
        usedInputMethod = "insertText";
      } else if (await tryPaste()) {
        usedInputMethod = "paste";
      }
    } else {
      const preferInsertText = cfg.preferredInjectMethod === "insertText" && !text.includes("\n");
      if (preferInsertText) {
        if (tryInsertText(text)) {
          usedInputMethod = "insertText";
        } else if (await tryPaste()) {
          usedInputMethod = getComposerText().length > 0 ? "paste" : "paste-chip";
        }
      } else {
        if (await tryPaste()) {
          usedInputMethod = getComposerText().length > 0 ? "paste" : "paste-chip";
        } else if (!text.includes("\n") && tryInsertText(text)) {
          usedInputMethod = "insertText";
        }
      }

      // Non-destructive beforeinput fallback (NEVER overwrite comp.innerHTML on ProseMirror/TipTap!)
      if (!usedInputMethod && getComposerText().length === 0) {
        comp.dispatchEvent(new InputEvent("beforeinput", { bubbles: true, cancelable: true, inputType: "insertText", data: text }));
        if (getComposerText().length > 0) usedInputMethod = "beforeinput";
      }
    }
  }

  // Wait up to 1500ms (polling every 150ms) for an enabled send button
  let enabledSend = findEnabledSend();
  const btnDeadline = Date.now() + 1500;
  while (!enabledSend && Date.now() < btnDeadline) {
    await sleep(150);
    enabledSend = findEnabledSend();
  }

  const hadInlineText = getComposerText().length > 0;
  if (!hadInlineText && !enabledSend) {
    return { ok: false, reason: "composer-empty-after-inject" };
  }
  if (hadInlineText && !hasOurText()) {
    return { ok: false, reason: "composer-holds-other-text", composerHead: normText(getComposerText()).slice(0, 60) };
  }
  if (!usedInputMethod && enabledSend && pasteHandled) {
    usedInputMethod = "paste-chip";
  }

  const clickSend = (allowEnterFallback = true) => {
    const send = findEnabledSend();
    if (send) {
      activateEl(send);
      return "button";
    }
    if (allowEnterFallback) {
      comp.focus();
      const evInit = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
      comp.dispatchEvent(new KeyboardEvent("keydown", evInit));
      comp.dispatchEvent(new KeyboardEvent("keyup", evInit));
      return "enter";
    }
    return "none";
  };

  const targetLen = text.trim().length;
  const isSubmissionConfirmed = () => {
    if (location.href !== preUrl) return true;
    const stopBtn = queryVisible(cfg.stopButton);
    if (stopBtn && !stopBtn.disabled && stopBtn.getAttribute("aria-disabled") !== "true") return true;
    if (document.querySelector("[data-is-streaming='true'], .result-streaming")) return true;
    if (hadInlineText) {
      const remaining = getComposerText();
      if (remaining.length === 0 || (targetLen > 0 && remaining.length < targetLen * 0.5)) {
        return true;
      }
    } else {
      if (!findEnabledSend()) return true;
    }
    return false;
  };

  const waitForSubmission = async (maxMs) => {
    const deadline = Date.now() + maxMs;
    while (Date.now() < deadline) {
      if (isSubmissionConfirmed()) return true;
      await sleep(180);
    }
    return isSubmissionConfirmed();
  };

  let method = clickSend(true);
  let confirmed = await waitForSubmission(5000);

  if (!confirmed) {
    const retryClick = clickSend(false);
    if (retryClick === "button") {
      method = `${method}+retry-button`;
    } else {
      comp.focus();
      const evInit = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
      comp.dispatchEvent(new KeyboardEvent("keydown", evInit));
      comp.dispatchEvent(new KeyboardEvent("keyup", evInit));
      method = `${method}+retry-enter`;
    }
    confirmed = await waitForSubmission(4000);
  }

  if (!confirmed) {
    const remaining = getComposerText();
    return {
      ok: false,
      reason: "send-not-submitted",
      method,
      inputMethod: usedInputMethod,
      remainingLen: remaining.length,
    };
  }

  return { ok: true, method, inputMethod: usedInputMethod };
}

async function judgeAttach(cfg, text) {
  const { missing, page, queryVisible, sleep } = globalThis.__axonJudge;
  if (missing) return missing;
  // cfg.attachMethod: "input" (set files on input[type=file], opening cfg.attachButton first if none exists),
  // "paste" (synthetic paste of the files into the composer) or "drop"; "auto" = input, then paste.
  const files = JSON.parse(text || "[]").map((f) => {
    const bin = atob(f.b64); const arr = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
    return new File([arr], f.name, { type: f.mime });
  });
  const mkDT = () => { const dt = new DataTransfer(); for (const f of files) dt.items.add(f); return dt; };
  const method = cfg.attachMethod || "auto";
  const comp = queryVisible(cfg.composer);
  const findInput = () => [...page.querySelectorAll(cfg.fileInput || "input[type='file']")].find((i) => !i.disabled && (!i.accept || (i.accept.includes("image") || i.accept.includes("*")))) || null;
  if (method === "input" || method === "auto") {
    let inp = findInput();
    if (!inp && cfg.attachButton) {
      const btn = queryVisible(cfg.attachButton);
      if (btn) {
        btn.click(); await sleep(600);
        inp = findInput();
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", keyCode: 27, bubbles: true }));
        await sleep(150);
      }
    }
    if (inp) {
      inp.files = mkDT().files;
      inp.dispatchEvent(new Event("input", { bubbles: true }));
      inp.dispatchEvent(new Event("change", { bubbles: true }));
      return { ok: true, method: "input", n: files.length };
    }
    if (method === "input") return { ok: false, reason: "no-file-input" };
  }
  if (!comp) return { ok: false, reason: "no-composer" };
  comp.focus();
  if (method === "drop") {
    const dt = mkDT();
    for (const t of ["dragenter", "dragover", "drop"]) comp.dispatchEvent(new DragEvent(t, { bubbles: true, cancelable: true, dataTransfer: dt }));
    return { ok: true, method: "drop", n: files.length };
  }
  const handled = !comp.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: mkDT() }));
  return { ok: true, method: "paste", handled, n: files.length };
}

async function judgePoll(cfg, text) {
  const { missing, turn, scope, queryVisible, findAssistantTurns, sawThinkingStub } = globalThis.__axonJudge;
  if (missing) return missing;
  // Scroll + dispatch synthetic wake events so background Angular/React virtualized streams hydrate!
  window.scrollBy(0, 1);
  window.scrollBy(0, -1);
  window.dispatchEvent(new Event("scroll"));
  for (const sc of document.querySelectorAll(".thread-scroll-container, [class*='scrollContainer-'], chat-window, infinite-scroller, main")) {
    try {
      if (sc.scrollHeight > sc.clientHeight) sc.scrollTop = sc.scrollHeight;
      sc.dispatchEvent(new Event("scroll", { bubbles: true }));
    } catch { /* ignore */ }
  }
  const turns = findAssistantTurns(text || "");
  const stopBtn = queryVisible(cfg.stopButton);
  const stopVisible = Boolean(stopBtn && !stopBtn.disabled && stopBtn.getAttribute("aria-disabled") !== "true");
  const streamingEl = scope.querySelector("[data-is-streaming='true'], .result-streaming");
  // The bar under a finished reply (Read aloud, Feedback). It counts only
  // below the last user message: older turns keep theirs.
  const bars = cfg.doneMarker ? scope.querySelectorAll(cfg.doneMarker) : [];
  const asks = cfg.userMarker ? scope.querySelectorAll(cfg.userMarker) : [];
  const asked = asks[asks.length - 1];
  const bar = bars[bars.length - 1];
  const finished = Boolean(bar && asked && !stopVisible && (asked.compareDocumentPosition(bar) & Node.DOCUMENT_POSITION_FOLLOWING));
  return {
    finished,
    asks: asks.length,
    count: turns.length,
    streaming: stopVisible || Boolean(streamingEl) || sawThinkingStub(),
    last: turns.length ? turns[turns.length - 1] : "",
    url: location.href,
    state: turn ? (turn.getAttribute("data-talvt-turn-state") || turn.querySelector("[data-talvt-turn-state]")?.getAttribute("data-talvt-turn-state") || "") : "",
    title: document.title,
    promptSeen: Boolean(text && (document.body.innerText || "").replace(/\s+/g, " ").includes(String(text).replace(/\s+/g, " ").trim().slice(-40))),
  };
}

const judgeOperations = {
  status: judgeStatus,
  backfire: judgeBackfire,
  new_chat: judgeNewChat,
  upgrade_tier: judgeUpgradeTier,
  inject: judgeInject,
  attach: judgeAttach,
  poll: judgePoll,
};
