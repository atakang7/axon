// Copying, here or through the host.

// VS Code runs a webview as a subframe with the extension's own permissions,
// where navigator.clipboard is refused ("Document is not focused") and
// execCommand("copy") does nothing. The extension host owns a real clipboard,
// so that is the route that works; the frame-local one is tried first only
// because it is synchronous and therefore cheaper.
//
// That local attempt is not to be trusted with the outcome: it can reject,
// it can throw before it ever returns a promise (a denied permission does),
// and it can stay pending forever. Each of those must fall through to the
// host, so it is wrapped and given a short deadline of its own.
const LOCAL_COPY_MS = 250;
const HOST_COPY_MS = 3000;
let copySeq = 0;
const pendingCopies = new Map();
function tryLocalCopy(text) {
  let pending;
  try {
    pending = navigator.clipboard && navigator.clipboard.writeText
      ? navigator.clipboard.writeText(text)
      : null;
  } catch { return Promise.resolve(false); }
  if (!pending || typeof pending.then !== "function") return Promise.resolve(false);
  return Promise.race([
    pending.then(() => true, () => false),
    new Promise((resolve) => setTimeout(() => resolve(false), LOCAL_COPY_MS)),
  ]);
}
function copyText(value) {
  const text = String(value == null ? "" : value);
  return tryLocalCopy(text).then((done) => {
    if (done) return;
    return new Promise((resolve, reject) => {
      const id = ++copySeq;
      pendingCopies.set(id, { resolve, reject });
      post("copyToClipboard", { id, text });
      setTimeout(() => { if (pendingCopies.delete(id)) reject(new Error("copy timed out")); }, HOST_COPY_MS);
    });
  });
}

// A copy button says what happened: "Copied" only when the text really
// reached the clipboard, "Copy failed" when neither route took it. The
// label it returns to is the one it shipped with, not a hardcoded "Copy".
function wireCopy(button, value, label) {
  const idle = label || button.textContent || "Copy";
  let reset = 0;
  button.onclick = () => {
    const text = typeof value === "function" ? value() : value;
    clearTimeout(reset);
    copyText(text).then(
      () => { button.textContent = "Copied"; announce("Copied"); },
      () => { button.textContent = "Copy failed"; announce("Could not copy"); }
    ).then(() => {
      reset = setTimeout(() => { button.textContent = idle; }, 1200);
    });
  };
  return button;
}
