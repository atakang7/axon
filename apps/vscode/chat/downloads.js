// Chrome saves to the Downloads folder without telling the runtime, so a turn
// that uses the browser shows whatever lands there.
const fs = require("fs");
const os = require("os");
const path = require("path");

const { BROWSER_ACTIONS, PARTIAL_DOWNLOAD } = require("../tool-files");
const { toolCalls } = require("./transcript");

const SETTLE_MS = 150;

class Downloads {
  constructor(chat) {
    this.chat = chat;
    this.dir = path.join(os.homedir(), "Downloads");
    this.watching = undefined;
  }

  watch() {
    this.stop();
    try {
      const watch = { known: new Set(fs.readdirSync(this.dir)), since: Date.now() - 1000, sessionPath: this.chat.sessionPath, pending: false };
      watch.watcher = fs.watch(this.dir, { persistent: false }, () => {
        clearTimeout(watch.timer);
        watch.timer = setTimeout(() => {
          if (this.watching !== watch) return;
          this.scan();
          if (!this.chat.busy) this.finish();
        }, SETTLE_MS);
      });
      watch.watcher.on("error", () => this.stop());
      this.watching = watch;
    } catch { /* no Downloads folder */ }
  }

  stop() {
    clearTimeout(this.watching?.timer);
    this.watching?.watcher?.close();
    this.watching = undefined;
  }

  // A large download may outlive the turn; keep watching until it lands.
  finish() {
    if (!this.watching?.pending) this.stop();
  }

  scan() {
    const watch = this.watching;
    if (!watch) return;
    const { chat } = this;
    if (!chat.busy && watch.sessionPath && watch.sessionPath !== chat.sessionPath) return this.stop();
    const message = chat.transcript.messages.filter((m) => m.role === "assistant").pop();
    const calls = toolCalls(message);
    if (!calls.some((event) => BROWSER_ACTIONS.has(event.name))) return;
    let names = [];
    try { names = fs.readdirSync(this.dir).filter((name) => !watch.known.has(name)); } catch { return; }
    watch.pending = names.some((name) => PARTIAL_DOWNLOAD.test(name));
    let changed = false;
    for (const name of names) {
      // Chrome holds the final name with an empty file until the data is in.
      if (PARTIAL_DOWNLOAD.test(name) || !chat.transcript.showFiles(calls[calls.length - 1], [path.join(this.dir, name)], watch.since).length) continue;
      watch.known.add(name);
      changed = true;
    }
    if (changed) chat.transcript.changed(message);
  }
}

module.exports = { Downloads };
