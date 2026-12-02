// Patch 4: when an action navigates or opens/closes a dialog, append the fresh scoped snapshot so the agent never needs a follow-up take_snapshot.
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
const done = s.includes("withAutoSnapshot");
const rep = (a, b) => { const n = s.split(a).length - 1; if (n !== 1) throw new Error(`anchor x${n}: ${a.slice(0, 80)}`); s = s.replace(a, () => b); };
if (!done) {
rep("async function handleCommand(cmd, params = {}) {", `async function withAutoSnapshot(text, change, params) {
  if (!/URL ->|dialog opened|dialog closed/.test(change)) return { text };
  try {
    const snap = await handleCommand("take_snapshot", { pageId: params.pageId });
    const body = String(snap?.text || "").split("\\n").filter((l) => !/^(PageId|Title):/.test(l)).join("\\n");
    return { text: text + "\\n\\nNow on page (fresh UIDs, no need to snapshot):\\n" + body };
  } catch { return { text }; }
}

async function handleCommand(cmd, params = {}) {`);
rep("    return { text: `${cmd === \"click\" ? \"Clicked\" : \"Hovered\"} [${params.uid}] (${res.result.tag}${res.result.text ? `: \"${res.result.text}\"` : \"\"})${cmd === \"click\" ? describeChange(before, after) : \"\"}` };",
    "    const chg = cmd === \"click\" ? describeChange(before, after) : \"\";\n    return withAutoSnapshot(`${cmd === \"click\" ? \"Clicked\" : \"Hovered\"} [${params.uid}] (${res.result.tag}${res.result.text ? `: \"${res.result.text}\"` : \"\"})${chg}`, chg, params);");
rep("    return { text: `Pressed ${combo} (${res?.result || \"ok\"})${describeChange(before, after)}` };",
    "    const chg = describeChange(before, after);\n    return withAutoSnapshot(`Pressed ${combo} (${res?.result || \"ok\"})${chg}`, chg, params);");
fs.writeFileSync(f, s);
console.log("patched", f);
}
