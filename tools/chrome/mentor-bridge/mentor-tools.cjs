// The mentor server's tools: their schemas and what each call does.

"use strict";

const fs = require("node:fs");

const { BROTHER_KEY, BROTHER_TITLE, brotherThreadKey } = require("./session.cjs");
const { BROTHER_PATH } = require("./paths.cjs");
const { trace } = require("./trace.cjs");
const { ensureHubRunning } = require("./hub-client.cjs");
const { IMAGE_RE } = require("./judge-page.cjs");
const { closeJudgeTab, sessionLastUrls } = require("./judge-tabs.cjs");
const {
  isStrongReply,
  pollJudgeViaExtension,
  sendPromptViaExtension,
  submitPromptViaExtension,
} = require("./judge-ask.cjs");
const { askBrother } = require("./brother.cjs");
const { packArtifacts, synthesizeMaximizer } = require("./council.cjs");

let councilDeadStreak = 0;

const MENTOR_TOOLS = [
  {
    name: "brother",
    description: "Your brother: ChatGPT, with the user's memory, taste, email and connected accounts, web search, deep research, image generation and code execution. One persistent chat for the whole task, or a fresh one per new_chat call. Returns its answer; on visual/taste and contract work the reply opens with YES or NOT YET.",
    inputSchema: {
      type: "object",
      properties: {
        prompt: { type: "string", description: "What you need from your brother." },
        artifacts: { type: "array", items: { type: "string" }, description: "Local file paths: text inlined, screenshots attached as images." },
        new_chat: { type: "boolean", description: "true = this question gets its own fresh ChatGPT chat and its answer comes back from there; several new_chat calls in one reply run in parallel, one chat each. Use it for each independent job (one item, batch or session per chat). Default false: your one ongoing chat." },
      },
      required: ["prompt"],
    },
  },
  {
    name: "council_status",
    description: "Cheap health check: whether the council can be reached (hub up, Chrome extension connected). Fails when it cannot be reached.",
    inputSchema: { type: "object", properties: {} },
  },
  {
    name: "council",
    description: "Pragmatic reasoners (Claude + Gemini, plus ChatGPT unless judges is narrowed) with no memory of the user. Asks them simultaneously in background tabs, waiting up to 2 minutes, and returns their replies; appends 'Answer in 3 strong sentences, condense as much as you can.' to the prompt. Two modes via continue_thread: false (default) = a fresh chat per question; true = continues the same multi-turn thread.",
    inputSchema: {
      type: "object",
      properties: {
        prompt: { type: "string", description: "Your targeted, concise prompt (<120 words) sent to all 3 judges." },
        artifacts: { type: "array", items: { type: "string" }, description: "Optional local file paths: text files are inlined below your prompt; screenshots (.png/.jpg/.webp) are attached as images the judges can see, so for anything visual send a screenshot and ask what is wrong with it" },
        continue_thread: { type: "boolean", description: "false (default) = temporary disposable chat (fresh clean slate). true = long-context iterative mode (continues the active multi-turn conversation thread across turns)." },
        judges: { type: "array", items: { type: "string", enum: ["chatgpt", "claude", "gemini"] }, description: "Defaults to all 3 ['chatgpt', 'claude', 'gemini']. Narrow only if the user explicitly asked for one specific AI." },
      },
      required: ["prompt"],
    },
  },
  {
    name: "direction_checkpoint",
    description: "Publish a plain-language Direction Checkpoint & Comparison Artifact to the axon UI: intent, checkpoints with status, optional comparison options with one recommended, confidence, lane, reviewer tier.",
    inputSchema: {
      type: "object",
      properties: {
        intent: { type: "string", description: "One-line plain-language North Star" },
        lane: { type: "string", enum: ["fast", "frontier", "maximizer"] },
        confidence: { type: "integer", description: "Current confidence 0-100" },
        reviewer_tier: { type: "string" },
        checkpoints: {
          type: "array",
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              title: { type: "string" },
              status: { type: "string", enum: ["pending", "active", "done", "redirected"] },
              note: { type: "string" },
            },
            required: ["id", "title", "status"],
          },
        },
        comparison: {
          type: "object",
          properties: {
            question: { type: "string" },
            options: {
              type: "array",
              items: {
                type: "object",
                properties: {
                  label: { type: "string" },
                  summary: { type: "string" },
                  recommended: { type: "boolean" },
                },
                required: ["label", "summary"],
              },
            },
          },
        },
      },
      required: ["intent", "checkpoints"],
    },
  },
];

