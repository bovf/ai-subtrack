--!nonstrict
-- AI SubTrack Settings Window (Noctalia Shell Plugin API v3)
-- Centered floating panel for:
--   1. 1-click Google OAuth logins (Google Colab live CCUs + Google Cloud BigQuery)
--   2. OpenAI Pro billing cycle, monthly grant, and masked Admin API key
--   3. Google AI Ultra monthly grants & GCP BigQuery export configuration
--   4. Watch TUI terminal launcher command

local CONFIG_DIR = "~/.config/subtrack"
local CONFIG_PATH = "~/.config/subtrack/config.toml"
local SYSTEM_CONFIG_PATH = "/etc/subtrack/config.toml"
local AUTH_STATUS_PATH = "~/.local/state/subtrack/auth_status.json"
local AUTH_POLL_MS = 2000

local OPENAI_ADMIN_KEYS_URL = "https://platform.openai.com/settings/organization/admin-keys"
local OPENAI_BILLING_URL = "https://platform.openai.com/settings/organization/billing/overview"
local GCP_BILLING_URL = "https://console.cloud.google.com/billing"
local GCP_BQ_EXPORT_URL = "https://console.cloud.google.com/billing/export"

-- Noctalia flat dark-surface palette
local CARD_BG = "#1E1E24"
local BORDER = "#2E2E34"
local EMERALD = "#30D158"
local AMBER = "#FF9F0A"
local RED = "#FF453A"
local TEXT_PRIMARY = "#F2F2F7"
local TEXT_MUTED = "#9A9AA6"

local GCP_MODES = { "manual", "bigquery" }
local GCP_MODE_LABELS = { "Manual (CLI logging)", "BigQuery Export" }

-- Form state
local formRev = 0
local keyFieldRev = 0
local showApiKey = false
local envKeyPresent = false

-- OAuth / CLI account states (loaded from auth_status.json)
local codexAuth: any = { state = "disconnected", email = "", detail = "", error = "", managed = false }
local googleAiAuth: any = { state = "disconnected", email = "", detail = "", error = "", managed = false }
local colabAuth: any = { state = "disconnected", email = "", detail = "", error = "", managed = false }
local gcpAuth: any = { state = "disconnected", email = "", detail = "", error = "", discovered_bq_table = "", managed = false }
local lastAuthSignature = ""

local openaiApiKey = ""
local openaiCycleDay = "1"
local openaiMonthlyGrant = "100"
local openaiBaseUrl = ""
local codexSyncMode = "auto"
local codexBaseUrl = ""
local gcpModeIndex = 0 -- 0 = manual, 1 = bigquery
local gcpBqTable = ""
local gcpCycleDay = "1"
local gcpMonthlyGrant = "40"
local colabSyncMode = "auto"
local colabCycleDay = "1"
local colabMonthlyGrant = "2000"
local googleAiCycleDay = "1"
local googleAiMonthlyCredits = "10000"
local googleAiPlanSyncMode = "auto"
local agyBin = ""
local bridgeAddr = "127.0.0.1:47821"
local bridgeToken = ""
local flowUrl = "https://labs.google/fx/tools/flow"
local browserCmd = ""
local terminalCmd = "foot -e subtrack -w"
local barShowCodex = true
local barShowGemini = true
local barShowRingPct = false
local barShowOpenAiApi = false
local barShowGcp = false
local barShowColab = false
local barShowAiCredits = false
local barShowClaimAlerts = true
local gpuRates: { [string]: string } = {
  t4 = "1.9",
  l4 = "4.8",
  g4 = "6.5",
  a100 = "14.0",
}

local statusError: string? = nil
local statusInfo: string? = nil
local saving = false
local discoveringBq = false
local settingUpBq = false

local function trim(s: string): string
  return (string.match(s, "^%s*(.-)%s*$") or "")
end

local function safeStr(v: any, fallback: string): string
  if type(v) == "string" then
    return v
  end
  return fallback
end

local function safeTable(v: any): any
  if type(v) == "table" then
    return v
  end
  return nil
end

local function stripComment(line: string): string
  local inDouble = false
  local inSingle = false
  local escaped = false
  for i = 1, #line do
    local ch = string.sub(line, i, i)
    if escaped then
      escaped = false
    elseif inDouble then
      if ch == "\\" then
        escaped = true
      elseif ch == '"' then
        inDouble = false
      end
    elseif inSingle then
      if ch == "'" then
        inSingle = false
      end
    else
      if ch == '"' then
        inDouble = true
      elseif ch == "'" then
        inSingle = true
      elseif ch == "#" then
        return string.sub(line, 1, i - 1)
      end
    end
  end
  return line
end

local function unquoteTomlString(raw: string): string?
  local t = trim(raw)
  if #t >= 2 and string.sub(t, 1, 1) == '"' and string.sub(t, -1) == '"' then
    local inner = string.sub(t, 2, -2)
    inner = string.gsub(inner, '\\"', '"')
    inner = string.gsub(inner, "\\\\", "\\")
    return inner
  end
  if #t >= 2 and string.sub(t, 1, 1) == "'" and string.sub(t, -1) == "'" then
    return string.sub(t, 2, -2)
  end
  return nil
end

local function quoteTomlString(s: string): string
  local cleaned = string.gsub(s, "[\r\n]", "")
  cleaned = string.gsub(cleaned, "\\", "\\\\")
  cleaned = string.gsub(cleaned, '"', '\\"')
  return '"' .. cleaned .. '"'
end

local function resetDefaults()
  openaiApiKey = ""
  openaiCycleDay = "1"
  openaiMonthlyGrant = "100"
  openaiBaseUrl = ""
  codexSyncMode = "auto"
  codexBaseUrl = ""
  gcpModeIndex = 0
  gcpBqTable = ""
  gcpCycleDay = "1"
  gcpMonthlyGrant = "40"
  colabSyncMode = "auto"
  colabCycleDay = "1"
  colabMonthlyGrant = "2000"
  googleAiCycleDay = "1"
  googleAiMonthlyCredits = "10000"
  googleAiPlanSyncMode = "auto"
  agyBin = ""
  bridgeAddr = "127.0.0.1:47821"
  bridgeToken = ""
  flowUrl = "https://labs.google/fx/tools/flow"
  browserCmd = ""
  terminalCmd = "foot -e subtrack -w"
  barShowCodex = true
  barShowGemini = true
  barShowRingPct = false
  barShowOpenAiApi = false
  barShowGcp = false
  barShowColab = false
  barShowAiCredits = false
  barShowClaimAlerts = true
  gpuRates = {
    t4 = "1.9",
    l4 = "4.8",
    g4 = "6.5",
    a100 = "14.0",
  }
end

local function bumpSharedRevision()
  local rev = noctalia.state.get("subtrack.rev")
  local n = type(rev) == "number" and rev or 0
  noctalia.state.set("subtrack.rev", n + 1)
