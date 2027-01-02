// What the user can change about how a chat runs. Every change waits for the
// turn to end; those the runtime reads only at startup restart it.
const vscode = require("vscode");

class Settings {
  constructor(chat) {
    this.chat = chat;
  }

  async set(command, payload) {
    this.chat.requireIdle();
    await this.chat.command(command, payload);
  }

  selectModel(provider, model) { return this.set("select_model", { provider, model }); }
  selectPruner(provider, model) { return this.set("select_pruner", { provider, model }); }
  selectExplorer(provider, model) { return this.set("select_explorer", { provider, model }); }
  setPruneMode(mode) { return this.set("set_prune_mode", { mode }); }
  setContextLimit(tokens) { return this.set("set_context_limit", { tokens }); }

  async setReasoningEffort(effort) {
    const value = String(effort || "");
    await this.set("set_reasoning_effort", { reasoning_effort: value });
    this.chat.meta.reasoningEffort = value;
    this.chat.hydrate();
  }

  async setModelOpts(patch = {}) {
    const payload = {};
    if (patch.options && typeof patch.options === "object") payload.options = patch.options;
    if ("temperature" in patch) payload.temperature = patch.temperature;
    if (patch.clearTemperature || patch.clear_temperature) payload.clear_temperature = true;
    if (typeof patch.reasoningEffort === "string") payload.reasoning_effort = patch.reasoningEffort;
    await this.set("set_model_opts", payload);
    this.chat.hydrate();
  }

  async setBrowser(on) {
    await this.set("set_browser", { on: Boolean(on) });
    await this.chat.restart();
  }

  async setMentor({ on, provider, maximizer } = {}) {
    const payload = {};
    if (typeof on === "boolean") payload.on = on;
    if (provider) payload.provider = String(provider);
    if (typeof maximizer === "boolean") payload.maximizer = maximizer;
    await this.set("set_mentor", payload);
    await this.chat.restart();
  }

  async toggleAgile() {
    this.chat.requireIdle();
    const config = vscode.workspace.getConfiguration("axon");
    const next = config.get("mode", "default") === "agile" ? "default" : "agile";
    await config.update("mode", next, vscode.ConfigurationTarget.Global);
    await this.chat.restart();
    this.chat.transcript.notice(next === "agile" ? "Agile mode on: short structured thinking, fast actions." : "Agile mode off.");
  }
}

module.exports = { Settings };
