--!nonstrict
-- AI SubTrack Settings Window (Noctalia Shell Plugin API v3)
-- Centered floating panel for editing ~/.config/subtrack/config.toml:
-- OpenAI billing cycle & monthly grant + Admin API key (masked),
-- GCP billing mode & monthly grant, Google AI Credits tier, and Watch TUI launcher.

local CONFIG_DIR = "~/.config/subtrack"
local CONFIG_PATH = "~/.config/subtrack/config.toml"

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

local openaiApiKey = ""
local openaiCycleDay = "1"
local openaiMonthlyGrant = "100"
local openaiBaseUrl = ""
local gcpModeIndex = 0 -- 0 = manual, 1 = bigquery
local gcpBqTable = ""
local gcpCycleDay = "1"
local gcpMonthlyGrant = "40"
local colabSyncMode = "auto"
local colabCycleDay = "1"
local colabMonthlyGrant = "2000"
local googleAiCycleDay = "1"
local googleAiMonthlyCredits = "25000"
local terminalCmd = "foot -e subtrack -w"
local gpuRates: { [string]: string } = {
  t4 = "1.9",
  l4 = "4.8",
  g4 = "6.5",
  a100 = "14.0",
}

local statusError: string? = nil
local statusInfo: string? = nil
local saving = false

local function trim(s: string): string
  return (string.match(s, "^%s*(.-)%s*$") or "")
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
  gcpModeIndex = 0
  gcpBqTable = ""
  gcpCycleDay = "1"
  gcpMonthlyGrant = "40"
  colabSyncMode = "auto"
  colabCycleDay = "1"
  colabMonthlyGrant = "2000"
  googleAiCycleDay = "1"
  googleAiMonthlyCredits = "25000"
  terminalCmd = "foot -e subtrack -w"
  gpuRates = {
    t4 = "1.9",
    l4 = "4.8",
    g4 = "6.5",
    a100 = "14.0",
  }
end

local function loadConfigFromDisk()
  resetDefaults()

  local envVal = noctalia.getenv("OPENAI_ADMIN_KEY")
  envKeyPresent = (type(envVal) == "string" and trim(envVal) ~= "")

  local content = noctalia.readFile(CONFIG_PATH)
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
    return nil, "Google AI monthly credits must be positive (e.g. 25000)."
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
  table.insert(lines, "")
  table.insert(lines, "# Command used by Noctalia Shell to launch the watch TUI")
  table.insert(lines, "terminal_cmd = " .. quoteTomlString(term))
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

local function bumpSharedRevision()
  local rev = noctalia.state.get("subtrack.rev")
  local n = type(rev) == "number" and rev or 0
  noctalia.state.set("subtrack.rev", n + 1)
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
          placeholder = "25000",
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
    table.insert(gcpCardChildren, fieldLabel("BigQuery Export Table", "project.dataset.table"))
    table.insert(gcpCardChildren, ui.input({
      key = "gcp-bq-" .. tostring(formRev),
      value = gcpBqTable,
      placeholder = "my-proj.billing.gcp_billing_export_v1_XXXXXX",
      fontSize = 12,
      controlSize = "sm",
      onChange = "onGcpBqChanged",
      onSubmit = "onSaveClicked",
    }))
  end

  local apiKeyHint = envKeyPresent and "OPENAI_ADMIN_KEY env set" or "saved chmod 600"
  local apiKeyPlaceholder = envKeyPresent and "Overridden by OPENAI_ADMIN_KEY env var" or "sk-admin-..."

  local scrollChildren: { any } = {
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

    -- Card 3: Terminal
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.label({ text = "Watch TUI Launcher", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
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
  render()
end

function onGcpBqChanged(val)
  gcpBqTable = val or ""
  statusError = nil
end

function onTerminalCmdChanged(val)
  terminalCmd = val or ""
  statusError = nil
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
    statusError = "Failed to write config.toml: " .. tostring(writeErr)
    render()
    return
  end

  saving = true
  statusError = nil
  statusInfo = "Saved config.toml — running subtrack sync..."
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
  showApiKey = false
  saving = false
  statusError = nil
  statusInfo = nil
  loadConfigFromDisk()
  formRev = formRev + 1
  keyFieldRev = keyFieldRev + 1
  render()
end