end

local function loadAuthStatusFromDisk(): boolean
  local prevCodexState = safeStr(codexAuth.state, "disconnected")
  local prevGoogleAiState = safeStr(googleAiAuth.state, "disconnected")
  local prevColabState = safeStr(colabAuth.state, "disconnected")
  local prevGcpState = safeStr(gcpAuth.state, "disconnected")

  local raw = noctalia.readFile(AUTH_STATUS_PATH)
  if type(raw) == "string" and raw ~= "" then
    local decoded = noctalia.json.decode(raw)
    if type(decoded) == "table" then
      local cx = safeTable(decoded.codex)
      if cx then
        codexAuth = {
          state = safeStr(cx.state, "disconnected"),
          email = safeStr(cx.email, ""),
          detail = safeStr(cx.detail, ""),
          error = safeStr(cx.error, ""),
          managed = cx.managed == true,
        }
      end
      local ga = safeTable(decoded.google_ai)
      if ga then
        googleAiAuth = {
          state = safeStr(ga.state, "disconnected"),
          email = safeStr(ga.email, ""),
          detail = safeStr(ga.detail, ""),
          error = safeStr(ga.error, ""),
          managed = ga.managed == true,
        }
      end
      local c = safeTable(decoded.colab)
      if c then
        colabAuth = {
          state = safeStr(c.state, "disconnected"),
          email = safeStr(c.email, ""),
          detail = safeStr(c.detail, ""),
          error = safeStr(c.error, ""),
          managed = c.managed == true,
        }
      end
      local g = safeTable(decoded.gcp)
      if g then
        gcpAuth = {
          state = safeStr(g.state, "disconnected"),
          email = safeStr(g.email, ""),
          detail = safeStr(g.detail, ""),
          error = safeStr(g.error, ""),
          discovered_bq_table = safeStr(g.discovered_bq_table, ""),
          managed = g.managed == true,
        }
      end
    end
  end

  -- Notify & refresh dashboard when a pending OAuth sign-in transitions to connected.
  if prevCodexState == "pending" and codexAuth.state == "connected" then
    local who = codexAuth.email ~= "" and (" (" .. codexAuth.email .. ")") or ""
    noctalia.notify("AI SubTrack", "Signed in to OpenAI Codex" .. who)
    bumpSharedRevision()
  end
  if prevGoogleAiState == "pending" and googleAiAuth.state == "connected" then
    noctalia.notify("AI SubTrack", "Connected to Google AI Plan limits")
    bumpSharedRevision()
  end
  if prevColabState == "pending" and colabAuth.state == "connected" then
    local who = colabAuth.email ~= "" and (" (" .. colabAuth.email .. ")") or ""
    noctalia.notify("AI SubTrack", "Signed in to Google Colab" .. who)
    bumpSharedRevision()
  end
  if prevGcpState == "pending" and gcpAuth.state == "connected" then
    local who = gcpAuth.email ~= "" and (" (" .. gcpAuth.email .. ")") or ""
    noctalia.notify("AI SubTrack", "Signed in to Google Cloud" .. who)
    if gcpAuth.discovered_bq_table ~= "" and trim(gcpBqTable) == "" then
      gcpBqTable = gcpAuth.discovered_bq_table
      gcpModeIndex = 1
      formRev = formRev + 1
    end
    bumpSharedRevision()
  end

  local sig = table.concat({
    codexAuth.state, codexAuth.email, codexAuth.detail, codexAuth.error, tostring(codexAuth.managed),
    googleAiAuth.state, googleAiAuth.email, googleAiAuth.detail, googleAiAuth.error,
    colabAuth.state, colabAuth.email, colabAuth.detail, colabAuth.error,
    gcpAuth.state, gcpAuth.email, gcpAuth.detail, gcpAuth.error, gcpAuth.discovered_bq_table,
  }, "|")
  if sig ~= lastAuthSignature then
    lastAuthSignature = sig
    return true
  end
  return false
end

local function loadConfigFromDisk()
  resetDefaults()

  local envVal = noctalia.getenv("OPENAI_ADMIN_KEY")
  envKeyPresent = (type(envVal) == "string" and trim(envVal) ~= "")

  local content = noctalia.readFile(CONFIG_PATH)
  if type(content) ~= "string" or content == "" then
    content = noctalia.readFile(SYSTEM_CONFIG_PATH)
  end
  if type(content) ~= "string" or content == "" then
    return
  end

  local section = ""
  for rawLine in string.gmatch(content, "[^\r\n]+") do
    local line = trim(stripComment(rawLine))
    if line ~= "" then
      local sec = string.match(line, "^%[([^%]]+)%]$")
      if sec then
        section = string.lower(trim(sec))
      else
        local k, v = string.match(line, "^([%w_%-]+)%s*=%s*(.+)$")
        if k and v then
          local key = string.lower(trim(k))
          local val = trim(v)
          if section == "colab_gpu_rates" or section == "gpu_rates" then
            if tonumber(val) then
              gpuRates[key] = val
            end
          elseif section == "bar" then
            local b = string.lower(trim(val))
            local isTrue = (b == "true" or b == "1")
            local isValid = (isTrue or b == "false" or b == "0")
            if isValid then
              if key == "show_codex" then barShowCodex = isTrue
              elseif key == "show_gemini" then barShowGemini = isTrue
              elseif key == "show_ring_percent" then barShowRingPct = isTrue
              elseif key == "show_openai_api" then barShowOpenAiApi = isTrue
              elseif key == "show_gcp" then barShowGcp = isTrue
              elseif key == "show_colab" then barShowColab = isTrue
              elseif key == "show_ai_credits" then barShowAiCredits = isTrue
              elseif key == "show_claim_alerts" then barShowClaimAlerts = isTrue
              end
            end
          else
            local full = section ~= "" and (section .. "." .. key) or key
            if full == "openai_admin_key" or full == "openai.admin_key" then
              openaiApiKey = unquoteTomlString(val) or ""
            elseif full == "openai_base_url" or full == "openai.base_url" then
              openaiBaseUrl = unquoteTomlString(val) or ""
            elseif full == "openai_cycle_start_day" or full == "openai.cycle_start_day" then
              local n = tonumber(val)
              if n then openaiCycleDay = tostring(math.floor(n)) end
            elseif full == "openai_monthly_grant_usd" or full == "openai.monthly_grant_usd" then
              if tonumber(val) then openaiMonthlyGrant = val end
            elseif full == "codex_sync_mode" or full == "codex.sync_mode" then
              local m = string.lower(trim(unquoteTomlString(val) or "auto"))
              codexSyncMode = (m == "off") and "off" or "auto"
            elseif full == "codex_base_url" or full == "codex.base_url" then
              codexBaseUrl = trim(unquoteTomlString(val) or "")
            elseif full == "gcp_billing_mode" or full == "gcp.billing_mode" then
              local mode = string.lower(trim(unquoteTomlString(val) or "manual"))
              gcpModeIndex = mode == "bigquery" and 1 or 0
            elseif full == "gcp_bq_table" or full == "gcp.bq_table" then
              gcpBqTable = trim(unquoteTomlString(val) or "")
            elseif full == "gcp_cycle_start_day" or full == "gcp.cycle_start_day" then
              local n = tonumber(val)
              if n then gcpCycleDay = tostring(math.floor(n)) end
            elseif full == "gcp_monthly_grant_usd" or full == "gcp.monthly_grant_usd" then
              if tonumber(val) then gcpMonthlyGrant = val end
            elseif full == "colab_sync_mode" or full == "colab.sync_mode" then
              local m = string.lower(trim(unquoteTomlString(val) or "auto"))
              colabSyncMode = (m == "manual") and "manual" or "auto"
            elseif full == "colab_cycle_start_day" or full == "colab.cycle_start_day" then
              local n = tonumber(val)
              if n then colabCycleDay = tostring(math.floor(n)) end
            elseif full == "colab_monthly_grant_ccu" or full == "colab.monthly_grant_ccu" then
              if tonumber(val) then colabMonthlyGrant = val end
            elseif full == "google_ai_cycle_start_day" or full == "google_ai.cycle_start_day" then
              local n = tonumber(val)
              if n then googleAiCycleDay = tostring(math.floor(n)) end
            elseif full == "google_ai_monthly_credits" or full == "google_ai.monthly_credits" then
              if tonumber(val) then googleAiMonthlyCredits = val end
            elseif full == "google_ai_plan_sync_mode" or full == "google_ai.plan_sync_mode" then
              local m = string.lower(trim(unquoteTomlString(val) or "auto"))
              googleAiPlanSyncMode = (m == "off") and "off" or "auto"
            elseif full == "agy_bin" or full == "google_ai.agy_bin" then
              agyBin = trim(unquoteTomlString(val) or "")
            elseif full == "bridge_addr" or full == "bridge.addr" then
              bridgeAddr = trim(unquoteTomlString(val) or "")
            elseif full == "bridge_token" or full == "bridge.token" then
              bridgeToken = trim(unquoteTomlString(val) or "")
            elseif full == "flow_url" or full == "bridge.flow_url" then
              local s = trim(unquoteTomlString(val) or "")
              if s ~= "" then flowUrl = s end
            elseif full == "browser_cmd" or full == "bridge.browser_cmd" then
              browserCmd = trim(unquoteTomlString(val) or "")
            elseif full == "terminal_cmd" then
              local s = trim(unquoteTomlString(val) or "")
              if s ~= "" then terminalCmd = s end
            end
          end
        end
      end
    end
  end
