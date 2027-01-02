// What ACP says, in the words the chat's event handlers know.
const path = require("path");
const { pathToFileURL } = require("url");

// Axon's own events say what ACP has no word for. A tool's arguments and result
// come in the ACP message just before its event, and are put back together here.
class Words {
  constructor() { this.tools = new Map(); }

  update(update = {}) {
    const text = update.content?.text || "";
    switch (update.sessionUpdate) {
      case "agent_message_chunk": return { type: "event", event: { kind: "token", text } };
      case "agent_thought_chunk": return { type: "event", event: { kind: "reasoning", text } };
      case "user_message_chunk": return { type: "asked", text };
      case "tool_call":
        this.tools.set(update.toolCallId, { Args: update.rawInput });
        return undefined;
      case "tool_call_update":
        this.tools.set(update.toolCallId, { Result: update.rawOutput });
    }
    return undefined;
  }

  event(event) {
    if (!event) return undefined;
    if (["tool_call", "tool_result", "tool_error"].includes(event.kind) && event.tool) {
      event = { ...event, tool: { ...event.tool, ...this.tools.get(event.tool.ID) } };
      if (event.kind !== "tool_call") this.tools.delete(event.tool.ID);
    }
    return { type: "event", event };
  }
}

const link = (type, file) => ({ type, uri: pathToFileURL(file).href, name: path.basename(file) });

function promptBlocks({ text, images = [], files = [] }) {
  return [
    ...(text ? [{ type: "text", text }] : []),
    ...images.map((file) => link("image", file)),
    ...files.map((file) => link("resource_link", file))
  ];
}

module.exports = { Words, promptBlocks };
