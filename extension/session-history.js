// Turns an axon session log into chat messages. Shared by the VS Code extension and the lab UI (standard-ui),
// so both show the same history.
"use strict";
const path = require("path");
const os = require("os");
const fs = require("fs");
const crypto = require("crypto");

// appendReplyText extends the thinking or text of the current model reply, or
// starts it, so each reply's reasoning stays where it happened in the flow.
function appendReplyText(message, kind, reply, text) {
  const events = message.events || (message.events = []);
  const last = events[events.length - 1];
  if (last && last.kind === kind && last.reply === reply) last.text += text;
  else if (text) events.push({ id: uid(kind), kind, reply, text });
}

function readSessionHistory(sessionPath) {
  const session = JSON.parse(fs.readFileSync(sessionPath, "utf8"));
  const messages = [];
  const calls = new Map();
  let assistant;
  let reply = 0;
  for (const item of session.messages || []) {
    if (item.role === "system") {
      const reverted = sessionContent(item.content).match(/^\[the edit to (.+) was reverted;/);
      if (reverted) {
        const revertedPath = reverted[1];
        const write = messages.flatMap((message) => message.events || []).reverse().find((event) =>
          event.kind === "tool" && isWriteTool(event.name) && path.resolve(toolFilePath(event, session.cwd || "")) === path.resolve(revertedPath)
        );
        if (write) {
          write.status = "reverted";
          if (write.change) write.change.undoable = false;
        }
        messages.push({ id: item.id || uid("undo"), role: "assistant", content: "", notice: `Reverted ${revertedPath}.`, events: [], status: "done", createdAt: session.started_at || "", local: true });
        assistant = undefined;
      }
      continue;
    }
    if (item.role === "user") {
      const parsed = splitAttachedFiles(sessionContent(item.content));
      const attachments = buildMessageAttachments(item.images || [], parsed.files);
      messages.push({ id: item.id || uid("user"), role: "user", content: parsed.text, ...(attachments.length ? { attachments } : {}), createdAt: session.started_at || "" });
      assistant = undefined;
      continue;
    }
    if (item.role === "assistant") {
      // One block per turn; each assistant message is one model reply in it.
      if (!assistant) {
        assistant = { id: item.id || uid("assistant"), role: "assistant", content: "", events: [], status: "done", createdAt: session.started_at || "" };
        messages.push(assistant);
      }
      reply++;
      if (item.reasoning) appendReplyText(assistant, "thinking", reply, item.reasoning);
      if (assistant.content) {
        assistant.events.push({ id: uid("text"), kind: "text", reply: reply - 1, text: assistant.content });
        assistant.content = "";
      }
      const content = sessionContent(item.content);
      if (content && (item.tool_calls || []).length) assistant.events.push({ id: uid("text"), kind: "text", reply, text: content });
      else if (content) assistant.content = content;
      for (const call of item.tool_calls || []) {
        const name = call.function?.name || call.name || "tool";
        const rawArgs = call.function?.arguments || call.arguments || "";
        const event = { id: call.id || uid("tool"), kind: "tool", reply, name, args: rawArgs, result: "", status: "done" };
        assistant.events.push(event);
        if (call.id) calls.set(call.id, event);
      }
      continue;
    }
    if (item.role === "tool") {
      const event = calls.get(item.tool_call_id);
      if (event) {
        event.result = sessionContent(item.content);
        // The log records whether the call failed; a command's own exit code
        // shows on its row, and words like "error" in output are just output.
        event.status = item.tool_failed ? "error" : "done";
        // The message's own images come first: a synced session points them at this machine's copies.
        addToolImages(event, [...(item.images || []), ...argImages(event), ...resultImages(event)], session.cwd);
      }
    }
  }
  attachWriteEdits(messages, session);
  let direction = null;
  for (const m of messages) {
    for (const ev of m.events || []) {
      if (ev.kind === "tool" && ev.name === "direction_checkpoint") {
        const parsed = extractDirectionCheckpoint(ev.args);
        if (parsed) direction = parsed;
      }
    }
  }
  return {
    title: session.title || path.basename(sessionPath, path.extname(sessionPath)), cwd: session.cwd || "",
    turn: session.turn || messages.filter((message) => message.role === "user").length,
    messageCount: (session.messages || []).length,
    edits: Array.isArray(session.edits) ? session.edits : [],
    direction,
    messages: messages.slice(-160)
  };
}

function editPath(edit) {
  return edit?.Path || edit?.path || "";
}

function attachWriteEdits(messages, session) {
  const cwd = session.cwd || "";
  const edits = Array.isArray(session.edits) ? session.edits : [];
  const writes = messages.flatMap((message) => (message.events || []).filter((event) => event.kind === "tool" && isWriteTool(event.name)));
  const available = new Set(edits.map((_, index) => index));
  for (let writeIndex = writes.length - 1; writeIndex >= 0; writeIndex--) {
    const event = writes[writeIndex];
    const filePath = toolFilePath(event, cwd);
    if (!filePath) continue;
    let editIndex = -1;
    for (let index = edits.length - 1; index >= 0; index--) {
      if (available.has(index) && path.resolve(editPath(edits[index])) === path.resolve(filePath)) {
        editIndex = index;
        break;
      }
    }
    if (editIndex < 0) continue;
    available.delete(editIndex);
    event.change = changeForEvent(session, event, cwd, edits[editIndex], editIndex);
  }
}

// Tools that change a file: the standard edit and write_file, and the old
// write of sessions recorded before axon 2.28.
const WRITE_TOOLS = new Set(["write", "edit", "write_file"]);

function isWriteTool(name) {
  return WRITE_TOOLS.has(name);
}

function toolFilePath(event, cwd) {
  const args = parseArgs(event.args);
  const candidate = args.path || args.file;
  if (!candidate) return "";
  return path.isAbsolute(candidate) ? candidate : path.join(cwd, candidate);
}

function changeForEvent(session, event, cwd, edit, editIndex) {
  const filePath = toolFilePath(event, cwd);
  if (!filePath || !edit) return undefined;
  const before = edit?.Before ?? edit?.before ?? "";
  let after = "";
  let exists = true;
  try { after = fs.readFileSync(filePath, "utf8"); } catch { exists = false; }
  const delta = lineDelta(before, after);
  return {
    path: filePath,
    name: path.basename(filePath),
    relative: cwd ? path.relative(cwd, filePath) : filePath,
    added: delta.added,
    removed: delta.removed,
    exists,
    editIndex,
    undoable: editIndex === (session.edits || []).length - 1
  };
}

function lineDelta(before, after) {
  const left = String(before).split(/\r?\n/);
  const right = String(after).split(/\r?\n/);
  let start = 0;
  while (start < left.length && start < right.length && left[start] === right[start]) start++;
  let leftEnd = left.length - 1;
  let rightEnd = right.length - 1;
  while (leftEnd >= start && rightEnd >= start && left[leftEnd] === right[rightEnd]) {
    leftEnd--;
    rightEnd--;
  }
  return { removed: Math.max(0, leftEnd - start + 1), added: Math.max(0, rightEnd - start + 1) };
}

function parseArgs(raw) {
  if (!raw) return {};
  if (typeof raw === "object") return raw;
  try { return JSON.parse(raw); } catch { return {}; }
}

function sessionContent(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part) => typeof part === "string" ? part : part?.text || part?.content || "").filter(Boolean).join("\n");
}