end

local function buildConfigToml(): (string?, string?)
  local dayNum = tonumber(trim(openaiCycleDay))
  if not dayNum or dayNum ~= math.floor(dayNum) or dayNum < 1 or dayNum > 28 then
    return nil, "OpenAI cycle start day must be an integer between 1 and 28."
  end

  local oaiGrant = tonumber(trim(openaiMonthlyGrant))
  if not oaiGrant or oaiGrant <= 0 then
    return nil, "OpenAI monthly grant USD must be positive (e.g. 100)."
  end

  local gcpGrant = tonumber(trim(gcpMonthlyGrant))
  if not gcpGrant or gcpGrant <= 0 then
    return nil, "GCP monthly grant USD must be positive (e.g. 40 or 100)."
  end

  local aiDayNum = tonumber(trim(googleAiCycleDay))
  if not aiDayNum or aiDayNum ~= math.floor(aiDayNum) or aiDayNum < 1 or aiDayNum > 28 then
    return nil, "Google AI Credits cycle start day must be an integer between 1 and 28."
  end

  local aiGrant = tonumber(trim(googleAiMonthlyCredits))
  if not aiGrant or aiGrant <= 0 then
    return nil, "Google AI monthly credits must be positive (e.g. 10000 or 25000)."
  end

  local gcpDayNum = tonumber(trim(gcpCycleDay)) or 1
  if gcpDayNum < 1 or gcpDayNum > 28 then gcpDayNum = 1 end
  local colabDayNum = tonumber(trim(colabCycleDay)) or 1
  if colabDayNum < 1 or colabDayNum > 28 then colabDayNum = 1 end
  local colabGrant = tonumber(trim(colabMonthlyGrant)) or 2000
  if colabGrant <= 0 then colabGrant = 2000 end

  local term = trim(terminalCmd)
  if term == "" then
    return nil, "Terminal command cannot be empty (e.g. foot -e subtrack -w)."
  end

  local gcpMode = GCP_MODES[gcpModeIndex + 1] or "manual"
  local bqTable = trim(gcpBqTable)
  if gcpMode == "bigquery" and bqTable ~= "" then
    if not string.match(bqTable, "^[%w_%-]+%.[%w_]+%.[%w_%-]+$") then
      return nil, "BigQuery table must look like project.dataset.table."
    end
  end

  local lines = {
    "# ai-subtrack configuration (~/.config/subtrack/config.toml)",
    "# Environment variable OPENAI_ADMIN_KEY overrides openai_admin_key below.",
    "",
    "openai_admin_key = " .. quoteTomlString(trim(openaiApiKey)),
    "openai_cycle_start_day = " .. tostring(dayNum),
    "openai_monthly_grant_usd = " .. tostring(oaiGrant),
  }
  if trim(openaiBaseUrl) ~= "" then
    table.insert(lines, "openai_base_url = " .. quoteTomlString(trim(openaiBaseUrl)))
  end
  table.insert(lines, "codex_sync_mode = " .. quoteTomlString(codexSyncMode))
  if trim(codexBaseUrl) ~= "" then
    table.insert(lines, "codex_base_url = " .. quoteTomlString(trim(codexBaseUrl)))
  end

  table.insert(lines, "")
  table.insert(lines, '# GCP billing mode: "manual" or "bigquery"')
  table.insert(lines, "gcp_billing_mode = " .. quoteTomlString(gcpMode))
  table.insert(lines, "gcp_bq_table = " .. quoteTomlString(bqTable))
  table.insert(lines, "gcp_cycle_start_day = " .. tostring(math.floor(gcpDayNum)))
  table.insert(lines, "gcp_monthly_grant_usd = " .. tostring(gcpGrant))
  table.insert(lines, "")
  table.insert(lines, "colab_sync_mode = " .. quoteTomlString(colabSyncMode))
  table.insert(lines, "colab_cycle_start_day = " .. tostring(math.floor(colabDayNum)))
  table.insert(lines, "colab_monthly_grant_ccu = " .. tostring(colabGrant))
  table.insert(lines, "")
  table.insert(lines, "google_ai_cycle_start_day = " .. tostring(aiDayNum))
  table.insert(lines, "google_ai_monthly_credits = " .. tostring(aiGrant))
  table.insert(lines, "google_ai_plan_sync_mode = " .. quoteTomlString(googleAiPlanSyncMode))
  if trim(agyBin) ~= "" then
    table.insert(lines, "agy_bin = " .. quoteTomlString(trim(agyBin)))
  end
  table.insert(lines, "")
  table.insert(lines, "# Localhost browser bridge for 1-click Flow AI Credits & OpenAI grant sync")
  table.insert(lines, "bridge_addr = " .. quoteTomlString(trim(bridgeAddr)))
  if trim(bridgeToken) ~= "" then
    table.insert(lines, "bridge_token = " .. quoteTomlString(trim(bridgeToken)))
  end
  table.insert(lines, "flow_url = " .. quoteTomlString(trim(flowUrl) ~= "" and trim(flowUrl) or "https://labs.google/fx/tools/flow"))
  table.insert(lines, "browser_cmd = " .. quoteTomlString(trim(browserCmd)))
  table.insert(lines, "")
  table.insert(lines, "# Command used by Noctalia Shell to launch the watch TUI")
  table.insert(lines, "terminal_cmd = " .. quoteTomlString(term))
  table.insert(lines, "")
  table.insert(lines, "# Noctalia status bar display")
  table.insert(lines, "[bar]")
  table.insert(lines, "show_codex = " .. (barShowCodex and "true" or "false"))
  table.insert(lines, "show_gemini = " .. (barShowGemini and "true" or "false"))
  table.insert(lines, "show_ring_percent = " .. (barShowRingPct and "true" or "false"))
  table.insert(lines, "show_openai_api = " .. (barShowOpenAiApi and "true" or "false"))
  table.insert(lines, "show_gcp = " .. (barShowGcp and "true" or "false"))
  table.insert(lines, "show_colab = " .. (barShowColab and "true" or "false"))
  table.insert(lines, "show_ai_credits = " .. (barShowAiCredits and "true" or "false"))
  table.insert(lines, "show_claim_alerts = " .. (barShowClaimAlerts and "true" or "false"))
  table.insert(lines, "")
  table.insert(lines, "# Configurable Google Colab GPU burn rates (CCU / hour)")
  table.insert(lines, "[colab_gpu_rates]")

  local rateKeys: { string } = {}
  for k, _ in pairs(gpuRates) do
    table.insert(rateKeys, k)
  end
  table.sort(rateKeys)
  for _, k in ipairs(rateKeys) do
    table.insert(lines, k .. " = " .. gpuRates[k])
  end
  table.insert(lines, "")

  return table.concat(lines, "\n"), nil
