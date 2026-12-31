const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const assert = require("node:assert");

const root = path.resolve(__dirname, "..");

// The files vsce actually ships. Anything they require at load time must be in
// that list too, or activation throws before a single webview is registered and
// the view looks like it "does not open".
const scriptsIn = (dir) => fs.readdirSync(path.join(root, dir)).filter((file) => /\.c?js$/.test(file)).map((file) => path.posix.join(dir, file));
const SHIPPED = [...scriptsIn(".").filter((file) => !file.startsWith("playwright")), ...scriptsIn("chat"), ...scriptsIn("mentor-bridge")];

function ignorePatterns() {
  return fs
    .readFileSync(path.join(root, ".vscodeignore"), "utf8")
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith("#"));
}

function isStripped(relative) {
  return ignorePatterns().some((pattern) => {
    if (pattern.endsWith("/**")) {
      const dir = pattern.slice(0, -3);
      return relative === dir || relative.startsWith(`${dir}/`);
    }
    return relative === pattern;
  });
}

test("every module the shipped extension requires is packaged", () => {
  for (const file of SHIPPED) {
    const source = fs.readFileSync(path.join(root, file), "utf8");
    for (const match of source.matchAll(/require\("(\.[^"]+)"\)/g)) {
      const joined = path.posix.join(path.posix.dirname(file), match[1]);
      const target = /\.c?js$/.test(joined) ? joined : `${joined}.js`;
      assert.ok(fs.existsSync(path.join(root, target)), `${file} requires ${match[1]}, which does not exist`);
      assert.ok(
        !isStripped(target),
        `${file} requires ${target}, but .vscodeignore strips it from the package: the installed ` +
          "extension throws on load and never registers its view. Move the module out of an ignored directory."
      );
    }
  }
});

test("the entry point and every file it loads are packaged", () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(root, "package.json"), "utf8"));
  const main = pkg.main.replace(/^\.\//, "");
  assert.ok(fs.existsSync(path.join(root, main)), `package.json main ${pkg.main} does not exist`);
  assert.ok(!isStripped(main), `package.json main ${main} is excluded by .vscodeignore`);
});

test("the chat page inlines every file in media/webview, once", () => {
  const { SCRIPTS, STYLES } = require("../webview-html.js");
  const listed = [...SCRIPTS.map((name) => `${name}.js`), ...STYLES.map((name) => `${name}.css`)];
  assert.deepEqual(listed.sort(), fs.readdirSync(path.join(root, "media", "webview")).sort());
});
