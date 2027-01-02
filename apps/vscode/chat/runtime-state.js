// The runtime's state, as the names and defaults the chat view reads.
const vscode = require("vscode");

const DEFAULT_CONTEXT_LIMIT = 1000000;

function metaFromState(state, chat) {
  const session = state.session || {};
  return {
    status: chat.busy ? chat.meta.status || "Working" : "Ready",
    ...modelMeta(state, chat),
    ...toolMeta(state),
    sessionId: session.id || "",
    sessionPath: session.path || "",
    sessionTitle: session.title || "New chat",
    cwd: session.cwd || chat.cwd(),
    turn: session.turn || 0,
    messageCount: session.messages || 0,
    edits: session.edits || [],
    task: session.task || null,
    sessions: withCurrent(state.session_items || [], session),
    usage: state.usage ? { ...state.usage, lastPrompt: chat.meta.usage?.lastPrompt || 0, lastCompletion: chat.meta.usage?.lastCompletion || 0 } : chat.meta.usage,
    goal: state.goal || null,
    tracePath: chat.tracePath
  };
}

function modelMeta(state, chat) {
  return {
    provider: state.provider || "",
    model: state.model || "",
    prunerProvider: state.pruner_provider || "",
    pruner: state.pruner_model || "",
    explorerProvider: state.explorer_provider || "",
    explorer: state.explorer_model || "",
    explorerModels: state.explorer_models || [],
    pruneMode: state.prune_mode || "moderate",
    checkpointTokens: state.checkpoint_tokens || 0,
    contextLimit: typeof state.context_limit === "number" ? state.context_limit : DEFAULT_CONTEXT_LIMIT,
    checkpoints: state.checkpoints || 0,
    providers: state.providers || {},
    favorites: state.favorites || [],
    route: state.route || "",
    routeChosen: state.route_chosen === true,
    openrouter: Boolean(state.openrouter),
    reasoningEffort: state.reasoning_effort || "",
    temperature: typeof state.temperature === "number" ? state.temperature : null,
    modelControls: Array.isArray(state.model_controls) ? state.model_controls : [],
    modelOptions: state.model_options && typeof state.model_options === "object" ? state.model_options : {},
    vision: chat.models.canSee(state.model || "", state.vision)
  };
}

function toolMeta(state) {
  return {
    browser: Boolean(state.browser),
    browserAvailable: state.browser_available !== false,
    mentor: Boolean(state.mentor),
    mentorSite: state.mentor_site || "chatgpt",
    mentorAvailable: state.mentor_available !== false,
    maximizer: Boolean(state.maximizer),
    agile: vscode.workspace.getConfiguration("axon").get("mode", "default") === "agile"
  };
}

// A chat not saved yet is missing from the list; it still belongs at the top.
function withCurrent(sessions, session) {
  if (!session.path || sessions.some((item) => item.path === session.path)) return [...sessions];
  return [{ ...session, current: true }, ...sessions];
}

module.exports = { metaFromState };
