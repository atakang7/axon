// What each event of a running turn changes in the chat, one handler per kind.
const { normalizeUsage, pruneDetail } = require("../event-format");

// Parts of the reply. They arrive in a stream, so each posts only what it changed.
const replyEvents = {
  token(chat, event) {
    setStatus(chat, "Writing response", () => chat.transcript.appendAnswer(event.text || ""));
  },
  reasoning(chat, event) {
    setStatus(chat, "Reasoning", () => chat.transcript.appendThinking(event.text || ""));
  },
  assistant_end(chat, event) { chat.transcript.endBlock(event.text); },
  tool_call(chat, event) { chat.transcript.toolCalled(event.tool || {}); },
  tool_result(chat, event) { chat.transcript.toolFinished(event.tool || {}); },
  tool_error(chat, event) { chat.transcript.toolFailed(event.tool || {}, event.error || ""); },
  tool_progress(chat, event) { chat.transcript.toolProgress(event.tool || {}, event.text); }
};

// Steps of the turn itself.
const turnEvents = {
  turn_start({ meta }, event) {
    meta.turn = event.turn || meta.turn;
    meta.status = "Working";
  },
  api_call({ meta, transcript }) {
    transcript.reply++;
    meta.status = "Waiting for model";
  },
  // A checkpoint: the deciding model chooses what stays in context.
  prune_start({ meta, transcript }, event) {
    transcript.startPrune("Checkpoint", pruneDetail(event.prune));
    meta.status = "Checkpoint";
  },
  // Folding and input-budget compaction announce themselves with an info
  // event, or not at all, instead of prune_start.
  prune_end({ meta, transcript }, event) {
    if (!transcript.pruneId) transcript.startPrune("Context compacted", "");
    transcript.finishPrune("done", pruneDetail(event.prune));
    meta.status = "Working";
  },
  info(chat, event) {
    const text = event.text || "";
    const [prefix, show] = notices.find(([pattern]) => pattern.test(text)) || [];
    if (show) show(chat, text.replace(prefix, ""), text);
    else if (text) chat.transcript.addActivity("info", text);
  },
  error({ meta, transcript }, event) {
    const detail = event.err || event.error || event.text || "Runtime error";
    if (transcript.pruneId && /^pruner:/i.test(detail)) {
      transcript.finishPrune("error", detail);
      meta.status = "Pruning skipped; continuing";
    } else {
      transcript.addActivity("error", detail, "error");
    }
  },
  usage({ meta }, event) {
    const usage = normalizeUsage(event.usage);
    const previous = meta.usage || {};
    meta.usage = {
      ...previous,
      prompt: (previous.prompt || 0) + usage.prompt,
      completion: (previous.completion || 0) + usage.completion,
      cost: (previous.cost || 0) + usage.cost,
      cached: (previous.cached || 0) + usage.cached,
      requests: (previous.requests || 0) + 1,
      lastPrompt: usage.prompt,
      lastCompletion: usage.completion
    };
  }
};

// Info events that are more than a line of text, by how they begin.
const notices = [
  // A checkpoint that failed; rules keep the context in budget instead.
  [/^prune skipped:?\s*/i, ({ meta, transcript }, rest, text) => {
    if (transcript.pruneId) transcript.finishPrune("error", rest);
    else transcript.addActivity("info", text);
    meta.status = "Working";
  }],
  [/^input budget:\s*/i, ({ meta, transcript }, rest) => {
    transcript.startPrune("Compacting context", rest);
    meta.status = "Compacting context";
  }],
  // Finished runs or steps folded to cards; prune_end follows with the sizes.
  [/^context folded:\s*/i, ({ transcript }, rest) => transcript.startPrune("Folding finished work", rest.replace(/;.*$/, ""))],
  // The agent finished without proving its criteria; make that visible.
  [/^turn ended with the goal unproven:?\s*/i, ({ transcript }, rest) => transcript.addActivity("error", `Goal not proven: ${rest}`, "error")]
];

function setStatus(chat, status, apply) {
  const changed = chat.meta.status !== status;
  chat.meta.status = status;
  apply();
  if (changed) chat.postMeta();
}

function applyRuntimeEvent(chat, event) {
  if (Object.hasOwn(replyEvents, event.kind)) return replyEvents[event.kind](chat, event);
  if (Object.hasOwn(turnEvents, event.kind)) turnEvents[event.kind](chat, event);
  chat.postMeta();
}

module.exports = { applyRuntimeEvent };
