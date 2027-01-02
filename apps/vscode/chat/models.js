// The model catalog: search, favourites, provider routes, and which models see images.
class Models {
  constructor(chat) {
    this.chat = chat;
    this.vision = new Map(); // model id -> can it see images, as the catalog says
  }

  // The runtime's own word wins, then the catalog's, then the name.
  canSee(model, reported) {
    if (typeof reported === "boolean") return reported;
    return this.vision.has(model) ? this.vision.get(model) : inferModelVision(model);
  }

  async search(query, filter, provider) {
    const { meta } = this.chat;
    const res = await this.chat.command("models", { provider: provider || meta.provider || "", query: String(query || ""), filter: filter === "free" ? "free" : "" });
    const data = { ...(res.data || {}) };
    for (const item of [data.models, data.favorites, data.free].flatMap((list) => list || [])) {
      if (!item?.id) continue;
      if (typeof item.vision !== "boolean") item.vision = inferModelVision(item.id);
      this.vision.set(item.id, item.vision);
    }
    this.refreshVision();
    if (filter === "vision" && Array.isArray(data.models)) data.models = data.models.filter((m) => m.vision);
    this.chat.post({ type: "modelResults", data });
  }

  refreshVision() {
    const { meta } = this.chat;
    if (!this.vision.has(meta.model) || meta.vision === this.vision.get(meta.model)) return;
    meta.vision = this.vision.get(meta.model);
    this.chat.postMeta();
  }

  async toggleFavorite(model, on) {
    await this.chat.command("favorite", { model, on: Boolean(on) });
  }

  async loadEndpoints(model, provider) {
    const { meta } = this.chat;
    const res = await this.chat.command("endpoints", { provider: provider || meta.provider || "", model: model || meta.model || "" });
    this.chat.post({ type: "endpointResults", data: res.data || null });
  }

  async selectRoute(route) {
    this.chat.requireIdle();
    await this.chat.command("select_route", { route: route || "" });
    await this.loadEndpoints(this.chat.meta.model);
  }
}

function inferModelVision(model) {
  const base = String(model || "").trim().toLowerCase().split(":")[0];
  if (!base) return false;
  if (/(?:-coder|codestral|deepseek-(?:chat|reasoner|r1|v2|v3))/.test(base) && !/(?:-vl|vision)/.test(base)) {
    return false;
  }
  return /(?:vision|-vl|\/vl|vl-|pixtral|internvl|molmo|llava|claude-(?:3|4|sonnet|opus|haiku)|gpt-(?:4o|4\.1|4\.5|5)|chatgpt-4o|(?:^|\/)o[134](?:$|-)|gemini-(?:1\.5|[234]|pro-vision|flash|exp)|gemma-[34]|grok-(?:2-vision|[34])|llama-(?:3\.2-(?:11|90)b|4)|glm-4(?:\.[156])?v|kimi-(?:vl|k2\.5)|yi-vision|nova-(?:pro|lite)|step-1v)/.test(base);
}

module.exports = { Models, inferModelVision };
