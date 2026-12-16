// Cross-browser WebExtension background worker (Chrome/Brave MV3 & Firefox/Zen MV3).
const ext = typeof browser !== "undefined" ? browser : chrome;
const BRIDGE_BASE = "http://127.0.0.1:47821/v1/bridge";

ext.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (!msg || msg.type !== "subtrack-push") return false;
  if (msg.endpoint !== "google-ai-credits" && msg.endpoint !== "openai-grants") return false;

  fetch(BRIDGE_BASE + "/" + msg.endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(msg.payload || {}),
  })
    .then(async (res) => {
      const text = await res.text();
      if (!res.ok) {
        const errMsg = "HTTP " + res.status + (text ? ": " + text.trim().slice(0, 120) : "");
        console.warn("[ai-subtrack]", errMsg);
        sendResponse({ ok: false, error: errMsg });
        return;
      }
      let parsed = null;
      try {
        parsed = JSON.parse(text || "{}");
      } catch (_) {}
      sendResponse({ ok: Boolean(parsed && parsed.ok), data: parsed });
      if (parsed && parsed.ok && msg.closeTab && sender && sender.tab && typeof sender.tab.id === "number") {
        setTimeout(() => {
          try {
            ext.tabs.remove(sender.tab.id);
          } catch (_) {}
        }, 450);
      }
    })
    .catch((err) => {
      const errMsg = (err && err.message) || "failed to reach 127.0.0.1:47821";
      console.warn("[ai-subtrack]", errMsg);
      sendResponse({ ok: false, error: errMsg });
    });

  return true;
});
