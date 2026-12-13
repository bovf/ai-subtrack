--!nonstrict
-- AI SubTrack Bar Widget (Noctalia Shell Plugin API v3)
-- Polls ~/.local/state/subtrack/state.json every 10s and renders a compact flat
-- dark-surface pill covering OpenAI API, GCP Ultra, Colab CCUs, and Google AI Credits.

local STATE_PATH = "~/.local/state/subtrack/state.json"
local PANEL_ID = "local/noctalia-subtrack:panel"
local SETTINGS_PANEL_ID = "local/noctalia-subtrack:settings"
local POLL_MS = 10000
local STALE_AFTER_SEC = 45 * 60

-- Noctalia flat dark-surface palette
local SURFACE = "#1E1E24"
local BORDER = "#2E2E34"
local AMBER = "#FF9F0A"
local RED = "#FF453A"
local AMBER_BG = "#2B2214"
local EMERALD = "#30D158"
local BLUE = "#0A84FF"
local VIOLET = "#BF5AF2"
local TEXT_PRIMARY = "#F2F2F7"
local TEXT_MUTED = "#9A9AA6"

local currentState: any = nil
local lastError: string? = nil

local function safeNum(v: any, fallback: number): number
  if type(v) == "number" and v == v then
    return v
  end
  return fallback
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

local function parseIso8601Utc(ts: any): number?
  if type(ts) ~= "string" then
    return nil
  end
  local y, m, d, hh, mm, ss = string.match(ts, "^(%d%d%d%d)%-(%d%d)%-(%d%d)[Tt](%d%d):(%d%d):(%d%d)")
  if not y then
    return nil
  end
  local yr = tonumber(y)
  local mo = tonumber(m)
  local dy = tonumber(d)
  local hr = tonumber(hh)
  local mn = tonumber(mm)
  local sc = tonumber(ss)
  if not (yr and mo and dy and hr and mn and sc) then
    return nil
  end

  local okLocal, asLocal = pcall(os.time, {
    year = yr,
    month = mo,
    day = dy,
    hour = hr,
    min = mn,
    sec = sc,
  })
  if not okLocal or type(asLocal) ~= "number" then
    return nil
  end

  local now = os.time()
  local utcNow = os.date("!*t", now)
  if type(utcNow) == "table" then
    local okOffset, utcAsLocal = pcall(os.time, utcNow :: any)
    if okOffset and type(utcAsLocal) == "number" then
      return asLocal + (now - utcAsLocal)
    end
  end
  return asLocal
end

local function ageSeconds(updatedAt: any): number?
  local epoch = parseIso8601Utc(updatedAt)
  if not epoch then
    return nil
  end
  local diff = os.time() - epoch
  if diff < 0 then
    diff = 0
  end
  return diff
end

local function formatAgeShort(secs: number?): string
  if not secs then
    return "unknown"
  end
  if secs < 60 then
    return "just now"
  end
  if secs < 3600 then
    return string.format("%dm ago", math.floor(secs / 60))
  end
  if secs < 86400 then
    return string.format("%dh ago", math.floor(secs / 3600))
  end
  return string.format("%dd ago", math.floor(secs / 86400))
end

local function formatDollarsShort(n: number): string
  return string.format("$%d", math.floor(math.max(0, n)))
end

local function formatCompactCount(n: number, suffix: string): string
  local clamped = math.max(0, n)
  if clamped >= 10000 then
    return string.format("%dk%s", math.floor(clamped / 1000 + 0.5), suffix)
  end
  if clamped >= 1000 then
    local tenths = math.floor((clamped / 1000) * 10) / 10
    return string.format("%.1fk%s", tenths, suffix)
  end
  return string.format("%d%s", math.floor(clamped + 0.5), suffix)
end

local function formatCountdownShort(ts: any): string
  local epoch = parseIso8601Utc(ts)
  if not epoch then
    return ""
  end
  local secs = epoch - os.time()
  if secs <= 0 then
    return "now"
  end
  local days = math.floor(secs / 86400)
  local hours = math.floor((secs % 86400) / 3600)
  local mins = math.floor((secs % 3600) / 60)
  if days > 0 then
    return string.format("%dd %dh", days, hours)
  end
  if hours > 0 then
    return string.format("%dh %dm", hours, mins)
  end
  return string.format("%dm", math.max(1, mins))
end

