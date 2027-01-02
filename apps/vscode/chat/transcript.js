// The messages a chat shows, and every change a running turn makes to them.
const path = require("path");

const { addToolImages, appendReplyText, argImages, extractDirectionCheckpoint, isWriteTool, resultImages, savedImages, toolFilePath, uid } = require("../session-history");
const { MAX_TOOL_STEPS, normalizeTool, toolLabel } = require("../event-format");
const { ANY_PATH, IMAGE_PATH, OUTPUT_PATH, OUTPUT_TYPES, addToolFiles, findPaths, mentionedPaths } = require("../tool-files");

const newMessage = (role, fields = {}) => ({ id: uid(role), role, content: "", ...fields, createdAt: new Date().toISOString() });
const newAssistant = () => newMessage("assistant", { reasoning: "", events: [], status: "running" });

class Transcript {
  constructor(chat) {
    this.chat = chat;
    this.messages = [];
    this.reply = 0; // model requests so far: events of one request share its number
    this.endTurn();
  }

  // Shows another chat's messages; nothing of the old turn carries over.
  replace(messages) {
    this.messages = messages;
    this.endTurn();
  }

  endTurn() {
    this.activeId = "";
    this.pruneId = "";
    this.blockEnded = false;
  }

  startTurn(prompt, attachments) {
    const user = newMessage("user", { content: prompt, ...(attachments.length ? { attachments } : {}) });
    const assistant = newAssistant();
    this.messages.push(user, assistant);
    this.activeId = assistant.id;
    this.blockEnded = false;
    return { user, assistant };
  }

  notice(content) {
    const message = newMessage("assistant", { id: uid("notice"), content, events: [], status: "done", local: true });
    this.messages.push(message);
    this.chat.post({ type: "message", message });
  }

  // The answer the turn is on.
  get active() { return this.messages.find((message) => message.id === this.activeId); }

  // The answer new text belongs to: once one block has ended, a new one opens.
  output() {
    if (!this.active || !this.blockEnded) return this.active;
    const assistant = newAssistant();
    this.messages.push(assistant);
    this.activeId = assistant.id;
    this.blockEnded = false;
    this.chat.post({ type: "message", message: assistant });
    return assistant;
  }

  changed(message = this.active) { this.chat.post({ type: "messageUpdate", message }); }

  appendAnswer(text) {
    const assistant = this.output();
    if (!assistant) return;
    assistant.content += text;
    this.chat.post({ type: "assistantDelta", id: assistant.id, text });
  }

  appendThinking(text) {
    if (!this.active) return;
    appendReplyText(this.active, "thinking", this.reply, text);
    this.changed();
  }

  endBlock(text) {
    const assistant = this.active;
    if (assistant) {
      if (text) assistant.content = text;
      assistant.status = "done";
      this.changed();
    }
    this.blockEnded = true;
  }

  addActivity(kind, name, status = "done", fields = {}) {
    if (!this.active) return;
    this.active.events = [...(this.active.events || []), { id: uid(kind), kind, name, status, ...fields }];
    this.changed();
  }

  startPrune(name, detail) {
    if (this.pruneId) this.finishPrune("done", "");
    this.pruneId = uid("prune");
    this.addActivity("prune", name, "running", { id: this.pruneId, detail });
  }

  finishPrune(status, detail) {
    const item = this.active?.events?.find((event) => event.id === this.pruneId);
    if (item) {
      item.status = status;
      item.detail = detail || item.detail;
      this.changed();
    }
    this.pruneId = "";
  }

  // A step inside a running call (an explorer's read or search), shown under
  // that call's row while the chat goes on.
  toolProgress(rawTool, text) {
    const tool = normalizeTool(rawTool);
    const item = this.active?.events?.find((event) => event.kind === "tool" && event.id === tool.id);
    if (!item) return;
    const shots = savedImages(text);
    if (shots.length) {
      // A picture just taken: show it now, while the call still runs.
      if (addToolImages(item, shots, this.chat.meta.cwd).length) this.changed();
    } else if (text) {
      item.steps = [...(item.steps || []), text].slice(-MAX_TOOL_STEPS);
      this.chat.meta.status = `${toolLabel(tool.name)}: ${text}`;
      this.changed();
      this.chat.postMeta();
    }
  }

