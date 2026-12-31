// Reads the runtime's events: the Go field names, labels and the steps a tool
// call reported.
const { addToolImages, savedImages } = require("./media/session-history.js");
const { SAVED_FILE, addToolFiles } = require("./tool-files");

const MAX_TOOL_STEPS = 200;

function toolLabel(name) {
  return name ? name.charAt(0).toUpperCase() + name.slice(1) : "Tool";
}

// The session log keeps calls and results, not the steps inside a call; the
// event journal has them. Re-attach them so an Explore row still lists what
// the explorer did after the turn ends or the chat is reopened.
function attachToolSteps(messages, rows) {
  const steps = new Map();
  for (const row of rows) {
    if (row.kind !== "tool_progress" || !row.text) continue;
    const id = row.tool?.ID || row.tool?.id;
    if (!id) continue;
    if (!steps.has(id)) steps.set(id, []);
    steps.get(id).push(row.text);
  }
  if (!steps.size) return;
  for (const message of messages) {
    for (const event of message.events || []) {
      if (event.kind !== "tool" || !steps.has(event.id)) continue;
      const rows = steps.get(event.id);
      const texts = rows.filter((text) => !savedImages(text).length && !SAVED_FILE.test(text));
      if (texts.length) event.steps = texts.slice(-MAX_TOOL_STEPS);
      addToolImages(event, rows.flatMap(savedImages));
      addToolFiles(event, rows.map((text) => SAVED_FILE.exec(text)?.[1]).filter(Boolean));
    }
  }
}

function normalizeTool(tool) {
  return { id: tool.ID || tool.id || "", name: tool.Name || tool.name || "", args: tool.Args || tool.args || "", result: tool.Result || tool.result || "" };
}

function normalizeUsage(usage = {}) {
  return {
    prompt: usage.PromptTokens || usage.prompt_tokens || 0,
    completion: usage.CompletionTokens || usage.completion_tokens || 0,
    cost: usage.Cost || usage.cost || 0,
    cached: usage.CachedTokens || usage.cached_tokens || 0
  };
}

function pruneDetail(prune = {}) {
  const before = prune.Before || prune.before || 0;
  const after = prune.After || prune.after || 0;
  const rejected = (prune.Rejected || prune.rejected || []).length;
  const text = after ? `${before} to ${after} tokens` : before ? `${before} tokens` : "";
  return rejected ? `${text}, ${rejected} rejected` : text;
}

module.exports = { MAX_TOOL_STEPS, attachToolSteps, normalizeTool, normalizeUsage, pruneDetail, toolLabel };
