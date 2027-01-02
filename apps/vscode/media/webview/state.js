// What the view knows and how it talks to the extension host.

const vscode = acquireVsCodeApi();
const saved = (vscode.getState && vscode.getState()) || {};

const STREAM_CADENCES = [
  { id: "realtime", label: "Real-time (instant)", ms: 0 },
  { id: "balanced", label: "Balanced (120ms)", ms: 120 },
  { id: "calm", label: "Calm (300ms)", ms: 300 },
  { id: "low", label: "Low CPU (1s)", ms: 1000 },
];
const cadenceMs = (id) => (STREAM_CADENCES.find((x) => x.id === id) || STREAM_CADENCES[1]).ms;

let state = { messages: [], busy: false, meta: {}, events: [] };
const ui = {
  view: ["activity", "context"].includes(saved.view) ? saved.view : "chat",
  panel: "", // "", "history" or "settings"
  tab: "model",
  eventFilter: "all",
  eventQuery: "",
  historyQuery: "",
  menu: [],
  menuIndex: 0,
  busySince: 0,
  spin: 0,
  simple: Boolean(saved.simple),
  streamCadence: STREAM_CADENCES.some((x) => x.id === saved.streamCadence) ? saved.streamCadence : "balanced",
};
document.body.classList.toggle("simple", ui.simple);
const disclosure = new Map();
const models = { data: {}, provider: "", query: "", filter: "all", timer: 0, asked: "" };
const routes = { data: null, asked: "" };
// The context view: the next request as the model will see it.
const ctx = { data: null, busy: false, loading: false, filter: "all", query: "" };
let returnFocus = null;

const post = (type, payload) => vscode.postMessage(Object.assign({ type }, payload || {}));
