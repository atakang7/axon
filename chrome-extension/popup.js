function refresh() {
  chrome.runtime.sendMessage({ type: "axon_status" }, (res) => {
    const ok = Boolean(res && res.connected);
    document.getElementById("dot").className = "dot" + (ok ? " ok" : "");
    document.getElementById("status").textContent = ok ? "Connected to Axon" : "Waiting for Axon";
    document.getElementById("detail").textContent = ok
      ? `Active Axon tabs: ${res.ownedCount || 0} (strictly isolated in Tab Groups)`
      : "Open axon UI to connect automatically.";
  });
}

document.getElementById("reconnect").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "axon_reconnect" }, () => setTimeout(refresh, 300));
});

refresh();