end

local function fieldLabel(text: string, hint: string?)
  if hint and hint ~= "" then
    return ui.row({ justify = "space_between", align = "center" }, {
      ui.label({ text = text, fontSize = 11, fontWeight = "medium", color = TEXT_PRIMARY }),
      ui.label({ text = hint, fontSize = 10, color = TEXT_MUTED }),
    })
  end
  return ui.label({ text = text, fontSize = 11, fontWeight = "medium", color = TEXT_PRIMARY })
end

local function openExternalUrl(url: string)
  if not string.match(url, "^https?://[%w%-%._~:/%?#%[%]@!$&'%(%)%*%+,;=%%]+$") then
    return
  end
  local quoted = "'" .. string.gsub(url, "'", "'\\''") .. "'"
  noctalia.runAsync("xdg-open " .. quoted)
end

local function renderToggleRow(keyName: string, title: string, subtitle: string, checked: boolean, handler: string)
  return ui.row({ justify = "space_between", align = "center", gap = 8 }, {
    ui.column({ gap = 1, flexGrow = 1 }, {
      ui.label({ text = title, fontSize = 11, fontWeight = "medium", color = TEXT_PRIMARY }),
      ui.label({ text = subtitle, fontSize = 10, color = TEXT_MUTED }),
    }),
    ui.toggle({
      key = keyName .. "-" .. tostring(formRev),
      checked = checked,
      onChange = handler,
    }),
  })
end

local function renderOAuthRow(title: string, subtitleDisconnected: string, auth: any, loginHandler: string, logoutHandler: string?)
  local st = safeStr(auth.state, "disconnected")
  local email = safeStr(auth.email, "")
  local detail = safeStr(auth.detail, "")
  local errMsg = safeStr(auth.error, "")
  local managed = auth.managed == true

  local dotColor = TEXT_MUTED
  local subText = subtitleDisconnected
  local subColor = TEXT_MUTED
  local btnText = "Sign in"
  local btnVariant = "primary"
  local btnHandler = loginHandler
  local btnEnabled = true

  if st == "connected" then
    dotColor = EMERALD
    subColor = EMERALD
    if email ~= "" and detail ~= "" and detail ~= "Connected" then
      subText = email .. " · " .. detail
    elseif email ~= "" then
      subText = "Connected · " .. email
    elseif detail ~= "" then
      subText = "Connected · " .. detail
    else
      subText = "Connected"
    end
    if logoutHandler and managed then
      btnText = "Sign out"
      btnVariant = "outline"
      btnHandler = logoutHandler
    else
      btnText = "Re-login"
      btnVariant = "outline"
      btnHandler = loginHandler
    end
  elseif st == "pending" then
    dotColor = AMBER
    subColor = AMBER
    subText = "Waiting for browser sign-in…"
    btnText = "Signing in…"
    btnVariant = "outline"
    btnEnabled = false
  elseif st == "error" then
    dotColor = RED
    subColor = RED
    subText = errMsg ~= "" and errMsg or "Sign-in failed — try again"
    btnText = "Retry"
    btnVariant = "primary"
  end

  return ui.row({ justify = "space_between", align = "center", gap = 8 }, {
    ui.column({ gap = 2, flexGrow = 1 }, {
      ui.row({ gap = 6, align = "center" }, {
        ui.box({ width = 7, height = 7, radius = 4, fill = dotColor }),
        ui.label({ text = title, fontSize = 11, fontWeight = "semibold", color = TEXT_PRIMARY }),
      }),
      ui.label({
        text = subText,
        fontSize = 10,
        color = subColor,
        maxLines = 2,
      }),
    }),
    ui.button({
      text = btnText,
      fontSize = 11,
      height = 28,
      variant = btnVariant,
      contentAlign = "center",
      enabled = btnEnabled,
      onClick = btnHandler,
    }),
  })
end