async function handleMentorTool(name, args = {}, opts = {}) {
  // brother has its own key and tab group: council's throwaway ChatGPT chats
  // used to reload brother's tab and overwrite its saved thread URL.
  const sessionKey = opts.brother ? brotherThreadKey() : (process.env.AXON_SESSION_KEY || process.cwd());
  if (name === "council_status") {
    const st = await ensureHubRunning();
    if (!st || !st.extensionConnected) throw new Error("council unreachable: Chrome extension is not connected (is Chrome running?)");
    return "council reachable: extension " + (st.extensionVersion || "connected");
  }
  if (name === "direction_checkpoint") {
    return JSON.stringify({ recorded: true, checkpoint: args });
  }
  if (name === "brother") {
    // Speed contract: brother is on the agent's critical path, so it answers
    // fast and short, strongest take first (bench: docs/plans/bridge-shared-group-prewarm.md).
    const knowMe = "Hey brother, it's me. You know me from our chats and your memory: my taste, how high I set the bar and the mistakes I keep sending back. I need you fast: answer right away, no long deliberation. Your strongest take goes in the first line, then only what backs it; skip caveats, recaps and alternatives you would not pick. Keep the prose under " + (Number(process.env.AXON_BROTHER_MAX_WORDS) || 250) + " words. Be candid, and when one of my own principles is behind a call, say which. Answer what this message asks, in the shape it asks for; earlier formats don't carry over. When I ask for a plan or a first version of something to build, write the important code yourself, in full, ready to paste and run, not a spec or numbers: the one building it is a small model and its code won't come close to yours. Paste the code right in your reply as code blocks; never as files, downloads or links, because I only get the text of your message.\n\n";
    // A new_chat job is self-contained: its prompt goes as written, with no "answer fast" preamble.
    const prompt = (args.prompt || "").startsWith("You are my brother") || args.new_chat === true ? args.prompt : knowMe + (args.prompt || "");
    const site = process.env.MENTOR_BROTHER || "chatgpt";
    if (site === "chatgpt") {
      if (args.action !== "poll" && !String(args.prompt || "").trim()) throw new Error("prompt is required for brother");
      const r = await askBrother(args.action || "ask", packArtifacts(prompt, args.artifacts || []), {
        ...opts, newChat: args.new_chat === true, callStartMs: Date.now(), images: (args.artifacts || []).filter((p) => IMAGE_RE.test(String(p))),
      });
      const text = synthesizeMaximizer([r], args.action || "ask");
      if (!r.ok) throw new Error(`HARD FAIL: brother did not answer. Do not proceed on this.\n\n${text}`);
      return text;
    }
    const key = brotherThreadKey();
    // One brother chat per workspace, kept across runs: the same chat every time.
    let saved = {};
    try { saved = JSON.parse(fs.readFileSync(BROTHER_PATH, "utf8")); } catch { /* none yet */ }
    sessionLastUrls[key] = sessionLastUrls[key] || {};
    if (!sessionLastUrls[key][site] && saved[key]) sessionLastUrls[key][site] = saved[key];
    const bopts = { ...opts, brother: true, groupKey: BROTHER_KEY, groupTitle: BROTHER_TITLE, groupColor: "blue" };
    let out = await handleMentorTool("council", { ...args, prompt, judges: [site], continue_thread: true, full: true }, bopts);
    // brother thinks long on first versions: collect a cut-off reply from the
    // same chat instead of letting the agent re-send into it (judge t6).
    if (args.action !== "poll" && /Partial: still writing/.test(out)) {
      out = await handleMentorTool("council", { action: "poll", judges: [site], continue_thread: true, full: true }, bopts).catch(() => out);
    }
    if (sessionLastUrls[key][site] && sessionLastUrls[key][site] !== saved[key]) {
      saved[key] = sessionLastUrls[key][site];
      try { fs.writeFileSync(BROTHER_PATH, JSON.stringify(saved, null, 2) + "\n"); } catch { /* best effort */ }
    }
    return out;
  }
  if (name === "council" || name === "ideal_maximizer" || name === "mentor_consult") {
    const action = args.action || "ask";
    const rawTargets = args.judges || args.providers || (args.provider ? [args.provider] : null);
    const targets = Array.isArray(rawTargets) && rawTargets.length ? rawTargets : ["chatgpt", "claude", "gemini"];
    const rawPrompt = String(args.prompt || args.brief || "").trim();
    const condensedPrompt = rawPrompt && !args.full && !/\b(sentences?|words?|paragraphs?|bullets?|one line|brief(ly)?|concise(ly)?)\b/i.test(rawPrompt)
      ? `${rawPrompt}\n\nAnswer right away, no long deliberation. Lead with your single strongest take, then only what backs it; under ${Number(process.env.AXON_COUNCIL_MAX_WORDS) || 150} words.`
      : rawPrompt;
    const textBody = packArtifacts(condensedPrompt, args.artifacts || []);
    if (action !== "poll" && !textBody) {
      throw new Error(`prompt is required for council action='${action}'`);
    }
    const continueThread = Boolean(args.continue_thread);
    const images = (args.artifacts || []).filter((p) => IMAGE_RE.test(String(p)));
    const mergedOpts = {
      ...opts,
      images,
      continueThread,
      timeoutMs: args.wait_ms || opts.timeoutMs,
      prompt: textBody,
    };

    if (action === "send") {
      const results = await Promise.all(targets.map((site) =>
        submitPromptViaExtension(site, textBody, sessionKey, mergedOpts)
          .catch((err) => ({ ok: false, status: "failed", site, error: err.message }))
      ));
      return synthesizeMaximizer(results, "send");
    }

    if (action === "poll") {
      const results = await Promise.all(targets.map((site) =>
        pollJudgeViaExtension(site, sessionKey, mergedOpts)
          .catch((err) => ({ ok: false, status: "failed", site, error: err.message }))
      ));
      if (!opts.brother && !continueThread) {
        await Promise.all(results.filter((r) => r && r.tabId != null && r.status !== "streaming" && r.status !== "waiting")
          .map((r) => closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts)));
      }
      return synthesizeMaximizer(results, "poll");
    }

    // Circuit breaker: two asks in a row with no judge answering means the
    // council is down; fail fast instead of costing the agent minutes each call.
    if (councilDeadStreak >= 2 && !opts.callExtension) {
      return "# Frontier Council — unavailable\n\nThe last two council calls got no answer from any judge, so council is treated as down for this session. Do not call it again; say in your report what was not reviewed, and use your own checks.";
    }
    // No cross-axon lock: each session owns its own tabs, so asks run in parallel.
    return await (async () => {
      // Quorum & wall-clock guard:
      // - For 2-judge council (Claude + Gemini), wait for both while healthy,
      //   but once 1 gives a strong answer start a 25s grace window so one slow
      //   or rate-limited tab never freezes the agent for 4-8 minutes.
      // - Never exceed councilMaxMs total for non-brother council calls.
      const councilStartMs = Date.now();
      const councilMaxMs = opts.brother ? 0 : Number(process.env.AXON_COUNCIL_MAX_MS || 135000);
      const maxRetries = opts.brother ? 2 : 1;
      const results = await new Promise((resolve) => {
        const out = targets.map((site) => ({ ok: false, status: "waiting", site }));
        const quorum = targets.length >= 3 ? 2 : 1;
        const graceMs = targets.length >= 3
          ? Number(process.env.AXON_COUNCIL_GRACE_MS || 10000)
          : Number(process.env.AXON_COUNCIL_PAIR_GRACE_MS || 15000);
        let settled = 0, answered = 0, grace = null, hardTimer = null, done = false;
        const finish = () => {
          if (done) return;
          done = true;
          clearTimeout(grace);
          clearTimeout(hardTimer);
          resolve(out.slice());
        };
        if (councilMaxMs > 0) hardTimer = setTimeout(finish, councilMaxMs);
        // 20 s cutoff: judges still thinking by then are ignored; answers so far are the verdict.
        let cutoff = false;
        const cutoffMs = opts.brother ? 0 : Number(process.env.AXON_COUNCIL_CUTOFF_MS || 20000);
        const cutoffTimer = cutoffMs > 0 ? setTimeout(() => { cutoff = true; if (answered >= 1) finish(); }, cutoffMs) : null;
        cutoffTimer?.unref?.();
        const attempt = async (site, n) => {
          const remaining = councilMaxMs > 0 ? (councilMaxMs - (Date.now() - councilStartMs)) : 0;
          const callOpts = councilMaxMs > 0
            ? { ...mergedOpts, timeoutMs: Math.min(mergedOpts.timeoutMs || 120000, Math.max(15000, remaining - 2000)) }
            : mergedOpts;
          let r = await sendPromptViaExtension(site, textBody, sessionKey, callOpts)
            .catch((err) => ({ ok: false, status: "failed", site, error: err.message }));
          if (r && r.ok && !isStrongReply(r.reply)) r = { ...r, ok: false, status: "failed", error: `weak/error reply: ${String(r.reply || "").slice(0, 120)}` };
          const leftMs = councilMaxMs > 0 ? (councilMaxMs - (Date.now() - councilStartMs)) : 999999;
          if ((!r || !r.ok) && n < maxRetries && !done && leftMs > 25000) {
            trace("retry", site, n + 1, r?.error);
            return attempt(site, n + 1);
          }
          return { ...r, attempts: n + 1 };
        };
        targets.forEach((site, i) => {
          attempt(site, 0)
            .then((r) => {
              out[i] = r;
              settled++;
              if (r && r.ok && r.reply) answered++;
              if (done && !opts.brother && !continueThread && r && r.tabId != null && r.status !== "streaming") {
                closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts);
              }
              if (settled === targets.length || (cutoff && answered >= 1)) finish();
              else if (answered >= quorum && !grace) grace = setTimeout(finish, graceMs);
            });
        });
      });
      if (!opts.brother && !continueThread) {
        await Promise.all(results.filter((r) => r && r.tabId != null && r.status !== "streaming")
          .map((r) => closeJudgeTab(r.tabId, r.site, sessionKey, mergedOpts)));
      }
      councilDeadStreak = results.some((r) => r && r.ok && r.reply) ? 0 : councilDeadStreak + 1;
      const strong = results.filter((r) => r && r.ok && isStrongReply(r.reply)).length;
      const minStrong = 1;
      const text = synthesizeMaximizer(results, "ask");
      if (strong < minStrong) throw new Error(`HARD FAIL: ${strong}/${targets.length} strong reviews after retries. Do not proceed on this.

${text}`);
      return text;
    })();
  }
  throw new Error(`Unknown council tool: ${name}`);
}

module.exports = { handleMentorTool, MENTOR_TOOLS };
