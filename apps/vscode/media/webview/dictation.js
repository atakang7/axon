// Voice input.

// Dictation: the host relays audio to the speech gateway; partials carry the
// whole transcript so far, so dictation owns one span of the prompt.

const dictation = { on: false, span: null, stream: null, ctx: null, proc: null, source: null };
function dictBegin() {
  const v = els.prompt.value, a = els.prompt.selectionStart == null ? v.length : els.prompt.selectionStart, b = els.prompt.selectionEnd == null ? a : els.prompt.selectionEnd;
  dictation.span = { before: v.slice(0, a), after: v.slice(b) };
}
function dictWrite(text, final) {
  if (!dictation.span) dictBegin();
  const t = String(text || "").trim(), d = dictation.span;
  const pre = t && d.before && d.before.slice(-1).trim() ? " " : "";
  const post2 = final && t && d.after && d.after.charAt(0).trim() ? " " : "";
  const head = d.before + pre + t + post2;
  els.prompt.value = head + d.after;
  els.prompt.selectionStart = els.prompt.selectionEnd = head.length;
  onPromptInput();
  if (final) { dictation.span = null; els.prompt.focus(); }
}
function setMic(on, disabled, host) {
  if (on && !dictation.on) dictBegin();
  dictation.on = on;
  els.mic.classList.toggle("recording", on);
  els.mic.setAttribute("aria-pressed", String(on));
  els.mic.disabled = Boolean(disabled);
  if (!on || host) stopCapture(); else if (!dictation.stream) startCapture();
}
async function startCapture() {
  try { dictation.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false }); }
  catch { setMic(false, false); post("dictationAbort"); return; }
  dictation.ctx = new AudioContext({ sampleRate: 48000 });
  dictation.source = dictation.ctx.createMediaStreamSource(dictation.stream);
  const ratio = 48000 / 16000;
  dictation.proc = dictation.ctx.createScriptProcessor(4096, 1, 1);
  dictation.proc.onaudioprocess = (e) => {
    const input = e.inputBuffer.getChannelData(0), n = Math.floor(input.length / ratio), out = new Int16Array(n);
    for (let i = 0; i < n; i++) { const s = Math.max(-1, Math.min(1, input[Math.floor(i * ratio)])); out[i] = s < 0 ? s * 0x8000 : s * 0x7fff; }
    let bytes = ""; for (let i = 0; i < out.length; i++) bytes += String.fromCharCode(out[i] & 0xff, (out[i] >> 8) & 0xff);
    post("dictationChunk", { data: btoa(bytes) });
  };
  dictation.source.connect(dictation.proc); dictation.proc.connect(dictation.ctx.destination);
}
function stopCapture() {
  for (const k of ["proc", "source"]) if (dictation[k]) { dictation[k].disconnect(); dictation[k] = null; }
  if (dictation.stream) { dictation.stream.getTracks().forEach((t) => t.stop()); dictation.stream = null; }
  if (dictation.ctx) { dictation.ctx.close(); dictation.ctx = null; }
}
