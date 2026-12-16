// Runs in MAIN world on labs.google, flow.google.com, and platform.openai.com.
// Passively observes the page's own batchexecute (nzlxg) & credit_grants responses
// without making any extra requests or reading any cookies/tokens.
(function () {
  "use strict";
  if (window.__aiSubtrackInjected) return;
  window.__aiSubtrackInjected = true;

  function toUrlStr(input, fallback) {
    if (typeof input === "string") return input;
    if (input && typeof input.href === "string") return input.href;
    if (input && typeof input.url === "string") return input.url;
    return typeof fallback === "string" ? fallback : "";
  }

  function emit(endpoint, payload) {
    try {
      window.postMessage(
        {
          __aiSubtrackBridge: true,
          endpoint: endpoint,
          payload: payload,
        },
        window.location.origin
      );
    } catch (_) {}
  }

  function inspect(urlStr, text) {
    if (!text || typeof urlStr !== "string") return;
    const host = window.location.hostname;

    if (
      (host === "labs.google" || host === "flow.google.com") &&
      urlStr.indexOf("batchexecute") !== -1 &&
      (urlStr.indexOf("nzlxg") !== -1 || text.indexOf('"nzlxg"') !== -1)
    ) {
      emit("google-ai-credits", { raw_envelope: text, source: host });
      return;
    }

    if (host === "platform.openai.com" && urlStr.indexOf("credit_grants") !== -1) {
      emit("openai-grants", { raw_grants: text, source: host });
    }
  }

  if (typeof window.fetch === "function") {
    const origFetch = window.fetch;
    window.fetch = function (input) {
      const reqUrl = toUrlStr(input, "");
      const p = origFetch.apply(this, arguments);
      p.then((resp) => {
        try {
          const urlStr = reqUrl || toUrlStr(resp, "");
          if (
            resp &&
            resp.ok &&
            (urlStr.indexOf("batchexecute") !== -1 || urlStr.indexOf("credit_grants") !== -1)
          ) {
            resp
              .clone()
              .text()
              .then((t) => inspect(urlStr, t))
              .catch(() => {});
          }
        } catch (_) {}
      }).catch(() => {});
      return p;
    };
  }

  if (window.XMLHttpRequest && window.XMLHttpRequest.prototype) {
    const origOpen = window.XMLHttpRequest.prototype.open;
    const origSend = window.XMLHttpRequest.prototype.send;
    window.XMLHttpRequest.prototype.open = function (method, url) {
      this.__subtrackUrl = toUrlStr(url, String(url || ""));
      return origOpen.apply(this, arguments);
    };
    window.XMLHttpRequest.prototype.send = function () {
      this.addEventListener("load", function () {
        try {
          const u = this.__subtrackUrl || this.responseURL || "";
          if (
            this.status >= 200 &&
            this.status < 300 &&
            (u.indexOf("batchexecute") !== -1 || u.indexOf("credit_grants") !== -1)
          ) {
            if ((this.responseType === "" || this.responseType === "text") && typeof this.responseText === "string") {
              inspect(u, this.responseText);
            }
          }
        } catch (_) {}
      });
      return origSend.apply(this, arguments);
    };
  }
})();
