const http = require("node:http");
const test = require("node:test");
const assert = require("node:assert");
const { Feedback, plug, pointedAt } = require("../feedback");

const until = async (ok) => { for (let i = 0; i < 200 && !ok(); i++) await new Promise((r) => setTimeout(r, 10)); assert.ok(ok()); };

async function daemon(t, news = []) {
  const got = { said: [], claimed: [], told: [], asked: [] };
  const server = http.createServer(async (req, res) => {
    let body = ""; for await (const c of req) body += c;
    if (req.url === "/v1/feedback") {
      got.said.push(JSON.parse(body));
      if (got.said.length === 1 && got.refuse) { res.statusCode = 409; return res.end("Which project is it?\n"); }
      return res.end(JSON.stringify({ line: "On it." }));
    }
    if (req.url === "/v1/feedback/told") { got.told.push(JSON.parse(body)); res.statusCode = 204; return res.end(); }
    if (req.url === "/v1/feedback/hold" && got.old) { res.statusCode = 404; return res.end(); }
    if (req.url === "/v1/feedback/claim" || req.url === "/v1/feedback/hold") {
      got.onHold?.();
      const { id } = JSON.parse(body); got.claimed.push(id);
      res.statusCode = id === 1 ? 409 : 204; return res.end();
    }
    got.asked.push(req.url);
    if (got.asked.length === 1) for (const n of news) {
      const s = `id: ${n.id}\ndata: ${JSON.stringify(n)}\n\n`; // cut in the middle, as networks do
      res.write(s.slice(0, 9)); await new Promise((r) => setTimeout(r, 5)); res.write(s.slice(9));
    }
    if (got.asked.length === 1) res.end();
    else res.write(": still here\n");
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  t.after(() => { server.closeAllConnections(); server.close(); });
  return { got, feedback: new Feedback({ base: `http://127.0.0.1:${server.address().port}` }) };
}

function editorHost(t, answers, picks = []) {
  const seen = { prompts: [], notes: [], opened: [], status: [] };
  const context = { subscriptions: [] };
  t.after(() => context.subscriptions.forEach((s) => s.dispose?.()));
  const note = async (line, ...buttons) => { seen.notes.push([line, ...buttons]); return picks.shift(); };
  return { seen, context, vscode: {
    window: {
      state: { focused: true },
      activeTextEditor: {
        selection: { start: { line: 1, character: 0 }, end: { line: 3, character: 0 }, isEmpty: false },
        document: { uri: { scheme: "file", fsPath: "/shop/cart.js" }, lineAt: () => ({ text: "b" }), getText: () => "b\nc\n" },
      },
      showInputBox: async (o) => { seen.prompts.push([o.prompt, o.value]); return answers.shift(); },
      setStatusBarMessage: (s) => seen.status.push(s), showInformationMessage: note, showWarningMessage: note,
    },
    commands: { registerCommand: (name, run) => { seen[name] = run; return { dispose() {} }; } },
    env: { openExternal: async (u) => seen.opened.push(u) }, Uri: { parse: (u) => u },
  } };
}

test("words about selected code reach the maker, and are kept when it is unclear", async (t) => {
  const { got, feedback } = await daemon(t); got.refuse = true;
  const { seen, context, vscode } = editorHost(t, ["simpler", "simpler, in shop"]);
  plug(vscode, context, feedback, 0);
  await seen["axon.change"]();
  assert.deepEqual(seen.prompts, [["What should change?", ""], ["Which project is it?", "simpler"]]);
  assert.equal(got.said[1].file, "/shop/cart.js");
  assert.equal(got.said[1].about, "lines 2-3 of /shop/cart.js:\nb\nc\n");
  assert.deepEqual(seen.status, ["Axon: On it."]);
});

test("news shows once, only if nothing else told it, and survives a cut", async (t) => {
  const { got, feedback } = await daemon(t, [
    { id: 1, line: "Heard already." },
    { id: 2, line: "The cart is ready.", url: "http://x/", card_id: "card-1", machine: "pc" },
  ]);
  const listen = feedback.listen.bind(feedback);
  feedback.listen = (signal, each) => listen(signal, each, 10);
  const { seen, context, vscode } = editorHost(t, ["bigger"], ["Change"]);
  plug(vscode, context, feedback, 0);
  await until(() => got.said.length === 1 && got.asked.length === 2);
  assert.deepEqual(seen.notes, [["The cart is ready.", "Open", "Change"]]);
  assert.deepEqual(got.said[0], { card_id: "card-1", machine: "pc", text: "bigger" });
  assert.equal(got.asked[1], "/v1/feedback/news?after=2");
  assert.deepEqual(got.told, [{ id: 2, reached: true }]);
});

const cart = { id: 2, line: "The cart is ready." };

test("news counts as told while it stands there, before anybody picks something", async (t) => {
  const { got, feedback } = await daemon(t, [cart]);
  const { context, vscode } = editorHost(t, []);
  vscode.window.showInformationMessage = () => new Promise(() => {});
  plug(vscode, context, feedback, 0);
  await until(() => got.told.length === 1);
  assert.deepEqual(got.told, [{ id: 2, reached: true }]);
});

test("news that could not be shown goes back, for whoever reaches the user", async (t) => {
  for (const show of [async () => { throw new Error("no window"); }, () => { throw new Error("no window"); }]) {
    const { got, feedback } = await daemon(t, [cart]);
    const { context, vscode } = editorHost(t, []);
    vscode.window.showInformationMessage = show;
    plug(vscode, context, feedback, 0);
    await until(() => got.told.length === 1);
    assert.deepEqual(got.told, [{ id: 2, reached: false }]);
  }
});

test("news goes back when they leave the editor just then", async (t) => {
  const { got, feedback } = await daemon(t, [cart]);
  const { seen, context, vscode } = editorHost(t, []);
  got.onHold = () => { vscode.window.state.focused = false; };
  plug(vscode, context, feedback, 0);
  await until(() => got.told.length === 1);
  assert.deepEqual([got.told, seen.notes], [[{ id: 2, reached: false }], []]);
});

test("a daemon from before still gets its claim", async (t) => {
  const { got, feedback } = await daemon(t, [cart]); got.old = true;
  const { seen, context, vscode } = editorHost(t, []);
  plug(vscode, context, feedback, 0);
  await until(() => seen.notes.length === 1);
  assert.deepEqual(got.claimed, [2]);
});

test("the daemon's address is a setting", async (t) => {
  const { got, feedback: { base } } = await daemon(t);
  const { seen, context, vscode } = editorHost(t, ["simpler"]);
  vscode.workspace = { getConfiguration: () => ({ get: (name) => name === "daemon" ? `${base}/` : undefined }) };
  plug(vscode, context);
  await seen["axon.change"]();
  assert.equal(got.said[0].text, "simpler");
});

test("without a selection it is about the current line", () => {
  const at = { line: 4, character: 2 };
  assert.equal(pointedAt({ selection: { start: at, end: at, isEmpty: true },
    document: { uri: { fsPath: "a.go" }, lineAt: () => ({ text: "  x := 1" }) } }), "line 5 of a.go:\nx := 1");
});
