function refresh() {
  chrome.runtime.sendMessage({ type: "cortex_status" }, (res) => {
    const ok = Boolean(res && res.connected);
    document.getElementById("dot").className = "dot" + (ok ? " ok" : "");
    document.getElementById("status").textContent = ok ? "Connected to Cortex" : "Waiting for Cortex";
    document.getElementById("detail").textContent = ok
      ? `Active Cortex tabs: ${res.ownedCount || 0} (strictly isolated in Tab Groups)`
      : "Open VS Code Cortex to connect automatically.";
  });
}

document.getElementById("reconnect").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "cortex_reconnect" }, () => setTimeout(refresh, 300));
});

refresh();