function uid(prefix) { return `${prefix}-${Date.now().toString(36)}-${crypto.randomBytes(4).toString("hex")}`; }

const MAX_IMAGE_BYTES = 8 * 1024 * 1024;

const IMAGE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".webp", ".gif"]);

function isImageExtension(filePath) {
  return IMAGE_EXTENSIONS.has(path.extname(String(filePath || "")).toLowerCase());
}

function mimeForImage(filePath) {
  const ext = path.extname(String(filePath || "")).toLowerCase();
  return ({ ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif" })[ext] || "image/png";
}

function inspectAttachmentPath(filePath, allowImageKind = true) {
  try {
    const stat = fs.statSync(filePath);
    if (!stat.isFile()) return null;
    const isImg = isImageExtension(filePath);
    let preview = "";
    if (isImg && stat.size <= MAX_IMAGE_BYTES) {
      const buf = fs.readFileSync(filePath);
      preview = `data:${mimeForImage(filePath)};base64,${buf.toString("base64")}`;
    }
    return {
      path: filePath,
      name: path.basename(filePath),
      kind: isImg && allowImageKind !== false ? "image" : "file",
      isImageFile: isImg,
      size: stat.size,
      preview
    };
  } catch {
    return null;
  }
}

function buildMessageAttachments(images = [], files = []) {
  const out = [];
  for (const imgPath of images) {
    const info = inspectAttachmentPath(imgPath, true);
    out.push(info || { path: imgPath, name: path.basename(String(imgPath)), kind: "image", size: 0, preview: "" });
  }
  for (const fPath of files) {
    const info = inspectAttachmentPath(fPath, false);
    out.push(info ? { ...info, kind: "file", preview: "" } : { path: fPath, name: path.basename(String(fPath)), kind: "file", size: 0, preview: "" });
  }
  return out;
}

function splitAttachedFiles(content) {
  const raw = String(content || "");
  const match = raw.match(/^(?:([\s\S]*?)\n\n)?Attached files:\n((?:- .+(?:\n|$))+)$/);
  if (!match) return { text: raw, files: [] };
  const files = match[2].trim().split("\n").map((line) => line.replace(/^- /, "").trim()).filter(Boolean);
  return { text: match[1] || "", files };
}

// Images a tool call takes or looks at, shown in the chat under its row. An
// event carries only { path, name, key }; the view asks for the pixels once per
// key (readToolImage), so streaming text never resends a picture.
const MAX_TOOL_IMAGES = 12;

const SAVED_IMAGE = /\[screenshot saved to ([^\]]+)\]/g;

// Tools whose output only lists or quotes file names.
const NOT_VISUAL = new Set(["read", "read_file", "search", "grep", "glob", "write", "edit", "write_file", "todo_write", "explore"]);

// localPath resolves a path as a tool printed it. Network paths are refused:
// a URL without its scheme looks like one, and asking Windows about it hangs.
function localPath(raw, cwd) {
  if (!raw || /^[\\/]{2}/.test(raw)) return "";
  // Git Bash prints C:\x as /c/x.
  const native = process.platform === "win32" ? raw.replace(/^\/([a-z])\//i, "$1:/") : raw;
  return path.resolve(cwd || ".", native.replace(/^~(?=[\\/])/, os.homedir()));
}

function savedImages(text) {
  return [...String(text || "").matchAll(SAVED_IMAGE)].map((match) => match[1].trim());
}

// addToolImages puts the images that exist on the event and returns the new
// ones. newerThan keeps only files written since then.
function addToolImages(event, paths, cwd, newerThan = 0) {
  const added = [];
  for (const raw of paths) {
    if (!raw || !isImageExtension(raw)) continue;
    const file = localPath(raw, cwd);
    if (!file) continue;
    if ((event.images || []).length >= MAX_TOOL_IMAGES) break;
    try {
      const stat = fs.statSync(file);
      if (!stat.isFile() || stat.mtimeMs < newerThan) continue;
      const key = `${file}@${stat.mtimeMs}`;
      if ((event.images || []).some((image) => image.key === key)) continue;
      const image = { path: file, name: path.basename(file), key };
      event.images = [...(event.images || []), image];
      added.push(image);
    } catch { /* not on disk */ }
  }
  return added;
}

// The images a call was given (view_image, artifacts for a judge), known the
// moment it starts. A screenshot's own destination is not there yet.
function argImages(event) {
  if (NOT_VISUAL.has(event.name) || event.name === "take_screenshot") return [];
  const found = [];
  const walk = (value) => {
    if (typeof value === "string") { if (value.length < 1000 && isImageExtension(value)) found.push(value); }
    else if (value && typeof value === "object") Object.values(value).forEach(walk);
  };
  const { command, ...rest } = parseArgs(event.args);
  walk(rest);
  return found;
}

// The images a finished call reports having saved.
function resultImages(event) {
  const found = [];
  if (event.name === "screenshot") {
    try { for (const shot of JSON.parse(String(event.result).replace(/^\[#[^\]]*\]\s*/, "").split("\n")[0]).results || []) found.push(shot.file); } catch { /* an error text */ }
  }
  if (event.name === "take_screenshot") found.push(parseArgs(event.args).filePath);
  if (!NOT_VISUAL.has(event.name)) found.push(...savedImages(event.result));
  return found;
}

function extractDirectionCheckpoint(rawArgs) {
  const args = parseArgs(rawArgs);
  if (!args || (!args.intent && !Array.isArray(args.checkpoints))) return null;
  const checkpoints = Array.isArray(args.checkpoints)
    ? args.checkpoints.slice(0, 8).map((c, idx) => ({
        id: String(c?.id || `m${idx + 1}`),
        title: String(c?.title || "").slice(0, 140),
        status: ["pending", "active", "done", "redirected"].includes(c?.status) ? c.status : "pending",
        note: c?.note ? String(c.note).slice(0, 180) : ""
      })).filter((c) => c.title)
    : [];
  const comparison = args.comparison && Array.isArray(args.comparison.options) && args.comparison.options.length
    ? {
        question: String(args.comparison.question || "Choose architectural direction:").slice(0, 160),
        options: args.comparison.options.slice(0, 4).map((o) => ({
          label: String(o?.label || "").slice(0, 60),
          summary: String(o?.summary || "").slice(0, 180),
          recommended: Boolean(o?.recommended)
        })).filter((o) => o.label)
      }
    : null;
  return {
    intent: String(args.intent || "").slice(0, 200),
    lane: ["fast", "frontier", "maximizer"].includes(args.lane) ? args.lane : "frontier",
    confidence: typeof args.confidence === "number" ? Math.max(0, Math.min(100, Math.round(args.confidence))) : null,
    reviewerTier: args.reviewer_tier ? String(args.reviewer_tier).slice(0, 80) : "",
    checkpoints,
    comparison
  };
}

module.exports = { IMAGE_EXTENSIONS, MAX_IMAGE_BYTES, MAX_TOOL_IMAGES, NOT_VISUAL, SAVED_IMAGE, WRITE_TOOLS, addToolImages, appendReplyText, argImages, attachWriteEdits, buildMessageAttachments, changeForEvent, editPath, extractDirectionCheckpoint, inspectAttachmentPath, isImageExtension, isWriteTool, lineDelta, localPath, mimeForImage, parseArgs, readSessionHistory, resultImages, savedImages, sessionContent, splitAttachedFiles, toolFilePath, uid };
