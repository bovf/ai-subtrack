// ==UserScript==
// @name         AI SubTrack Local Bridge
// @namespace    https://github.com/local/ai-subtrack
// @version      1.0.0
// @description  Passively forwards Google Flow AI Credits (nzlxg) and OpenAI credit grants to local ai-subtrack daemon (127.0.0.1:47821). Zero cookies extracted; works in any browser.
// @match        https://labs.google/*
// @match        https://flow.google.com/*
// @match        https://platform.openai.com/*
// @run-at       document-start
// @grant        GM_xmlhttpRequest
// @grant        unsafeWindow
// @grant        window.close
// @connect      127.0.0.1
// @connect      localhost
// ==/UserScript==

(function () {
  "use strict";

  const BRIDGE_BASE = "http://127.0.0.1:47821/v1/bridge";
  const pageWin = typeof unsafeWindow !== "undefined" ? unsafeWindow : window;
  const isOneShotSync = new URLSearchParams(window.location.search).get("subtrack_sync") === "1";
  let lastSentKey = "";
  let closeScheduled = false;

  function showToast(msg) {
    try {
      const id = "ai-subtrack-bridge-toast";
      let el = document.getElementById(id);
      if (!el) {
        el = document.createElement("div");
        el.id = id;
        el.style.cssText =
          "position:fixed;right:16px;bottom:16px;z-index:2147483647;padding:8px 12px;" +
          "border-radius:8px;background:#1E1E24;color:#F2F2F7;border:1px solid #30D158;" +
          "font:600 12px/1.3 system-ui,-apple-system,sans-serif;box-shadow:0 6px 20px rgba(0,0,0,0.45);";
        (document.body || document.documentElement).appendChild(el);
      }
      el.textContent = msg;
      setTimeout(() => {
        if (el && el.parentNode) el.parentNode.removeChild(el);
      }, 3200);
    } catch (_) {}
  }

  function postToBridge(endpoint, bodyObj, dedupeKey) {
    if (dedupeKey && dedupeKey === lastSentKey) return;
    lastSentKey = dedupeKey || "";
    const payload = JSON.stringify(bodyObj);

    const onSuccess = (respText) => {
      try {
        const parsed = JSON.parse(respText || "{}");
        if (parsed && parsed.ok) {
          if (endpoint === "google-ai-credits" && typeof parsed.remaining === "number") {
            showToast("AI SubTrack: Synced " + parsed.remaining.toLocaleString() + " AI Credits");
          } else if (endpoint === "openai-grants" && typeof parsed.remaining === "number") {
            showToast("AI SubTrack: Synced OpenAI $" + parsed.remaining.toFixed(2));
          }
          if (isOneShotSync && !closeScheduled) {
            closeScheduled = true;
            setTimeout(() => {
              try {
                window.close();
              } catch (_) {}
            }, 450);
          }
        }
      } catch (_) {}
    };

    if (typeof GM_xmlhttpRequest === "function") {
      GM_xmlhttpRequest({
        method: "POST",
        url: BRIDGE_BASE + "/" + endpoint,
        headers: { "Content-Type": "application/json" },
        data: payload,
        onload: (res) => {
          if (res.status >= 200 && res.status < 300) onSuccess(res.responseText);
        },
      });
    } else {
      fetch(BRIDGE_BASE + "/" + endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: payload,
      })
        .then((r) => (r.ok ? r.text() : ""))
        .then((t) => t && onSuccess(t))
        .catch(() => {});
    }
  }

  function toUrlStr(input, fallback) {
    if (typeof input === "string") return input;
    if (input && typeof input.href === "string") return input.href;
    if (input && typeof input.url === "string") return input.url;
    return typeof fallback === "string" ? fallback : "";
  }

  function inspectResponse(urlStr, text) {
    if (!text || typeof urlStr !== "string") return;

    if (
      (location.hostname === "labs.google" || location.hostname === "flow.google.com") &&
      urlStr.indexOf("batchexecute") !== -1 &&
      (urlStr.indexOf("nzlxg") !== -1 || text.indexOf('"nzlxg"') !== -1)
    ) {
      postToBridge(
        "google-ai-credits",
        { raw_envelope: text, source: location.hostname },
        "flow:" + text.length + ":" + text.slice(0, 120)
      );
      return;
    }

    if (
      location.hostname === "platform.openai.com" &&
      urlStr.indexOf("credit_grants") !== -1
    ) {
      postToBridge(
        "openai-grants",
        { raw_grants: text, source: location.hostname },
        "oai:" + text.length + ":" + text.slice(0, 120)
      );
    }
  }

  // Wrap fetch passively (clones response so the page sees untouched streams).
  if (typeof pageWin.fetch === "function") {
    const origFetch = pageWin.fetch;
    pageWin.fetch = function (input, init) {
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
              .then((t) => inspectResponse(urlStr, t))
              .catch(() => {});
          }
        } catch (_) {}
      }).catch(() => {});
      return p;
    };
  }

  // Wrap XMLHttpRequest passively as well (Google Boq/Wiz apps often use XHR for batchexecute).
  if (pageWin.XMLHttpRequest && pageWin.XMLHttpRequest.prototype) {
    const origOpen = pageWin.XMLHttpRequest.prototype.open;
    const origSend = pageWin.XMLHttpRequest.prototype.send;
    pageWin.XMLHttpRequest.prototype.open = function (method, url) {
      this.__subtrackUrl = toUrlStr(url, String(url || ""));
      return origOpen.apply(this, arguments);
    };
    pageWin.XMLHttpRequest.prototype.send = function () {
      this.addEventListener("load", function () {
        try {
          const u = this.__subtrackUrl || this.responseURL || "";
          if (
            this.status >= 200 &&
            this.status < 300 &&
            (u.indexOf("batchexecute") !== -1 || u.indexOf("credit_grants") !== -1)
          ) {
            if ((this.responseType === "" || this.responseType === "text") && typeof this.responseText === "string") {
              inspectResponse(u, this.responseText);
            }
          }
        } catch (_) {}
      });
      return origSend.apply(this, arguments);
    };
  }
})();
