// Files and pictures the user adds to a message.
const crypto = require("crypto");
const fs = require("fs");
const path = require("path");
const vscode = require("vscode");

const { MAX_IMAGE_BYTES, inspectAttachmentPath, isImageExtension, mimeForImage } = require("../session-history");
const { sanitizeAttachmentName } = require("../tool-files");

class Attachments {
  constructor(chat) {
    this.chat = chat;
  }

  async pick() {
    const { vision, cwd } = this.chat.meta;
    const uris = await vscode.window.showOpenDialog({
      canSelectMany: true,
      canSelectFiles: true,
      canSelectFolders: false,
      openLabel: "Attach",
      defaultUri: vscode.Uri.file(cwd || this.chat.cwd()),
      filters: vision ? { "Images & Files": ["*"], "Images": ["png", "jpg", "jpeg", "webp", "gif"] } : { "Files": ["*"] }
    });
    this.add((uris || []).map((uri) => inspectAttachmentPath(uri.fsPath, vision)).filter(Boolean));
  }

  // Saves something pasted or dropped, which has no path of its own yet.
  stage({ data, name, mime } = {}) {
    const encoded = String(data || "");
    const bytes = Buffer.from(encoded, "base64");
    if (!bytes.length) return;
    if (bytes.length > MAX_IMAGE_BYTES) throw new Error("Attachment exceeds the 8 MB limit.");
    const dir = path.join(this.chat.effectiveEnv().AXON_DATA_DIR, "attachments"); // kept with the sessions, not in temp
    fs.mkdirSync(dir, { recursive: true });
    const safeName = sanitizeAttachmentName(name, mime);
    const target = path.join(dir, `${Date.now()}-${crypto.randomBytes(3).toString("hex")}-${safeName}`);
    fs.writeFileSync(target, bytes);
    const imageMime = String(mime || "").startsWith("image/") ? mime : isImageExtension(target) ? mimeForImage(target) : "";
    this.add([{
      path: target,
      name: safeName,
      kind: imageMime ? "image" : "file",
      size: bytes.length,
      preview: imageMime ? `data:${imageMime};base64,${encoded}` : ""
    }]);
  }

  add(items) {
    if (items.length) this.chat.post({ type: "attachmentsAdded", items });
  }
}

module.exports = { Attachments };
