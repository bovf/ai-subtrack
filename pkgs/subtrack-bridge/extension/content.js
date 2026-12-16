// Runs in isolated extension world; relays observed balances to background.js and shows a status toast.
(function () {
  "use strict";
  const ext = typeof browser !== "undefined" ? browser : chrome;
  const ONE_SHOT_KEY = "__aiSubtrackOneShot";
  let lastSig = "";

  try {
    if (new URLSearchParams(window.location.search).get("subtrack_sync") === "1") {
      sessionStorage.setItem(ONE_SHOT_KEY, "1");
    }
  } catch (_) {}

  function isOneShot() {
    if (new URLSearchParams(window.location.search).get("subtrack_sync") === "1") {
      return true;
    }
    try {
      return sessionStorage.getItem(ONE_SHOT_KEY) === "1";
    } catch (_) {
      return false;
    }
  }

  function showToast(msg, isError) {
    try {
      const id = "ai-subtrack-bridge-toast";
      let el = document.getElementById(id);
      if (!el) {
        el = document.createElement("div");
        el.id = id;
        (document.body || document.documentElement).appendChild(el);
      }
      el.style.cssText =
        "position:fixed;right:16px;bottom:16px;z-index:2147483647;padding:8px 12px;" +
        "border-radius:8px;background:#1E1E24;color:#F2F2F7;border:1px solid " +
        (isError ? "#FF453A" : "#30D158") +
        ";font:600 12px/1.3 system-ui,-apple-system,sans-serif;box-shadow:0 6px 20px rgba(0,0,0,0.45);";
      el.textContent = msg;
      setTimeout(() => {
        if (el && el.parentNode) el.parentNode.removeChild(el);
      }, isError ? 6000 : 3200);
    } catch (_) {}
  }

  window.addEventListener("message", function (event) {
    if (event.source !== window || event.origin !== window.location.origin) return;
    const data = event.data;
    if (!data || data.__aiSubtrackBridge !== true) return;

    const raw = (data.payload && (data.payload.raw_envelope || data.payload.raw_grants)) || "";
    const sig = data.endpoint + ":" + raw.length + ":" + raw.slice(0, 120);
    if (sig === lastSig) return;
    lastSig = sig;

    const oneShot = isOneShot();
    try {
      ext.runtime.sendMessage(
        {
          type: "subtrack-push",
          endpoint: data.endpoint,
          payload: data.payload,
          closeTab: oneShot,
        },
        function (reply) {
          if (ext.runtime && ext.runtime.lastError) {
            showToast("AI SubTrack bridge: " + ext.runtime.lastError.message, true);
            return;
          }
          if (!reply || !reply.ok) {
            showToast("AI SubTrack bridge error: " + ((reply && reply.error) || "daemon unreachable on 127.0.0.1:47821"), true);
            return;
          }
          try {
            sessionStorage.removeItem(ONE_SHOT_KEY);
          } catch (_) {}
          const d = reply.data || {};
          if (data.endpoint === "google-ai-credits" && typeof d.remaining === "number") {
            showToast("AI SubTrack: Synced " + d.remaining.toLocaleString() + " AI Credits", false);
          } else if (data.endpoint === "openai-grants" && typeof d.remaining === "number") {
            const extra = typeof d.prepaid === "number" && d.prepaid > 0 ? " (+$" + d.prepaid.toFixed(2) + ")" : "";
            showToast("AI SubTrack: Synced OpenAI $" + d.remaining.toFixed(2) + extra, false);
          }
        }
      );
    } catch (_) {}
  });
})();