local function render()
  local isBigQuery = (gcpModeIndex == 1)

  local gcpCardChildren: { any } = {
    ui.row({ justify = "space_between", align = "center" }, {
      ui.label({ text = "Google AI Ultra (GCP & AI Credits)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
      ui.button({
        text = isBigQuery and "BQ Export" or "GCP Billing",
        glyph = "external-link",
        glyphSize = 11,
        fontSize = 10,
        height = 24,
        variant = "ghost",
        contentAlign = "center",
        tooltip = isBigQuery and "Open Google Cloud BigQuery Billing Export" or "Open Google Cloud Billing Console",
        onClick = "onOpenGcpBilling",
      }),
    }),
    ui.row({ gap = 8, align = "center" }, {
      ui.column({ gap = 4, flexGrow = 1 }, {
        fieldLabel("GCP Monthly ($)", "40 or 100"),
        ui.input({
          key = "gcp-grant-" .. tostring(formRev),
          value = gcpMonthlyGrant,
          placeholder = "40",
          fontSize = 12,
          controlSize = "sm",
          onChange = "onGcpGrantChanged",
          onSubmit = "onSaveClicked",
        }),
      }),
      ui.column({ gap = 4, flexGrow = 1 }, {
        fieldLabel("AI Credits / mo", "10k or 25k"),
        ui.input({
          key = "ai-grant-" .. tostring(formRev),
          value = googleAiMonthlyCredits,
          placeholder = "10000",
          fontSize = 12,
          controlSize = "sm",
          onChange = "onAiGrantChanged",
          onSubmit = "onSaveClicked",
        }),
      }),
      ui.column({ gap = 4, width = 76 }, {
        fieldLabel("AI Day", "1–28"),
        ui.input({
          key = "ai-day-" .. tostring(formRev),
          value = googleAiCycleDay,
          placeholder = "1",
          fontSize = 12,
          controlSize = "sm",
          onChange = "onAiCycleDayChanged",
          onSubmit = "onSaveClicked",
        }),
      }),
    }),
    fieldLabel("GCP Billing Mode", nil),
    ui.select({
      key = "gcp-mode-" .. tostring(formRev),
      options = GCP_MODE_LABELS,
      selectedIndex = gcpModeIndex,
      controlSize = "sm",
      onChange = "onGcpModeChanged",
    }),
  }

  if isBigQuery then
    table.insert(gcpCardChildren, fieldLabel("BigQuery Export Table", "optional · auto-detected"))
    table.insert(gcpCardChildren, ui.row({ gap = 6, align = "center" }, {
      ui.input({
        key = "gcp-bq-" .. tostring(formRev),
        value = gcpBqTable,
        placeholder = "Blank = auto-detect on sync",
        fontSize = 12,
        controlSize = "sm",
        flexGrow = 1,
        onChange = "onGcpBqChanged",
        onSubmit = "onSaveClicked",
      }),
      ui.button({
        text = discoveringBq and "…" or "Detect",
        glyph = "refresh",
        glyphSize = 11,
        fontSize = 11,
        height = 32,
        variant = "outline",
        contentAlign = "center",
        enabled = (not discoveringBq) and (not settingUpBq),
        tooltip = "Scan accessible GCP projects for an existing gcp_billing_export_v1_* table",
        onClick = "onDiscoverGcpBq",
      }),
    }))
    table.insert(gcpCardChildren, ui.row({ gap = 6, align = "center" }, {
      ui.button({
        text = settingUpBq and "Provisioning BigQuery…" or "1-Click Setup BQ (Enable API + Dataset)",
        glyph = "plus",
        glyphSize = 11,
        fontSize = 11,
        height = 28,
        flexGrow = 1,
        variant = "outline",
        contentAlign = "center",
        enabled = (not settingUpBq) and (not discoveringBq),
        tooltip = "Enable bigquery.googleapis.com, create billing_export dataset, prefill table, and open GCP Billing Export (click 'Enable standard export')",
        onClick = "onSetupGcpBq",
      }),
    }))
  end

  local apiKeyHint = envKeyPresent and "OPENAI_ADMIN_KEY env set" or "saved chmod 600"
  local apiKeyPlaceholder = envKeyPresent and "Overridden by OPENAI_ADMIN_KEY env var" or "sk-admin-..."

  local scrollChildren: { any } = {
    -- Card 0: Status Bar Display Configuration
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "Status Bar Display", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.label({ text = "circular rings & chips", fontSize = 10, color = TEXT_MUTED }),
      }),
      renderToggleRow("bar-codex", "Codex limit ring", "OpenAI logo inside circular quota gauge", barShowCodex, "onBarCodexChanged"),
      renderToggleRow("bar-gemini", "Gemini limit ring", "Gemini logo inside circular quota gauge", barShowGemini, "onBarGeminiChanged"),
      renderToggleRow("bar-pct", "Show % next to rings", "Display percentage text beside circular gauges", barShowRingPct, "onBarRingPctChanged"),
      ui.separator({ color = BORDER, thickness = 1 }),
      renderToggleRow("bar-oai", "OpenAI API credits ($)", "Show monthly $ remaining & reset countdown", barShowOpenAiApi, "onBarOpenAiApiChanged"),
      renderToggleRow("bar-gcp", "GCP credits ($)", "Show Google Cloud Ultra credit balance", barShowGcp, "onBarGcpChanged"),
      renderToggleRow("bar-colab", "Colab CCUs", "Show live Google Colab compute units", barShowColab, "onBarColabChanged"),
      renderToggleRow("bar-ai", "AI Credits (Flow/Veo)", "Show monthly Flow / Veo credits", barShowAiCredits, "onBarAiCreditsChanged"),
      renderToggleRow("bar-alerts", "Claim alert banner", "Highlight pending manual grant claims in bar", barShowClaimAlerts, "onBarClaimAlertsChanged"),
    }),

    -- Card 1: 1-Click Account Logins (Codex, Google AI Plan, Colab, GCP)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 9,
      align = "stretch",
    }, {
      ui.label({
        text = "Account Logins (Auto-Sync)",
        fontSize = 12,
        fontWeight = "semibold",
        color = TEXT_PRIMARY,
      }),
      renderOAuthRow(
        "OpenAI Codex Limits",
        "Auto-sync ChatGPT Pro / Codex 5h & weekly limits",
        codexAuth,
        "onLoginCodexClicked",
        "onLogoutCodexClicked"
      ),
      ui.separator({ color = BORDER, thickness = 1 }),
      renderOAuthRow(
        "Google AI Plan Limits",
        "Auto-sync Gemini & Claude/GPT quota via agy CLI",
        googleAiAuth,
        "onLoginGoogleAiClicked",
        nil
      ),
      ui.separator({ color = BORDER, thickness = 1 }),
      renderOAuthRow(
        "Google Colab",
        "Auto-sync live CCUs & active GPU burn rate",
        colabAuth,
        "onLoginColabClicked",
        "onLogoutColabClicked"
      ),
      ui.separator({ color = BORDER, thickness = 1 }),
      renderOAuthRow(
        "Google Cloud (GCP)",
        "Auto-sync BigQuery billing & promo credits",
        gcpAuth,
        "onLoginGcpClicked",
        "onLogoutGcpClicked"
      ),
      ui.separator({ color = BORDER, thickness = 1 }),
      ui.column({ gap = 6, align = "stretch" }, {
        ui.row({ justify = "space_between", align = "center", gap = 8 }, {
          ui.column({ gap = 2, flexGrow = 1 }, {
            ui.row({ gap = 6, align = "center" }, {
              ui.box({ width = 7, height = 7, radius = 4, fill = trim(bridgeAddr) ~= "" and EMERALD or TEXT_MUTED }),
              ui.label({ text = "Browser Bridge (Flow & OAI)", fontSize = 11, fontWeight = "semibold", color = TEXT_PRIMARY }),
            }),
            ui.label({
              text = "Works in any $BROWSER (Userscript or unpacked extension)",
              fontSize = 10,
              color = TEXT_MUTED,
              maxLines = 2,
            }),
          }),
          ui.button({
            text = "Install",
            glyph = "external-link",
            glyphSize = 11,
            fontSize = 10,
            height = 28,
            variant = "outline",
            contentAlign = "center",
            tooltip = "Open 1-click userscript install URL in $BROWSER (Violentmonkey/Tampermonkey)",
            onClick = "onInstallBridgeUserscript",
          }),
        }),
        ui.row({ gap = 6, align = "center" }, {
          ui.button({
            text = "Sync OAI",
            glyph = "refresh",
            glyphSize = 11,
            fontSize = 10,
            height = 28,
            flexGrow = 1,
            variant = "outline",
            contentAlign = "center",
            tooltip = "Open OpenAI Credit Grants in $BROWSER and capture live balance + expiry",
            onClick = "onSyncOpenAIFromSettings",
          }),
          ui.button({
            text = "Sync Flow",
            glyph = "refresh",
            glyphSize = 11,
            fontSize = 10,
            height = 28,
            flexGrow = 1,
            variant = "outline",
            contentAlign = "center",
            tooltip = "Open Google Flow in $BROWSER and capture live AI Credits",
            onClick = "onSyncFlowFromSettings",
          }),
        }),
      }),
    }),

    -- Card 1: OpenAI Pro
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "OpenAI Pro API Credits", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        envKeyPresent
          and ui.row({ gap = 5, align = "center" }, {
            ui.box({ width = 6, height = 6, radius = 3, fill = EMERALD }),
            ui.label({ text = "Env Key Active", fontSize = 10, fontWeight = "medium", color = EMERALD }),
          })
          or ui.button({
            text = "Billing Cycle",
            glyph = "external-link",
            glyphSize = 11,
            fontSize = 10,
            height = 24,
            variant = "ghost",
            contentAlign = "center",
            tooltip = "Open OpenAI Billing Overview to check renewal day",
            onClick = "onOpenOpenAIBilling",
          }),
      }),
      ui.row({ gap = 8, align = "center" }, {
        ui.column({ gap = 4, flexGrow = 1 }, {
          fieldLabel("Cycle Start Day", "1 – 28"),
          ui.input({
            key = "oai-day-" .. tostring(formRev),
            value = openaiCycleDay,
            placeholder = "25",
            fontSize = 12,
            controlSize = "sm",
            onChange = "onCycleDayChanged",
            onSubmit = "onSaveClicked",
          }),
        }),
        ui.column({ gap = 4, flexGrow = 1 }, {
          fieldLabel("Monthly Grant ($)", "100 / 200 / 500"),
          ui.input({
            key = "oai-grant-" .. tostring(formRev),
            value = openaiMonthlyGrant,
            placeholder = "100",
            fontSize = 12,
            controlSize = "sm",
            onChange = "onOpenAIGrantChanged",
            onSubmit = "onSaveClicked",
          }),
        }),
      }),
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "OpenAI Admin API Key", fontSize = 11, fontWeight = "medium", color = TEXT_PRIMARY }),
        ui.button({
          text = "Get Admin Key",
          glyph = "external-link",
          glyphSize = 11,
          fontSize = 10,
          height = 24,
          variant = "outline",
          contentAlign = "center",
          tooltip = "Open platform.openai.com Admin Keys page (requires Org Owner sk-admin-...)",
          onClick = "onOpenOpenAIAdminKeys",
        }),
      }),
      ui.row({ gap = 6, align = "center" }, {
        ui.input({
          key = "oai-key-" .. tostring(formRev) .. "-" .. tostring(keyFieldRev),
          value = openaiApiKey,
          placeholder = apiKeyPlaceholder,
          password = not showApiKey,
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onApiKeyChanged",
          onSubmit = "onSaveClicked",
        }),
        ui.button({
          text = showApiKey and "Hide" or "Show",
          glyph = "eye",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "outline",
          contentAlign = "center",
          onClick = "onToggleShowKey",
        }),
      }),
      ui.label({
        text = "Polls /organization/costs & usage · " .. apiKeyHint,
        fontSize = 10,
        color = TEXT_MUTED,
      }),
    }),

    -- Card 2: Google AI Ultra (GCP + AI Credits)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, gcpCardChildren),

    -- Card 4: Terminal & Browser Launchers
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.label({ text = "Launchers (TUI & $BROWSER)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
      fieldLabel("Terminal Command", "used by [TUI]"),
      ui.input({
        key = "term-cmd-" .. tostring(formRev),
        value = terminalCmd,
        placeholder = "foot -e subtrack -w",
        fontSize = 12,
        controlSize = "sm",
        onChange = "onTerminalCmdChanged",
        onSubmit = "onSaveClicked",
      }),
      fieldLabel("Browser Command", "blank = $BROWSER / xdg-open"),
      ui.input({
        key = "browser-cmd-" .. tostring(formRev),
        value = browserCmd,
        placeholder = "auto ($BROWSER or xdg-open; e.g. brave / firefox)",
        fontSize = 12,
        controlSize = "sm",
        onChange = "onBrowserCmdChanged",
        onSubmit = "onSaveClicked",
      }),
    }),
  }

  local rootChildren: { any } = {
    -- Pinned Header
    ui.row({ justify = "space_between", align = "center" }, {
      ui.column({ gap = 2 }, {
        ui.label({ text = "AI SUBTRACK SETTINGS", fontSize = 12, fontWeight = "bold", color = TEXT_PRIMARY }),
        ui.label({ text = CONFIG_PATH, fontSize = 10, color = TEXT_MUTED }),
      }),
      ui.button({
        glyph = "close",
        glyphSize = 13,
        width = 28,
        height = 26,
        variant = "ghost",
        contentAlign = "center",
        tooltip = "Close settings",
        onClick = "onCancelClicked",
      }),
    }),

    -- Scrollable middle cards
    ui.scroll({
      flexGrow = 1,
      gap = 10,
      align = "stretch",
    }, scrollChildren),
  }

  if statusError then
    table.insert(rootChildren, ui.label({
      text = statusError,
      fontSize = 11,
      fontWeight = "medium",
      color = RED,
      maxLines = 2,
    }))
  elseif statusInfo then
    table.insert(rootChildren, ui.label({
      text = statusInfo,
      fontSize = 11,
      color = AMBER,
      maxLines = 2,
    }))
  end

  -- Pinned Footer
  table.insert(rootChildren, ui.row({ gap = 8, justify = "end", align = "center" }, {
    ui.button({
      text = "Cancel",
      fontSize = 12,
      height = 32,
      variant = "outline",
      enabled = not saving,
      onClick = "onCancelClicked",
    }),
    ui.button({
      text = saving and "Saving..." or "Save & Sync",
      fontSize = 12,
      height = 32,
      variant = "primary",
      enabled = not saving,
      onClick = "onSaveClicked",
    }),
  }))

  panel.render(ui.column({
    flexGrow = 1,
    gap = 10,
    align = "stretch",
  }, rootChildren))
