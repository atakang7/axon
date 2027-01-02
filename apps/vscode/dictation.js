const childProcess = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");
const micCapture = require("./mic-capture");

// Dictation reuses the Android Remote Workstation gateway's speech service.
// The gateway already owns the Claude voice token, the WebSocket relay and
// the PCM framing; Axon just opens a WS to it and pipes base64 16 kHz PCM
// chunks, the same protocol the phone app uses. Webviews are denied the
// mic, so where the host can record (Windows) it captures itself; elsewhere
// the webview captures and forwards chunks via dictationChunk messages.
class Dictation {
  constructor({ config, post, log, showError, WebSocket }) {
    this.config = config;
    this.post = post;
    this.log = log;
    this.showError = showError;
    this.WebSocket = WebSocket;
    this.ws = undefined;
    this.mic = undefined;
  }

  gatewayUrl() {
    return this.config().get("dictationGatewayUrl", "ws://127.0.0.1:8765");
  }

  gatewayToken() {
    const explicit = this.config().get("dictationToken", "").trim();
    if (explicit) return explicit;
    try {
      return fs.readFileSync(path.join(os.homedir(), ".android-remote-workstation", "token"), "utf8").trim();
    } catch { return ""; }
  }

  async start() {
    // The gateway keeps the socket open after speech_final, so each dictation
    // starts on a fresh connection rather than silently reusing a spent one.
    if (this.ws) { const old = this.ws; this.ws = undefined; try { old.close(); } catch {} }
    this.stopHostMic();
    const token = this.gatewayToken();
    if (!token) { this.showError("Axon: dictation gateway token not found. Configure axon.dictationToken or pair the Android Remote Workstation gateway."); this.post({ type: "dictationError", message: "no-token" }); return; }
    this.post({ type: "dictationState", recording: false, disabled: true });
    const WebSocketCtor = this.WebSocket || global.WebSocket || require("ws");
    const ws = new WebSocketCtor(this.gatewayUrl());
    this.ws = ws;
    ws.onopen = () => {
      ws.send(JSON.stringify({ type: "auth", token }));
      ws.send(JSON.stringify({ type: "speech_start", language: "en" }));
    };
    ws.onmessage = (event) => {
      let d;
      try { d = JSON.parse(typeof event.data === "string" ? event.data : event.data.toString()); } catch { return; }
      if (d.type === "speech_ready") this.startHostMic(ws);
      else if (d.type === "speech_partial") this.post({ type: "dictationPartial", text: d.text || "" });
      else if (d.type === "speech_final") { this.post({ type: "dictationFinal", text: d.text || "" }); if (this.ws === ws) this.ws = undefined; try { ws.close(); } catch {} }
      else if (d.type === "speech_error") this.failed(d.message || "speech error");
    };
    let failed = false;
    ws.onerror = () => { failed = true; this.failed(`speech gateway unreachable at ${this.gatewayUrl()}`); };
    ws.onclose = (event) => {
      if (this.ws !== ws && this.ws) return; // superseded by a newer dictation
      this.stopHostMic();
      this.ws = undefined;
      if (!failed && event && event.code === 1008) this.failed(`gateway rejected the pairing token (${event.reason || "1008"})`);
      else this.post({ type: "dictationState", recording: false, disabled: false });
    };
  }

  startHostMic(ws) {
    if (!micCapture.supported()) { this.post({ type: "dictationState", recording: true, disabled: false }); return; }
    this.stopHostMic();
    this.mic = micCapture.startCapture({
      spawn: childProcess.spawn,
      onChunk: (b64) => { if (this.ws === ws) this.forward(b64); },
      onReady: () => this.post({ type: "dictationState", recording: true, disabled: false, host: true }),
      onError: (message) => { this.mic = undefined; this.failed(`microphone: ${message}`); if (ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_abort" })); },
    });
  }

  stopHostMic() {
    if (this.mic) { this.mic.stop(); this.mic = undefined; }
  }

  failed(message) {
    this.stopHostMic();
    this.log(`[dictation] ${message}`);
    this.showError(`Axon dictation: ${message}`);
    this.post({ type: "dictationError", message });
    this.post({ type: "dictationState", recording: false, disabled: false });
  }

  forward(b64) {
    if (!this.ws || this.ws.readyState !== 1) return;
    this.ws.send(JSON.stringify({ type: "speech_chunk", data: b64 }));
  }

  async stop() {
    const ws = this.ws;
    this.stopHostMic();
    if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_stop" }));
    this.post({ type: "dictationState", recording: false, disabled: false });
  }

  async abort() {
    const ws = this.ws;
    this.stopHostMic();
    if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: "speech_abort" }));
    this.post({ type: "dictationState", recording: false, disabled: false });
  }
}

module.exports = { Dictation };
