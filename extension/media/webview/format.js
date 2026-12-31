// Text formatting.

function parseJSON(v) { if (!v) return {}; if (typeof v === "object") return v; try { return JSON.parse(v); } catch { return {}; } }
function formatJSON(v) { if (typeof v === "string") { try { return JSON.stringify(JSON.parse(v), null, 2); } catch { return v; } } return JSON.stringify(v, null, 2); }
function fileName(v) { return String(v || "").split(/[\\/]/).filter(Boolean).pop() || ""; }
function shortPath(v) { if (!v) return ""; const parts = String(v).replace(/\\/g, "/").split("/").filter(Boolean); return parts.length > 2 ? "…/" + parts.slice(-2).join("/") : String(v); }
function kTokens(n) { n = Number(n) || 0; return n >= 1000 ? (n / 1000).toFixed(n >= 100000 ? 0 : 1).replace(/\.0$/, "") + "K" : String(n); }
function money(n) { n = Number(n) || 0; return n === 0 ? "$0" : n < 0.01 ? "$" + n.toFixed(4) : "$" + n.toFixed(2); }
function perM(v) { return v > 0 ? "$" + (v * 1e6).toFixed(2) : "free"; }
function dateGroup(v) { const d = new Date(v); if (Number.isNaN(d.getTime())) return "Older"; const days = Math.floor((Date.now() - d.getTime()) / 86400000); return days < 1 ? "Today" : days < 7 ? "Previous 7 days" : "Older"; }
function announce(text) { if (els.announcer.textContent !== text) els.announcer.textContent = text; }