end

-- ── OAuth Sign-In / Sign-Out Handlers ───────────────────────────────────────

function onLoginCodexClicked()
  codexAuth = { state = "pending", email = "", detail = "Waiting for browser sign-in…", error = "", managed = true }
  statusError = nil
  statusInfo = "Browser opened for OpenAI Codex sign-in — approve access to enable auto-refreshing OAuth."
  render()
  noctalia.runAsync("subtrack login codex")
end

function onLogoutCodexClicked()
  noctalia.runAsync("subtrack logout codex", function(_res)
    codexAuth = { state = "disconnected", email = "", detail = "", error = "", managed = false }
    loadAuthStatusFromDisk()
    bumpSharedRevision()
    render()
  end, 15000)
end

function onLoginGoogleAiClicked()
  googleAiAuth = { state = "pending", email = "", detail = "Waiting for browser sign-in…", error = "", managed = false }
  statusError = nil
  statusInfo = "Launched Antigravity (agy login) for Google AI plan quota limits."
  render()
  noctalia.runAsync("subtrack login google-ai")
end

function onLoginColabClicked()
  colabAuth = { state = "pending", email = "", detail = "Waiting for browser sign-in…", error = "" }
  statusError = nil
  statusInfo = "Browser opened for Google Colab sign-in — approve access to start auto-sync."
  render()
  -- Detached fire-and-forget launch (no 60s timeout cap during 2FA); update() polls auth_status.json.
  noctalia.runAsync("subtrack login colab")
