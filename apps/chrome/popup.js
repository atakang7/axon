const pill = document.getElementById("pill");
const dot = document.getElementById("dot");
const statusEl = document.getElementById("status");
const card = document.getElementById("card");
const kv = document.getElementById("kv");
const tabsEl = document.getElementById("tabs");
const detail = document.getElementById("detail");
const btn = document.getElementById("reconnect");

function setState(kind, label, detailText, count) {
  pill.className = "pill" + (kind ? " " + kind : "");
  dot.className = "dot" + (kind === "loading" ? " pulse" : "");
  statusEl.textContent = label;
  card.className = kind === "bad" ? "card err" : "card";
  if (typeof count === "number") {
    kv.hidden = false;
    tabsEl.textContent = count === 1 ? "1 tab" : `${count} tabs`;
  } else {
    kv.hidden = true;
  }
  detail.textContent = detailText;
  btn.className = kind === "off" || kind === "bad" ? "primary" : "";
}

function refresh() {
  chrome.runtime.sendMessage({ type: "axon_status" }, (res) => {
    btn.disabled = false;
    btn.textContent = "Reconnect";
    if (chrome.runtime.lastError) {
      setState("bad", "Error", chrome.runtime.lastError.message || "Bridge unavailable.");
      return;
    }
    if (res && res.connected) {
      const n = Number(res.ownedCount) || 0;
      setState(
        "live",
        "Live",
        n > 0
          ? "Agents are working in isolated Tab Groups. Your personal tabs are never accessed."
          : "Connected and idle. Personal tabs are never accessed.",
        n
      );
      return;
    }
    setState("off", "Offline", "Waiting for Axon. Open Axon UI or daemon to connect automatically.");
  });
}

btn.addEventListener("click", () => {
  btn.disabled = true;
  btn.textContent = "Reconnecting…";
  setState("loading", "Connecting…", "Reconnecting to Axon bridge…");
  chrome.runtime.sendMessage({ type: "axon_reconnect" }, () => setTimeout(refresh, 300));
});

refresh();
