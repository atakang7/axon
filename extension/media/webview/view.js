// Switching views and starting a new chat.

function setView(view) {
  ui.view = view;
  persist();
  if (view === "context") loadContext();
  render();
  if (view === "activity") activityParts.search.focus();
  else if (view === "context") els.context.focus();
  else els.prompt.focus();
}
function newChat() {
  // A new chat never stops a running turn: the extension opens it in the
  // idle chat, so this view keeps its turn and its draft untouched.
  if (state.busy) { post("newChat"); return; }
  ui.view = "chat";
  els.prompt.value = "";
  pendingAttachments = [];
  forceBottom = true;
  post("newChat");
  onPromptInput();
  render();
  els.prompt.focus();
}