end

function onLogoutColabClicked()
  noctalia.runAsync("subtrack logout colab", function(_res)
    colabAuth = { state = "disconnected", email = "", detail = "", error = "" }
    loadAuthStatusFromDisk()
    bumpSharedRevision()
    render()
  end, 15000)
end

function onLoginGcpClicked()
  gcpAuth = { state = "pending", email = "", detail = "Waiting for browser sign-in…", error = "", discovered_bq_table = "" }
  statusError = nil
  statusInfo = "Browser opened for Google Cloud sign-in — approve access to enable BigQuery sync."
  render()
  noctalia.runAsync("subtrack login gcp")
end

function onLogoutGcpClicked()
  noctalia.runAsync("subtrack logout gcp", function(_res)
    gcpAuth = { state = "disconnected", email = "", detail = "", error = "", discovered_bq_table = "" }
    loadAuthStatusFromDisk()
    bumpSharedRevision()
    render()
  end, 15000)
end

-- ── Bar Display Toggle Handlers ─────────────────────────────────────────────

local function asBool(v: any): boolean
  return v == true or v == "true" or v == "1"
end

function onBarCodexChanged(val)
  barShowCodex = asBool(val)
  render()
end

function onBarGeminiChanged(val)
  barShowGemini = asBool(val)
  render()
end

function onBarRingPctChanged(val)
  barShowRingPct = asBool(val)
  render()
end

function onBarOpenAiApiChanged(val)
  barShowOpenAiApi = asBool(val)
  render()
end

function onBarGcpChanged(val)
  barShowGcp = asBool(val)
  render()
end

function onBarColabChanged(val)
  barShowColab = asBool(val)
  render()
end

function onBarAiCreditsChanged(val)
  barShowAiCredits = asBool(val)
  render()
end

function onBarClaimAlertsChanged(val)
  barShowClaimAlerts = asBool(val)
  render()
end

-- ── Input & Button Handlers (named globals for plugin_api = 3) ──────────────

function onCycleDayChanged(val)
  openaiCycleDay = val or ""
  statusError = nil
end

function onOpenAIGrantChanged(val)
  openaiMonthlyGrant = val or ""
  statusError = nil
end

function onApiKeyChanged(val)
  openaiApiKey = val or ""
  statusError = nil
end

function onToggleShowKey()
  showApiKey = not showApiKey
  keyFieldRev = keyFieldRev + 1
  render()
end

function onGcpGrantChanged(val)
  gcpMonthlyGrant = val or ""
  statusError = nil
end

function onAiGrantChanged(val)
  googleAiMonthlyCredits = val or ""
  statusError = nil
end

function onAiCycleDayChanged(val)
  googleAiCycleDay = val or ""
  statusError = nil
end

function onGcpModeChanged(idx, _text)
  gcpModeIndex = tonumber(idx) or 0
  statusError = nil
  if gcpModeIndex == 1 and trim(gcpBqTable) == "" and gcpAuth.discovered_bq_table ~= "" then
    gcpBqTable = gcpAuth.discovered_bq_table
    formRev = formRev + 1
  end
  render()
end

function onGcpBqChanged(val)
  gcpBqTable = val or ""
  statusError = nil
end

function onDiscoverGcpBq()
  if discoveringBq or settingUpBq then
    return
  end
  discoveringBq = true
  statusError = nil
  statusInfo = "Scanning accessible GCP projects for BigQuery billing export table..."
  render()

  noctalia.runAsync("subtrack discover-gcp --json", function(res)
    discoveringBq = false
    local raw = (res and type(res.stdout) == "string") and trim(res.stdout) or ""
    local decoded = raw ~= "" and noctalia.json.decode(raw) or nil
    if type(decoded) == "table" and decoded.ok == true and type(decoded.table) == "string" and trim(decoded.table) ~= "" then
      gcpBqTable = trim(decoded.table)
      formRev = formRev + 1
      statusError = nil
      statusInfo = "Detected BigQuery table: " .. gcpBqTable
    else
      statusInfo = nil
      local errMsg = (type(decoded) == "table" and type(decoded.error) == "string" and trim(decoded.error) ~= "")
        and trim(decoded.error)
        or ((res and type(res.stderr) == "string" and trim(res.stderr) ~= "") and trim(res.stderr)
          or "No gcp_billing_export_v1_* table found — click '1-Click Setup BQ' above.")
      statusError = errMsg
    end
    render()
  end, 25000)
