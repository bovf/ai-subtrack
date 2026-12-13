// Cross-browser WebExtension background worker (Chrome/Brave MV3 & Firefox/Zen MV3).
const ext = typeof browser !== "undefined" ? browser : chrome;
const BRIDGE_BASE = "http://127.0.0.1:47821/v1/bridge";

ext.runtime.onMessage.addListener((msg, sender) => {
  if (!msg || msg.type !== "subtrack-push") return;
  if (msg.endpoint !== "google-ai-credits" && msg.endpoint !== "openai-grants") return;

  fetch(BRIDGE_BASE + "/" + msg.endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(msg.payload || {}),
  })
    .then((res) => (res.ok ? res.json() : null))
    .then((parsed) => {
      if (parsed && parsed.ok && msg.closeTab && sender && sender.tab && typeof sender.tab.id === "number") {
        setTimeout(() => {
          try {
            ext.tabs.remove(sender.tab.id);
          } catch (_) {}
        }, 350);
      }
    })
    .catch(() => {});
});
