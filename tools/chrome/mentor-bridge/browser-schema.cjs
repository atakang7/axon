// The browser server's tool schemas.

"use strict";

const { HUBS } = require("./hub-config.cjs");

const BROWSER_TOOLS = [
  {
    name: "new_page",
    description: "new_page(url) → tab",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string", description: "URL to open" },
        background: { type: "boolean", description: "Open without stealing active tab focus" },
      },
      required: ["url"],
    },
  },
  {
    name: "navigate_page",
    description: "navigate_page(url|back|forward|reload)",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string" },
        type: { type: "string", enum: ["url", "back", "forward", "reload"] },
        ignoreCache: { type: "boolean" },
      },
    },
  },
  {
    name: "list_pages",
    description: "list_pages() → tabs",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "select_page",
    description: "select_page(pageId)",
    inputSchema: {
      type: "object",
      properties: {
        pageId: { type: "number" },
      },
      required: ["pageId"],
    },
  },
  {
    name: "focus_tab",
    description: "focus_tab(pageId)",
    inputSchema: {
      type: "object",
      properties: {
        pageId: { type: "number", description: "Optional tab pageId (defaults to the currently selected Axon tab)" },
        waitMs: { type: "number", description: "Optional ms to let visibility/focus handlers settle after focusing (default 400, max 3000)" },
      },
    },
  },
  {
    name: "play_media",
    description: "play_media(url?, pageId?) → Start audio/video playback in Chrome with a real user gesture (bypasses autoplay policy). Use this for music, radio, YouTube, or any media playback.",
    inputSchema: {
      type: "object",
      properties: {
        url: { type: "string", description: "Optional URL to open in the selected tab first" },
        pageId: { type: "number", description: "Optional tab pageId (defaults to the selected tab)" },
      },
    },
  },
  {
    name: "close_page",
    description: "close_page(pageId)",
    inputSchema: {
      type: "object",
      properties: { pageId: { type: "number" } },
      required: ["pageId"],
    },
  },
  {
    name: "take_snapshot",
    description: "take_snapshot(selector?) → page text + element ids",
    inputSchema: { type: "object", properties: { selector: { type: "string", description: "CSS selector of the region to read" }, full: { type: "boolean", description: "Whole page, ignore open dialog (bigger output)" } } },
  },
  {
    name: "take_screenshot",
    description: "take_screenshot() → PNG",
    inputSchema: {
      type: "object",
      properties: {
        filePath: { type: "string", description: "Optional destination path for the PNG screenshot" },
      },
    },
  },
  {
    name: "click",
    description: "click(id|selector|label)",
    inputSchema: {
      type: "object",
      properties: {
        uid: { type: "string", description: "Element UID like 'e4' or CSS selector" },
        dblClick: { type: "boolean" },
        button: { type: "string", enum: ["left", "right"], description: "\"right\" = right-click / context menu (oncontextmenu handlers fire). Use it whenever the task says right-click." },
        dialog: { type: "string", enum: ["accept", "dismiss"], description: "How to answer a native alert/confirm/prompt this action opens (default accept). The result names the dialog." },
      },
      required: ["uid"],
    },
  },
  {
    name: "hover",
    description: "hover(id|selector|label) → what appeared",
    inputSchema: {
      type: "object",
      properties: { uid: { type: "string" } },
      required: ["uid"],
    },
  },
  {
    name: "drag",
    description: "drag(from, to)",
    inputSchema: {
      type: "object",
      properties: { from: { type: "string" }, to: { type: "string" } },
      required: ["from", "to"],
    },
  },
  {
    name: "fill",
    description: "fill(field, value)",
    inputSchema: {
      type: "object",
      properties: {
        uid: { type: "string" },
        value: { type: "string" },
        submitKey: { type: "string", description: "Optional key to press after filling, e.g. 'Enter'" },
      },
      required: ["uid", "value"],
    },
  },
  {
    name: "upload_file",
    description: "upload_file(input, path)",
    inputSchema: { type: "object", properties: { uid: { type: "string" }, path: { type: "string", description: "Absolute local path" }, pageId: { type: "number" } }, required: ["path"] },
  },
  {"name":"form_autopilot","description":"Fastest way through any form or multi-step application. Give ALL answers up front; it runs every screen itself (matches questions by label, fills text/dropdowns/choices, uploads files, checks consent boxes, clicks Next/Continue/Submit) until the confirmation. It returns early only for questions it has no answer for, page errors, or a stuck screen: then call it again with just the missing answers (filled fields are kept). Draft the answers from the user facts BEFORE the page loads. Keys are short question phrases (\"first name\", \"last name\", \"email\", \"phone\", \"country\", \"city\", \"current job title\", \"years of experience\", \"highest degree\", \"authorized to work\", \"sponsorship\", \"notice period\", \"salary\", \"how did you hear\", \"linkedin\", \"gender\"...); values are the answer or option text.","inputSchema":{"type":"object","properties":{"answers":{"type":"object","description":"{question phrase: answer}. Use specific phrases (\"first name\", not \"name\")."},"files":{"type":"object","description":"{file field phrase: absolute path}, e.g. {\"resume\": \"C:/.../cv.pdf\"}"},"submit":{"type":"boolean","description":"Allow the final Submit/Apply click (default true; the user authorized it)."},"pageId":{"type":"number"}},"required":["answers"]}},
  {
    name: "batch",
    description: "batch([actions]) → results",
    inputSchema: {
      type: "object",
      properties: {
        actions: {
          type: "array",
          items: {
            type: "object",
            properties: { tool: { type: "string", description: "Any browser tool name, e.g. fill_form, click, upload_file, press_key, navigate_page" }, args: { type: "object" } },
            required: ["tool"],
          },
        },
      },
      required: ["actions"],
    },
  },
  {
    name: "fill_form",
    description: "fill_form(fields) → filled",
    inputSchema: {
      type: "object",
      properties: {
        elements: {
          type: "array",
          items: {
            type: "object",
            properties: { uid: { type: "string" }, value: { type: "string" } },
            required: ["uid", "value"],
          },
        },
      },
      required: ["elements"],
    },
  },
  {
    name: "type_text",
    description: "type_text(text)",
    inputSchema: {
      type: "object",
      properties: {
        text: { type: "string" },
        uid: { type: "string" },
        submitKey: { type: "string" },
      },
      required: ["text"],
    },
  },
  {
    name: "press_key",
    description: "press_key(key)",
    inputSchema: {
      type: "object",
      properties: { key: { type: "string" }, dialog: { type: "string", enum: ["accept", "dismiss"], description: "How to answer a native alert/confirm/prompt this action opens (default accept). The result names the dialog." }, },
      required: ["key"],
    },
  },
  {
    name: "wait_for",
    description: "wait_for(text)",
    inputSchema: {
      type: "object",
      properties: {
        text: { type: "string" },
        timeout: { type: "number" },
      },
      required: ["text"],
    },
  },
  {
    name: "evaluate_script",
    description: "evaluate_script(function) → result",
    inputSchema: {
      type: "object",
      properties: {
        function: { type: "string", description: "JS function or expression, e.g. '() => document.title'" },
        filePath: { type: "string", description: "Optional: save the result (a string as-is, anything else as JSON) to this local file; only its size is returned." },
        timeout: { type: "number", description: "Optional, with filePath: seconds the script may run (default 300)." },
      },
      required: ["function"],
    },
  },
  {
    name: "list_console_messages",
    description: "list_console_messages() → logs",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "list_network_requests",
    description: "list_network_requests() → requests",
    inputSchema: { type: "object", properties: {} },
  },
];
const PC_AND_LAB = ["pc", "lab"].every((n) => HUBS.some((h) => h.name === n));

// With more than one Chrome, the tools that open or pick a tab also pick the browser.
if (HUBS.length > 1) for (const t of BROWSER_TOOLS) if (/^(new_page|select_page|focus_tab|list_pages)$/.test(t.name)) {
  t.inputSchema.properties.browser = { type: "string", enum: HUBS.map((h) => h.name), description: `Which Chrome.${PC_AND_LAB ? " Is this a site or app the user makes, changed or deployed (their own site, a page to check, test or debug)? Then lab, even at a public address. Anything else, or it needs the user's sign-in: pc." : ""} Later calls stay in it until you pick another.` };
  // Asked for on every new page, so the choice is made and not skipped; a call without it still gets the default.
  if (t.name === "new_page") t.inputSchema.required = [...(t.inputSchema.required || []), "browser"];
}

// batch actions name a real tool: a free-form name invites invented ones.
{ const b = BROWSER_TOOLS.find((t) => t.name === "batch"); const it = b && b.inputSchema.properties.actions.items; if (it) { it.properties.tool.enum = BROWSER_TOOLS.map((t) => t.name).filter((n) => n !== "batch"); it.required = ["tool", "args"]; } }

module.exports = { BROWSER_TOOLS };