end

function onSetupGcpBq()
  if settingUpBq or discoveringBq then
    return
  end
  settingUpBq = true
  statusError = nil
  statusInfo = "Enabling BigQuery API & creating billing_export dataset on GCP..."
  render()

  noctalia.runAsync("subtrack setup-gcp-bq --open --json", function(res)
    settingUpBq = false
    local raw = (res and type(res.stdout) == "string") and trim(res.stdout) or ""
    local decoded = raw ~= "" and noctalia.json.decode(raw) or nil
    if type(decoded) == "table" and decoded.ok == true then
      local expected = type(decoded.expected_table) == "string" and trim(decoded.expected_table) or ""
      if expected ~= "" then
        gcpBqTable = expected
        formRev = formRev + 1
      end
      statusError = nil
      if decoded.already_configured == true then
        statusInfo = "Already configured! Detected: " .. expected
      else
        local ds = type(decoded.dataset_id) == "string" and trim(decoded.dataset_id) or "billing_export"
        statusInfo = "BigQuery API & dataset '" .. ds .. "' ready! Click 'Enable standard export' -> select '" .. ds .. "' -> Save, then Save & Sync here."
      end
    else
      statusInfo = nil
      local errMsg = (type(decoded) == "table" and type(decoded.error) == "string" and trim(decoded.error) ~= "")
        and trim(decoded.error)
        or ((res and type(res.stderr) == "string" and trim(res.stderr) ~= "") and trim(res.stderr)
          or "BigQuery setup failed — check GCP sign-in above.")
      statusError = errMsg
    end
    render()
  end, 50000)
end

function onTerminalCmdChanged(val)
  terminalCmd = val or ""
  statusError = nil
end

function onBrowserCmdChanged(val)
  browserCmd = val or ""
  statusError = nil
end

function onInstallBridgeUserscript()
  local addr = trim(bridgeAddr) ~= "" and trim(bridgeAddr) or "127.0.0.1:47821"
  openExternalUrl("http://" .. addr .. "/v1/bridge/install/subtrack-bridge.user.js")
end

function onSyncFlowFromSettings()
  statusError = nil
  statusInfo = "Opening Google Flow in $BROWSER — waiting for bridge sync..."
  render()
  noctalia.runAsync("subtrack sync-flow --timeout 35", function(res)
    if res and res.exitCode == 0 then
      statusInfo = "Synced Google AI Credits via browser bridge."
      bumpSharedRevision()
    else
      statusInfo = nil
      local errDetail = trim(res and (res.stderr ~= "" and res.stderr or res.stdout) or "")
      statusError = errDetail ~= "" and errDetail or "Flow sync timed out — install the Userscript or unpacked extension first."
    end
    render()
  end, 40000)
end

function onSyncOpenAIFromSettings()
  statusError = nil
  statusInfo = "Opening OpenAI Credit Grants in $BROWSER — waiting for bridge sync..."
  render()
  noctalia.runAsync("subtrack sync-flow --openai --timeout 45", function(res)
    if res and res.exitCode == 0 then
      statusInfo = "Synced OpenAI credit grants via browser bridge."
      bumpSharedRevision()
    else
      statusInfo = nil
      local errDetail = trim(res and (res.stderr ~= "" and res.stderr or res.stdout) or "")
      statusError = errDetail ~= "" and errDetail or "OpenAI bridge sync timed out — sign into platform.openai.com with the bridge extension enabled."
    end
    render()
  end, 50000)
end

function onOpenOpenAIAdminKeys()
  openExternalUrl(OPENAI_ADMIN_KEYS_URL)
end

function onOpenOpenAIBilling()
  openExternalUrl(OPENAI_BILLING_URL)
end

function onOpenGcpBilling()
  if gcpModeIndex == 1 then
    openExternalUrl(GCP_BQ_EXPORT_URL)
  else
    openExternalUrl(GCP_BILLING_URL)
  end
end

function onCancelClicked()
  panel.close()
end

function onSaveClicked()
  if saving then
    return
  end

  local tomlText, valErr = buildConfigToml()
  if not tomlText then
    statusError = valErr or "Invalid configuration."
    render()
    return
  end

  local okDir, dirErr = noctalia.mkdirAll(CONFIG_DIR)
  if not okDir then
    statusError = "Failed to create config dir: " .. tostring(dirErr)
    render()
    return
  end

  local okWrite, writeErr = noctalia.writeFile(CONFIG_PATH, tomlText)
  if not okWrite then
    local errStr = tostring(writeErr or "")
    local lowerErr = string.lower(errStr)
    if string.find(lowerErr, "read-only", 1, true) or string.find(lowerErr, "permission denied", 1, true) then
      statusError = "config.toml is read-only (managed declaratively by Nix/Home Manager) — edit your Nix config instead."
    else
      statusError = "Failed to write config.toml: " .. errStr
    end
    render()
    return
  end

  saving = true
  statusError = nil
  statusInfo = "Saved config.toml — running subtrack sync..."
  -- Refresh bar widget immediately so [bar] toggle changes apply in <50ms.
  bumpSharedRevision()
  render()

  noctalia.runAsync('chmod 600 "$HOME/.config/subtrack/config.toml" && subtrack sync', function(res)
    saving = false
    if res and res.exitCode == 0 then
      statusInfo = nil
      bumpSharedRevision()
      noctalia.notify("AI SubTrack", "Settings saved to config.toml and synced.")
      panel.close()
    else
      statusInfo = nil
      local errDetail = (res and res.stderr and trim(res.stderr) ~= "") and trim(res.stderr) or "subtrack sync failed"
      statusError = "Saved config, but sync failed: " .. errDetail
      bumpSharedRevision()
      render()
    end
  end, 30000)
end

-- ── Panel Lifecycle ─────────────────────────────────────────────────────────

function onOpen(_context)
  noctalia.setUpdateInterval(AUTH_POLL_MS)
  showApiKey = false
  saving = false
  discoveringBq = false
  settingUpBq = false
  statusError = nil
  statusInfo = nil
  lastAuthSignature = ""
  loadConfigFromDisk()
  loadAuthStatusFromDisk()
  -- Refresh auth_status.json asynchronously so any CLI login/logout reflects immediately.
  noctalia.runAsync("subtrack auth-status", function(_res)
    if loadAuthStatusFromDisk() then
      render()
    end
  end, 10000)
  formRev = formRev + 1
  keyFieldRev = keyFieldRev + 1
  render()
end

function update()
  if loadAuthStatusFromDisk() then
    if codexAuth.state ~= "pending" and googleAiAuth.state ~= "pending"
      and colabAuth.state ~= "pending" and gcpAuth.state ~= "pending" and not saving then
      statusInfo = nil
    end
    render()
  end
end