  toolCalled(rawTool) {
    this.updateTool(rawTool, "Running", () => {});
  }

  toolFinished(rawTool) {
    this.updateTool(rawTool, "Finished", (item, tool) => {
      item.status = "done";
      item.result = tool.result || "";
      this.showToolOutput(item);
    });
  }

  toolFailed(rawTool, error) {
    this.updateTool(rawTool, "Tool failed:", (item, tool) => {
      item.status = "error";
      item.result = error || tool.result || "Tool failed";
    });
  }

  updateTool(rawTool, verb, apply) {
    const assistant = this.active;
    if (!assistant) return;
    const { meta } = this.chat;
    const tool = normalizeTool(rawTool);
    meta.status = `${verb} ${tool.name || "tool"}`;
    const item = this.toolItem(assistant, tool);
    if (tool.args) item.args = tool.args;
    addToolImages(item, argImages(item), meta.cwd);
    if (item.name === "direction_checkpoint") meta.direction = extractDirectionCheckpoint(item.args) || meta.direction;
    if (verb !== "Running" && item.startedAt && item.ms == null) item.ms = Date.now() - item.startedAt;
    apply(item, tool);
    this.changed();
    this.chat.postMeta();
  }

  toolItem(assistant, tool) {
    const events = assistant.events = assistant.events || [];
    const known = events.find((event) => event.id === tool.id && event.kind === "tool");
    if (known) return known;
    // Text streamed before a call is the model talking between steps, not the answer.
    if (assistant.content) {
      events.push({ id: uid("text"), kind: "text", reply: this.reply, text: assistant.content });
      assistant.content = "";
    }
    const item = { id: tool.id || `tool-${Date.now()}`, kind: "tool", reply: this.reply, name: tool.name || "tool", args: tool.args, status: "running", result: "", startedAt: Date.now() };
    events.push(item);
    return item;
  }

  // The pictures and files a finished call made.
  showToolOutput(item) {
    const { cwd } = this.chat.meta;
    addToolImages(item, resultImages(item), cwd);
    // The session log cannot tell which of these the call made, so the
    // journal keeps them for when the chat is reloaded.
    const since = (item.startedAt || Date.now()) - 1000;
    for (const image of addToolImages(item, mentionedPaths(item, cwd, IMAGE_PATH), cwd, since)) this.journal(item, "screenshot", image);
    if (isWriteTool(item.name)) this.showFiles(item, [toolFilePath(item, cwd)].filter((file) => file && OUTPUT_TYPES.test(file)), since, true);
    else this.showFiles(item, mentionedPaths(item, cwd, OUTPUT_PATH), since);
  }

  // Puts files the agent produced on a call and in the journal, so their
  // cards survive a reload.
  showFiles(item, paths, since, createdOnly = false) {
    const added = addToolFiles(item, paths, this.chat.meta.cwd, since, createdOnly);
    for (const file of added) this.journal(item, "file", file);
    return added;
  }

  journal(item, what, file) {
    this.chat.recordEvent({ kind: "tool_progress", tool: { ID: item.id, Name: item.name }, text: `[${what} saved to ${file.path}]` });
  }

  // The answer names what it made; any file created in this turn counts,
  // whatever its type.
  showAnswerFiles(assistant) {
    const { cwd } = this.chat.meta;
    const calls = toolCalls(assistant);
    const item = calls[calls.length - 1];
    if (!item || !assistant.content) return;
    const shown = new Set(calls.flatMap((event) => [...(event.files || []), ...(event.images || [])].map((file) => file.path)));
    for (const event of calls) if (isWriteTool(event.name)) shown.add(path.resolve(toolFilePath(event, cwd) || "."));
    const named = findPaths(assistant.content, ANY_PATH, [cwd || "."]).filter((file) => !shown.has(file));
    this.showFiles(item, named, (Date.parse(assistant.createdAt) || Date.now()) - 1000, true);
  }
}

function toolCalls(message) {
  return (message?.events || []).filter((event) => event.kind === "tool");
}

module.exports = { Transcript, toolCalls };
