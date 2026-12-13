# AI SubTrack Local Browser Bridge

A tiny, zero-cookie, read-only bridge that passively forwards:
- **Google Flow AI Credits** (`batchexecute?rpcids=nzlxg` on `labs.google` / `flow.google.com`)
- **OpenAI Credit Grants** (`/v1/dashboard/billing/credit_grants` on `platform.openai.com`)

to your local `subtrackd` loopback receiver (`http://127.0.0.1:47821`).

Works with **any `$BROWSER`** (Brave, Chrome, Chromium, Vivaldi, Edge, Firefox, Zen, LibreWolf, Safari) via either the native unpacked extension or the 1-click userscript.

---

## Option 1: Universal Userscript (Any Browser with Violentmonkey / Tampermonkey)

While `subtrackd` is running, open this URL in **any browser** (or click **Userscript** in SubTrack Settings):

```text
http://127.0.0.1:47821/v1/bridge/install/subtrack-bridge.user.js
```

Your userscript manager will prompt to install `subtrack-bridge.user.js` in one click.

---

## Option 2: Native Unpacked Extension (Zero Third-Party Dependencies)

### Brave / Chrome / Chromium / Vivaldi / Edge
1. Open `brave://extensions` (or `chrome://extensions`).
2. Enable **Developer mode**.
3. Click **Load unpacked** and select `pkgs/subtrack-bridge/extension/` (or `~/.local/share/subtrack/bridge/chromium/` when installed via Home Manager / `nix build .#subtrack-bridge`).

### Nix Flake Packaging
`nix build .#subtrack-bridge` produces:
- `share/subtrack-bridge/chromium/` — unpacked Chromium/Brave MV3 extension
- `share/subtrack-bridge/subtrack-bridge-chromium.zip` — packaged Chromium archive
- `share/subtrack-bridge/firefox/` — unpacked Firefox/Zen MV3 extension
- `share/subtrack-bridge/subtrack-bridge-firefox.xpi` — packaged Firefox XPI archive
- `share/subtrack-bridge/subtrack-bridge.user.js` — universal userscript

### Firefox / Zen / LibreWolf
1. Copy `extension/manifest.firefox.json` over `manifest.json` in a scratch folder (or use the `subtrack-bridge` flake package).
2. Open `about:debugging#/runtime/this-firefox` → **Load Temporary Add-on** → select `manifest.json`.

---

## How 1-Click Sync Works

Run `subtrack sync-flow` (or click the **Sync** icon next to **AI Credits (Flow/Veo)** in Noctalia):
1. Opens `https://labs.google/fx/tools/flow?subtrack_sync=1` using `browser_cmd` → `$BROWSER` → `xdg-open`.
2. Your already signed-in browser loads Flow; the bridge passively reads the `nzlxg` response and POSTs it to `127.0.0.1:47821`.
3. `subtrackd` atomically updates `~/.local/state/subtrack/state.json`, Noctalia updates immediately, and the temporary `?subtrack_sync=1` tab auto-closes.