local function summarizeCodex(codex: any): (number?, string, boolean)
  if type(codex) ~= "table" or codex.configured ~= true then
    return nil, "", false
  end
  local windows = safeTable(codex.windows)
  local lowest: number? = nil
  local parts: { string } = {}
  if windows then
    for _, w in ipairs(windows) do
      if type(w) == "table" then
        local rem = math.max(0, math.min(100, safeNum(w.remaining_pct, 100 - safeNum(w.used_pct, 0))))
        if lowest == nil or rem < lowest then
          lowest = rem
        end
        local piece = string.format("%s %d%% left", safeStr(w.label, "Limit"), math.floor(rem + 0.5))
        local cd = formatCountdownShort(w.reset_at)
        if cd ~= "" then
          piece = piece .. " (" .. cd .. ")"
        end
        table.insert(parts, piece)
      end
    end
  end
  local st = safeStr(codex.status, "OK")
  local warn = (st == "HIGH_USAGE" or st == "LIMIT_REACHED")
  return lowest, table.concat(parts, " · "), warn
end

local function summarizeGoogleAIPlan(plan: any): (number?, string, boolean)
  if type(plan) ~= "table" or plan.configured ~= true then
    return nil, "", false
  end
  local groups = safeTable(plan.groups)
  local lowest: number? = nil
  local groupParts: { string } = {}
  if groups then
    for _, g in ipairs(groups) do
      if type(g) == "table" then
        local rawName = safeStr(g.name, "Plan")
        local lower = string.lower(rawName)
        local gShort = string.find(lower, "gemini", 1, true) and "Gemini"
          or (string.find(lower, "claude", 1, true) and "3P" or rawName)
        local wins = safeTable(g.windows)
        local wParts: { string } = {}
        if wins then
          for _, w in ipairs(wins) do
            if type(w) == "table" then
              local rem = math.max(0, math.min(100, safeNum(w.remaining_pct, 100 - safeNum(w.used_pct, 0))))
              if lowest == nil or rem < lowest then
                lowest = rem
              end
              local wLbl = safeStr(w.label, "")
              if wLbl == "Weekly" then
                wLbl = "7d"
              end
              table.insert(wParts, string.format("%s %d%%", wLbl, math.floor(rem + 0.5)))
            end
          end
        end
        if #wParts > 0 then
          table.insert(groupParts, gShort .. " " .. table.concat(wParts, "/"))
        end
      end
    end
  end
  local st = safeStr(plan.status, "OK")
  local warn = (st == "HIGH_USAGE" or st == "LIMIT_REACHED")
  return lowest, table.concat(groupParts, " · "), warn
end

local function limitPillColor(rem: number, defaultColor: string): string
  if rem <= 10 then
    return RED
  end
  if rem <= 25 then
    return AMBER
  end
  return defaultColor
end

local function loadState()
  local content, readErr = noctalia.readFile(STATE_PATH)
  if type(content) ~= "string" or content == "" then
    currentState = nil
    lastError = readErr or "state.json missing"
    return
  end

  local decoded, decErr = noctalia.json.decode(content)
  if type(decoded) ~= "table" then
    currentState = nil
    lastError = decErr or "invalid state.json"
    return
  end

  currentState = decoded
  lastError = nil
end

local function isAlertState(data: any): (boolean, string)
  local alerts = safeTable(data and data.alerts)
  local pools = safeTable(data and data.pools)
  local oai = safeTable(pools and pools.openai_api)

  if alerts and #alerts > 0 then
    local first = safeTable(alerts[1])
    if first then
      local id = safeStr(first.id, "")
      local due = safeNum(first.due_in_days, -1)
      if id == "oai_claim" then
        local total = safeNum(oai and oai.total, 100)
        if due > 0 then
          return true, string.format("CLAIM OAI %s · %dd", formatDollarsShort(total), math.floor(due))
        end
        return true, string.format("CLAIM OAI %s", formatDollarsShort(total))
      end
      if id == "gcp_claim" then
        return true, "LINK GCP CREDITS"
      end
      local title = safeStr(first.title, "Action required")
      return true, title
    end
  end

  if oai then
    local status = safeStr(oai.status, "OK")
    local daysLeft = math.floor(safeNum(oai.days_left, 99))
    if status == "UNDER_BURNING" and daysLeft <= 5 then
      local rem = safeNum(oai.remaining, 0)
      return true, string.format("OAI %s · %dd", formatDollarsShort(rem), math.max(0, daysLeft))
    end
  end

  return false, ""
