// Runs in isolated extension world; relays observed balances to background.js.
(function () {
  "use strict";
  const ext = typeof browser !== "undefined" ? browser : chrome;
  let lastSig = "";

  window.addEventListener("message", function (event) {
    if (event.source !== window || event.origin !== window.location.origin) return;
    const data = event.data;
    if (!data || data.__aiSubtrackBridge !== true) return;

    const raw = (data.payload && (data.payload.raw_envelope || data.payload.raw_grants)) || "";
    const sig = data.endpoint + ":" + raw.length + ":" + raw.slice(0, 120);
    if (sig === lastSig) return;
    lastSig = sig;

    const oneShot = new URLSearchParams(window.location.search).get("subtrack_sync") === "1";
    try {
      ext.runtime.sendMessage({
        type: "subtrack-push",
        endpoint: data.endpoint,
        payload: data.payload,
        closeTab: oneShot,
      });
    } catch (_) {}
  });
})();
