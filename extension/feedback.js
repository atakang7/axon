// The editor plugin of axon feedback (internal/feedback). On any code, say what
// should change and the words go to the agent that made it. Finished work is
// told here when nothing else has told the user yet.
const DAEMON = "http://127.0.0.1:19336";
const GRACE = 10000; // the voice goes first
const SHOWN = 200;
const RETRY = 5000;

class Feedback {
  constructor({ base, fetch: get } = {}) {
    this.base = (base || DAEMON).replace(/\/+$/, "");
    this.fetch = get || globalThis.fetch;
  }

  post(path, body) {
    return this.fetch(this.base + path, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body), signal: AbortSignal.timeout(30000),
    });
  }

  // Resolves to the line to show. An error's message can be shown too.
  async say(words) {
    let res;
    try { res = await this.post("/v1/feedback", words); } catch { throw new Error("Axon isn't running on this computer."); }
    const body = await res.text();
    if (!res.ok) throw new Error(body.trim());
    return JSON.parse(body).line;
  }

  async claim(id) {
    try { return (await this.post("/v1/feedback/claim", { id })).ok; } catch { return false; }
  }

  // Like claim, for news that can still fail to show: told ends it. A daemon
  // from before there was a hold only knows the claim.
  async hold(id) {
    try {
      const res = await this.post("/v1/feedback/hold", { id });
      return res.status === 404 ? await this.claim(id) : res.ok;
    } catch { return false; }
  }

  // Without this the daemon takes the news back by itself after a while.
  async told(id, reached) {
    try { await this.post("/v1/feedback/told", { id, reached }); } catch { /* see above */ }
  }

  // Calls each for all news from now on, and catches up after a cut.
  async listen(signal, each, retry = RETRY) {
    let after = "";
    while (!signal.aborted) {
      try {
        const res = await this.fetch(`${this.base}/v1/feedback/news${after && `?after=${after}`}`, { signal });
        let rest = "";
        const decoder = new TextDecoder();
        if (res.ok) for await (const chunk of res.body) {
          const lines = (rest + decoder.decode(chunk, { stream: true })).split("\n");
          rest = lines.pop();
          for (const line of lines) {
            if (line.startsWith("id: ")) after = line.slice(4);
            else if (line.startsWith("data: ")) each(JSON.parse(line.slice(6)));
          }
        }
      } catch { /* the daemon is away: ask again */ }
      if (!signal.aborted) await new Promise((done) => {
        const timer = setTimeout(done, retry);
        signal.addEventListener("abort", () => { clearTimeout(timer); done(); }, { once: true });
      });
    }
  }
}

// What the maker needs to find the place.
function pointedAt(editor) {
  const { start, end } = editor.selection;
  const line = editor.document.lineAt(start.line);
  const text = editor.selection.isEmpty ? line.text.trim() : editor.document.getText(editor.selection);
  const last = end.character === 0 && end.line > start.line ? end.line - 1 : end.line;
  const where = last > start.line ? `lines ${start.line + 1}-${last + 1}` : `line ${start.line + 1}`;
  return `${where} of ${editor.document.uri.fsPath}:\n${text.slice(0, 4000)}`;
}

function plug(vscode, context, feedback, grace = GRACE) {
  feedback ??= new Feedback({ base: vscode.workspace.getConfiguration("axon").get("daemon") });
  const ask = async (words, prompt = "What should change?") => {
    let value = "";
    for (let note = prompt; ;) {
      value = await vscode.window.showInputBox({ prompt: note, value, ignoreFocusOut: true });
      if (!value?.trim()) return;
      try {
        vscode.window.setStatusBarMessage(`Axon: ${await feedback.say({ ...words, text: value })}`, 4000);
        return;
      } catch (err) { note = err.message; } // the words stay in the box
    }
  };
  context.subscriptions.push(vscode.commands.registerCommand("axon.change", () => {
    const editor = vscode.window.activeTextEditor;
    if (editor?.document.uri.scheme !== "file") return;
    return ask({ file: editor.document.uri.fsPath, about: pointedAt(editor) });
  }));

  const stop = new AbortController();
  context.subscriptions.push({ dispose: () => stop.abort() });
  const tell = async (news) => {
    if (stop.signal.aborted || !vscode.window.state.focused || !await feedback.hold(news.id)) return;
    // They may have left while the daemon was asked.
    if (stop.signal.aborted || !vscode.window.state.focused) return feedback.told(news.id, false);
    const answer = news.question ? "Answer" : "Change";
    const show = news.trouble ? vscode.window.showWarningMessage : vscode.window.showInformationMessage;
    let picked;
    try {
      picked = Promise.resolve(show(news.line, ...(news.url ? ["Open"] : []), answer));
      // It ends when they pick something, and at once when it cannot be shown.
      await Promise.race([picked, new Promise((r) => setTimeout(r, SHOWN))]);
    } catch { return feedback.told(news.id, false); }
    feedback.told(news.id, true);
    const pick = await picked;
    if (pick === "Open") await vscode.env.openExternal(vscode.Uri.parse(news.url));
    if (pick === answer) await ask({ card_id: news.card_id, machine: news.machine }, news.question ? news.line : undefined);
  };
  feedback.listen(stop.signal, (news) => { setTimeout(() => tell(news).catch(() => {}), grace); });
}

module.exports = { Feedback, plug, pointedAt };