end

local function iconPathForState(warn: boolean, muted: boolean): string
  if muted then
    return "icons/subtrack-muted.svg"
  end
  if warn then
    return "icons/subtrack-warn.svg"
  end
  if noctalia.isDarkMode() then
    return "icons/subtrack.svg"
  end
  return "icons/subtrack-light.svg"
end

local function render()
  local vertical = barWidget.isVertical()
  local iconOnly = noctalia.getConfig("icon_only") == true
  local showUsageLimits = noctalia.getConfig("show_usage_limits") ~= false

  if type(currentState) ~= "table" or type(currentState.pools) ~= "table" then
    barWidget.setTooltip("AI SubTrack · state unavailable (" .. safeStr(lastError, "run subtrack sync") .. ")")
    local missingIcon = ui.image({
      path = iconPathForState(false, true),
      width = 16,
      height = 16,
      fit = "contain",
    })
    if vertical or iconOnly then
      barWidget.render(ui.row({ align = "center", paddingH = 2 }, { missingIcon }))
      return
    end
    barWidget.render(ui.row({
      fill = SURFACE,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      paddingH = 8,
      gap = 5,
      align = "center",
    }, {
      missingIcon,
      ui.label({ text = "SubTrack · Sync needed", fontSize = 12, color = TEXT_MUTED }),
    }))
    return
  end

  local pools = currentState.pools
  local oai = safeTable(pools.openai_api) or {}
  local gcp = safeTable(pools.gcp_credits) or {}
  local colab = safeTable(pools.colab_ccu) or {}
  local aiCreds = safeTable(pools.google_ai_credits)
  local usageLimits = safeTable(currentState.usage_limits) or {}
  local codexLowest, codexTip, codexWarn = summarizeCodex(safeTable(usageLimits.codex))
  local googleLowest, googleTip, googleWarn = summarizeGoogleAIPlan(safeTable(usageLimits.google_ai_plan))

  local oaiRem = safeNum(oai.remaining, 0)
  local oaiDays = math.max(0, math.floor(safeNum(oai.days_left, 0)))
  local oaiPrepaid = safeNum(oai.prepaid_balance_usd, 0)
  local gcpRem = safeNum(gcp.remaining, 0)
  local colabRem = safeNum(colab.remaining, 0)
  local colabBank = safeNum(colab.banked_extra, 0)

  local aiRem = safeNum(aiCreds and aiCreds.remaining, 0)
  local aiTotal = safeNum(aiCreds and aiCreds.total, 0)
  local aiTopUp = safeNum(aiCreds and aiCreds.topup_credits, 0)

  local age = ageSeconds(currentState.updated_at)
  local stale = (age ~= nil) and (age > STALE_AFTER_SEC)
  local alertActive, alertText = isAlertState(currentState)

  local syncLabel = "Synced " .. formatAgeShort(age)
  if stale then
    syncLabel = syncLabel .. " (stale)"
  end

  local oaiTip = string.format("$%.2f left · %dd (%s)", oaiRem, oaiDays, safeStr(oai.status, "OK"))
  if oaiPrepaid > 0 then
    oaiTip = oaiTip .. string.format(" +$%.2f prepaid", oaiPrepaid)
  end

  local tooltipRows: { any } = {
    { key = "OpenAI API", value = oaiTip },
    { key = "GCP Ultra", value = string.format("$%.2f / $%.2f", gcpRem, safeNum(gcp.total, 40)) },
    {
      key = "Colab CCUs",
      value = colabBank > 0
        and string.format("%d CCU (+%d bank)", math.floor(colabRem), math.floor(colabBank))
        or string.format("%d CCU", math.floor(colabRem)),
    },
  }
  if aiTotal > 0 then
    local aiTip = aiTopUp > 0
      and string.format("%d / %d (+%d top-up)", math.floor(aiRem), math.floor(aiTotal), math.floor(aiTopUp))
      or string.format("%d / %d", math.floor(aiRem), math.floor(aiTotal))
    table.insert(tooltipRows, { key = "AI Credits", value = aiTip })
  end
  if codexTip ~= "" then
    table.insert(tooltipRows, { key = "Codex Limits", value = codexTip })
  end
  if googleTip ~= "" then
    table.insert(tooltipRows, { key = "Google AI Plan", value = googleTip })
  end
  table.insert(tooltipRows, { key = "Status", value = syncLabel })
  barWidget.setTooltip(tooltipRows)

  local oaiWarn = alertActive or codexWarn or googleWarn or safeStr(oai.status, "OK") == "UNDER_BURNING"
  local barIcon = ui.image({
    path = iconPathForState(oaiWarn, stale),
    width = 16,
    height = 16,
    fit = "contain",
    opacity = stale and 0.65 or 1.0,
  })

  if iconOnly then
    barWidget.render(ui.row({ align = "center", paddingH = 2 }, { barIcon }))
    return
  end

  if vertical then
    local pillBorder = alertActive and AMBER or BORDER
    local pillFill = alertActive and AMBER_BG or SURFACE
    barWidget.render(ui.column({
      fill = pillFill,
      border = pillBorder,
      borderWidth = 1,
      radius = 8,
      paddingH = 4,
      paddingV = 5,
      gap = 3,
      align = "center",
    }, {
      barIcon,
      ui.label({
        text = formatDollarsShort(oaiRem),
        fontSize = 10,
        fontWeight = "semibold",
        color = alertActive and AMBER or TEXT_PRIMARY,
      }),
    }))
    return
  end

  if alertActive then
    barWidget.render(ui.row({
      fill = AMBER_BG,
      border = AMBER,
      borderWidth = 1,
      radius = 8,
      paddingH = 8,
      gap = 5,
      align = "center",
    }, {
      barIcon,
      ui.label({
        text = alertText,
        fontSize = 12,
        fontWeight = "semibold",
        color = AMBER,
      }),
    }))
    return
  end

  local oaiColor = safeStr(oai.status, "OK") == "UNDER_BURNING" and AMBER or EMERALD
  local oaiLabel = string.format("OAI %s · %dd", formatDollarsShort(oaiRem), oaiDays)
  local gcpLabel = string.format("GCP %s", formatDollarsShort(gcpRem))
  local ccuLabel = formatCompactCount(colabRem + colabBank, " CCU")

  local children: { any } = {
    barIcon,
    ui.label({ text = oaiLabel, fontSize = 12, fontWeight = "semibold", color = oaiColor }),
  }

  if showUsageLimits and codexLowest ~= nil then
    table.insert(children, ui.label({ text = "|", fontSize = 11, color = BORDER }))
    table.insert(children, ui.label({
      text = string.format("CX %d%%", math.floor(codexLowest + 0.5)),
      fontSize = 12,
      fontWeight = "medium",
      color = limitPillColor(codexLowest, EMERALD),
    }))
  end

  table.insert(children, ui.label({ text = "|", fontSize = 11, color = BORDER }))
  table.insert(children, ui.label({ text = gcpLabel, fontSize = 12, fontWeight = "medium", color = BLUE }))
  table.insert(children, ui.label({ text = "|", fontSize = 11, color = BORDER }))
  table.insert(children, ui.label({ text = ccuLabel, fontSize = 12, fontWeight = "medium", color = TEXT_PRIMARY }))

  if aiTotal > 0 then
    table.insert(children, ui.label({ text = "|", fontSize = 11, color = BORDER }))
    table.insert(children, ui.label({
      text = formatCompactCount(aiRem + aiTopUp, " AI"),
      fontSize = 12,
      fontWeight = "medium",
      color = VIOLET,
    }))
  end

  if showUsageLimits and googleLowest ~= nil then
    table.insert(children, ui.label({ text = "|", fontSize = 11, color = BORDER }))
    table.insert(children, ui.label({
      text = string.format("G %d%%", math.floor(googleLowest + 0.5)),
      fontSize = 12,
      fontWeight = "medium",
      color = limitPillColor(googleLowest, BLUE),
    }))
  end

  if stale then
    table.insert(children, ui.label({ text = "·", fontSize = 11, color = TEXT_MUTED }))
    table.insert(children, ui.glyph({ name = "clock", size = 11, color = AMBER }))
  end

  barWidget.render(ui.row({
    fill = SURFACE,
    border = BORDER,
    borderWidth = 1,
    radius = 8,
    paddingH = 8,
    gap = 5,
    align = "center",
  }, children))
end

noctalia.state.watch("subtrack.rev", function(_rev)
  loadState()
  render()
end)

function update()
  noctalia.setUpdateInterval(POLL_MS)
  loadState()
  render()
end

function onClick()
  noctalia.togglePanel(PANEL_ID)
end

function onRightClick()
  noctalia.togglePanel(SETTINGS_PANEL_ID)
end
