const test = require("node:test");
const assert = require("node:assert");
const { EventEmitter } = require("node:events");
const mic = require("../mic-capture");

function fakeChild() {
  const c = new EventEmitter();
  c.stdout = new EventEmitter(); c.stderr = new EventEmitter();
  c.killed = false; c.kill = () => { c.killed = true; };
  return c;
}

test("host capture is Windows-only", () => {
  assert.equal(mic.supported("win32"), true);
  assert.equal(mic.supported("linux"), false);
});

test("capture streams base64 PCM, signals ready, and reports early exits", () => {
  const child = fakeChild(); let args;
  const chunks = [], errors = []; let ready = 0;
  const cap = mic.startCapture({ spawn: (cmd, a) => { args = [cmd, ...a]; return child; }, onChunk: (b) => chunks.push(b), onReady: () => ready++, onError: (e) => errors.push(e) });
  assert.equal(args[0], "powershell.exe");
  assert.ok(Buffer.from(args.at(-1), "base64").toString("utf16le").includes("waveInOpen"));
  child.stderr.emit("data", Buffer.from("ready\n"));
  child.stdout.emit("data", Buffer.from([1, 2, 3, 4]));
  assert.equal(ready, 1);
  assert.deepEqual(chunks, [Buffer.from([1, 2, 3, 4]).toString("base64")]);
  child.stderr.emit("data", Buffer.from("waveInOpen failed: 2\n"));
  child.emit("exit", 2);
  assert.deepEqual(errors, ["waveInOpen failed: 2"]);
  cap.stop();
  assert.ok(child.killed);
});

test("stopping is not an error", () => {
  const child = fakeChild(); const errors = [];
  const cap = mic.startCapture({ spawn: () => child, onChunk() {}, onError: (e) => errors.push(e) });
  cap.stop(); child.emit("exit", 1);
  assert.deepEqual(errors, []);
});
