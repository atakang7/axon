// Sharpens browser tool descriptions in mentor-bridge.cjs so the model trusts action reports instead of re-verifying.
const fs = require("fs");
const f = process.argv[2];
let s = fs.readFileSync(f, "utf8");
if (s.includes("Trust this report as verification")) { console.log("already patched"); process.exit(0); }
const R = (a, b) => { const n = s.split(a).length - 1; if (n !== 1) throw new Error(`anchor x${n}: ${a.slice(0, 60)}`); s = s.replace(a, () => b); };

R(`    description: "Inspect interactive elements (assigning [e1], [e2]... UIDs) and visible text of the selected Cortex Tab Group page.",
    inputSchema: { type: "object", properties: {} },`,
`    description: "Read the page: interactive elements with [eN] UIDs (fields show value=) plus visible text. If a dialog is open, ONLY that dialog is listed. Pass selector to read one region (a list, a message). Snapshot once before acting on an unfamiliar page; never re-snapshot just to verify an action, since click/fill/press_key already report their result.",
    inputSchema: { type: "object", properties: { selector: { type: "string", description: "CSS selector of the region to read" }, full: { type: "boolean", description: "Whole page, ignore open dialog (bigger output)" } } },`);
R(`"Click an element on the selected Cortex page by UID (from take_snapshot) or CSS selector."`,
  `"Click by UID, CSS selector, or just the visible label (e.g. \"Issue refund\", \"Settings\") - no snapshot needed when you know the label. Waits up to 2.5s and returns what changed: dialog opened/closed, page alerts/toasts (e.g. 'Message sent' or an error), URL change. Trust this report as verification."`);
R(`"Fill an input, textarea, select, or contenteditable element by UID."`,
  `"Fill one input/textarea/select/contenteditable by UID, CSS selector, or its label (e.g. \"Amount\"); selects accept option text. Returns the value actually in the field; MISMATCH means it was rejected."`);
R(`"Fill multiple form elements at once."`,
  `"Fill several fields in ONE call (preferred for any form); uid may be the field label, selects take option text. Returns each field's actual value; MISMATCH means it was rejected."`);
R(`"Press a keyboard key (e.g. 'Enter', 'Escape', 'ArrowDown', 'Tab') on the selected page."`,
  `"Press a key or combo on the focused element: 'Enter', 'Escape', 'Tab', 'Control+Enter'. Returns what changed (dialog/alert/URL)."`);
R(`"Run JavaScript inside the selected Cortex Tab Group page and return the serialized result."`,
  `"Run JavaScript in the page. Returns BLOCKED on CSP/Trusted-Types sites (Gmail, Google Docs, GitHub); then do not retry, use take_snapshot/click/fill."`);
fs.writeFileSync(f, s);
console.log("patched", f);
