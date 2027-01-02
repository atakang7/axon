// How each judge site (ChatGPT, Claude, Gemini) is driven: its address, selectors and
// model tiers, with the repairs saved to disk.

"use strict";

const fs = require("node:fs");

const { BOXES_PATH, CONFIG_DIR } = require("./paths.cjs");

const DEFAULT_BOXES = {
  version: 8,
  sites: {
    chatgpt: {
      name: "ChatGPT Web",
      host: "chatgpt.com",
      newUrl: "https://chatgpt.com/",
      newChat: "a[data-testid='create-new-chat-button'], button[data-testid='create-new-chat-button'], a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "paste",
      composer: "#prompt-textarea, div.ProseMirror[role='textbox'], [aria-label='Ask ChatGPT'], div[contenteditable='true'][id*='prompt'], textarea[placeholder*='Ask']",
      sendButton: "button[data-testid='send-button'], button[aria-label*='Send prompt' i], button[aria-label='Send'], form button[type='submit']",
      stopButton: "button[data-testid='stop-button'], button[aria-label*='Stop streaming' i], button[aria-label*='Stop generating' i], button[aria-label='Stop']",
      assistantTurn: "[data-response-body], [class*='MarkdownRoot-'], [class*='DilResponseRoot-'], [data-message-author-role='assistant'], article [data-message-author-role='assistant']",
      doneMarker: "button[aria-label='Read aloud'], button[aria-label='Feedback'], button[data-testid='copy-turn-action-button']",
      userMarker: "button[aria-label='Copy message'], [data-message-author-role='user']",
      modelBadge: "button[aria-label*='Select ChatGPT model' i], button[data-testid='model-switcher-dropdown-button'], button[aria-label*='Model selector' i]",
      frontierPatterns: ["select chatgpt model", "o3", "o4", "pro", "thinking", "gpt-5", "5.", "4.5", "chatgpt plus"],
      weakPatterns: ["mini", "instant", "3.5", "free"],
      preferredMenuTerms: ["Thinking", "Pro", "o3", "GPT-5"],
    },
    claude: {
      name: "Claude Web",
      host: "claude.ai",
      newUrl: "https://claude.ai/new",
      newChat: "a[href='/new'], a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "paste",
      composer: "[aria-label='Write your prompt to Claude'], div.ProseMirror[contenteditable='true'], fieldset div[contenteditable='true'], [data-testid='chat-input']",
      sendButton: "button[aria-label='Send message' i], button[data-testid='send-button']",
      stopButton: "button[aria-label*='Stop response' i], button[aria-label*='Stop' i], button[data-testid='stop-button']",
      assistantTurn: ".font-claude-response, .font-claude-message, [data-testid='assistant-message']",
      modelBadge: "button[aria-label^='Model:' i], button[data-testid='model-selector-dropdown']",
      frontierPatterns: ["opus", "sonnet", "extended", "thinking", "4.", "5."],
      weakPatterns: ["haiku"],
      preferredMenuTerms: ["Opus", "Sonnet"],
    },
    gemini: {
      name: "Gemini Web",
      host: "gemini.google.com",
      newUrl: "https://gemini.google.com/app",
      newChat: "[data-test-id='new-chat-button'] a, [data-test-id='new-chat-button'] button, a[aria-label='New chat'], button[aria-label='New chat']",
      preferredInjectMethod: "insertText",
      composer: "div[aria-label*='Enter a prompt' i], div.ql-editor[contenteditable='true'], rich-textarea div[contenteditable='true'], div[role='textbox'][contenteditable='true']",
      sendButton: "button.send-button, button[aria-label*='Send message' i], button[mattooltip*='Send' i]",
      stopButton: "button[aria-label='Stop response'], button[aria-label*='Stop response' i], button[aria-label*='Stop' i]",
      assistantTurn: "model-response, message-content, .model-response-text",
      modelBadge: "button[aria-label*='Open mode picker' i], button.input-area-switch, [data-test-id*='bard-mode-menu-button'], button[aria-label*='mode' i]",
      frontierPatterns: ["neon", "pro", "thinking", "ultra", "deep", "2.5 pro", "3 pro"],
      weakPatterns: ["flash-lite", "nano"],
      preferredMenuTerms: ["Neon", "Pro", "Thinking"],
    },
  },
};

function loadBoxes() {
  try {
    if (fs.existsSync(BOXES_PATH)) {
      const saved = JSON.parse(fs.readFileSync(BOXES_PATH, "utf8"));
      if (saved.version === DEFAULT_BOXES.version) {
        const merged = JSON.parse(JSON.stringify(DEFAULT_BOXES));
        for (const [k, v] of Object.entries(saved.sites || {})) {
          if (merged.sites[k]) Object.assign(merged.sites[k], v);
        }
        return merged;
      }
    }
    saveBoxes(DEFAULT_BOXES);
  } catch { /* fallback */ }
  return JSON.parse(JSON.stringify(DEFAULT_BOXES));
}

function saveBoxes(boxes) {
  fs.mkdirSync(CONFIG_DIR, { recursive: true });
  fs.writeFileSync(BOXES_PATH, JSON.stringify(boxes, null, 2) + "\n");
}

module.exports = { loadBoxes, saveBoxes, DEFAULT_BOXES };
