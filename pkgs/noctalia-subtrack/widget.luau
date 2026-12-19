--!nonstrict
-- AI SubTrack Bar Widget (Noctalia Shell Plugin API v3)
-- Renders customizable circular usage-limit rings (OpenAI Codex & Google Gemini
-- with their respective vector logos inside) plus optional credit-pool chips,
-- configured via the [bar] section in ~/.config/subtrack/config.toml (Settings window).

local STATE_PATH = "~/.local/state/subtrack/state.json"
local CONFIG_PATH = "~/.config/subtrack/config.toml"
local SYSTEM_CONFIG_PATH = "/etc/subtrack/config.toml"
local RING_DIR = "~/.local/state/subtrack/rings"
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
local GEMINI_BLUE = "#4DA3FF"
local VIOLET = "#BF5AF2"
local TEXT_PRIMARY = "#F2F2F7"
local TEXT_MUTED = "#9A9AA6"

local RING_RADIUS = 10.2
local RING_CIRCUMFERENCE = 2 * math.pi * RING_RADIUS

local currentState: any = nil
local lastError: string? = nil
local ringDirReady = false
local lastRingPaths: { [string]: string } = {}

local barConfig = {
  show_codex = true,
  show_gemini = true,
  show_ring_percent = false,
  show_openai_api = false,
  show_gcp = false,
  show_colab = false,
  show_ai_credits = false,
  show_claim_alerts = true,
}

local function trim(s: string): string
  return (string.match(s, "^%s*(.-)%s*$") or "")
end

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

local function parseTomlBool(val: string, fallback: boolean): boolean
  local lower = string.lower(trim(val))
  if lower == "true" or lower == "1" then
    return true
  end
  if lower == "false" or lower == "0" then
    return false
  end
  return fallback
end

local function loadBarConfig()
  barConfig = {
    show_codex = true,
    show_gemini = true,
    show_ring_percent = false,
    show_openai_api = false,
    show_gcp = false,
    show_colab = false,
    show_ai_credits = false,
    show_claim_alerts = true,
  }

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
      elseif section == "bar" then
        local k, v = string.match(line, "^([%w_%-]+)%s*=%s*(.+)$")
        if k and v then
          local key = string.lower(trim(k))
          if barConfig[key] ~= nil then
            barConfig[key] = parseTomlBool(v, barConfig[key])
          end
        end
      end
    end
  end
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

local function limitAccentColor(rem: number, defaultColor: string): string
  if rem <= 10 then
    return RED
  end
  if rem <= 25 then
    return AMBER
  end
  return defaultColor
end

-- Generates a crisp 24x24 circular progress ring SVG with the provider's vector
-- logo centered inside. Writes to a content-keyed path so ui.image re-renders
-- cleanly whenever percent, accent color, or light/dark theme changes.
local function buildRingSvg(kind: string, pct: number, ringColor: string, darkMode: boolean, configured: boolean): string
  local trackColor = darkMode and "#32323D" or "#D2D2DC"
  local logoColor = darkMode and "#F2F2F7" or "#1E1E24"
  if not configured then
    logoColor = darkMode and "#7E7E8A" or "#6E6E7A"
  elseif pct <= 0 then
    trackColor = darkMode and "#4A2326" or "#F2C6C4"
  end

  local progressEl = ""
  if configured and pct >= 100 then
    progressEl = string.format(
      '<circle cx="12" cy="12" r="%.1f" fill="none" stroke="%s" stroke-width="2.3"/>',
      RING_RADIUS, ringColor
    )
  elseif configured and pct > 0 then
    local dash = (pct / 100) * RING_CIRCUMFERENCE
    progressEl = string.format(
      '<circle cx="12" cy="12" r="%.1f" fill="none" stroke="%s" stroke-width="2.3" stroke-linecap="round" stroke-dasharray="%.2f %.2f" transform="rotate(-90 12 12)"/>',
      RING_RADIUS, ringColor, dash, RING_CIRCUMFERENCE
    )
  end

  local innerLogo = ""
  if kind == "codex" then
    -- Tabler brand-openai 6-petal blossom centered cleanly inside the ring
    innerLogo = string.format(
      '<g transform="translate(12 12) scale(0.56) translate(-12 -12)" fill="none" stroke="%s" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round">'
        .. '<path d="M11.217 19.384a3.501 3.501 0 0 0 6.783 -1.217v-5.167l-6 -3.35"/>'
        .. '<path d="M5.214 15.014a3.501 3.501 0 0 0 4.446 5.266l4.34 -2.534v-6.946"/>'
        .. '<path d="M6 7.63c-1.391 -.236 -2.787 .395 -3.534 1.689a3.474 3.474 0 0 0 1.271 4.745l4.263 2.514l6 -3.348"/>'
        .. '<path d="M12.783 4.616a3.501 3.501 0 0 0 -6.783 1.217v5.067l6 3.45"/>'
        .. '<path d="M18.786 8.986a3.501 3.501 0 0 0 -4.446 -5.266l-4.34 2.534v6.946"/>'
        .. '<path d="M18 16.302c1.391 .236 2.787 -.395 3.534 -1.689a3.474 3.474 0 0 0 -1.271 -4.745l-4.263 -2.514l-6 3.348"/>'
        .. '</g>',
      logoColor
    )
  else
    -- Google Gemini 4-point sparkle star centered cleanly inside the ring
    innerLogo = string.format(
      '<path d="M12 6.1 C12.45 9.65 14.35 11.55 17.9 12 C14.35 12.45 12.45 14.35 12 17.9 C11.55 14.35 9.65 12.45 6.1 12 C9.65 11.55 11.55 9.65 12 6.1 Z" fill="%s"/>',
      logoColor
    )
  end

  return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24">'
    .. string.format('<circle cx="12" cy="12" r="%.1f" fill="none" stroke="%s" stroke-width="2.3"/>', RING_RADIUS, trackColor)
    .. progressEl
    .. innerLogo
    .. '</svg>\n'
end

local function ensureRingSvg(kind: string, pct: number?, defaultColor: string, darkMode: boolean): (string, string)
  local configured = pct ~= nil
  local clamped = configured and math.floor(math.max(0, math.min(100, pct :: number)) + 0.5) or 0
  local ringColor = configured and limitAccentColor(clamped, defaultColor) or (darkMode and "#5A5A66" or "#9A9AA6")
  local colorTag = string.lower(string.gsub(ringColor, "^#", ""))
  local themeTag = darkMode and "d" or "l"
  local stateTag = configured and tostring(clamped) or "na"
  local path = string.format("%s/%s-%s-%s-%s.svg", RING_DIR, kind, stateTag, colorTag, themeTag)

  if lastRingPaths[kind] == path and noctalia.fileExists(path) then
    return path, ringColor
  end

  if not ringDirReady then
    local okDir = noctalia.mkdirAll(RING_DIR)
    ringDirReady = okDir == true
  end

  local svg = buildRingSvg(kind, clamped, ringColor, darkMode, configured)
  local okWrite = noctalia.writeFile(path, svg)
  if not okWrite then
    local fallback = darkMode and "icons/subtrack.svg" or "icons/subtrack-light.svg"
    return fallback, ringColor
  end

  local prev = lastRingPaths[kind]
  if prev and prev ~= path and noctalia.removeFile then
    pcall(noctalia.removeFile, prev)
  end
  lastRingPaths[kind] = path
  return path, ringColor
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
  local geminiLowest: number? = nil
  local overallLowest: number? = nil
  local groupParts: { string } = {}
  if groups then
    for _, g in ipairs(groups) do
      if type(g) == "table" then
        local rawName = safeStr(g.name, "Plan")
        local lower = string.lower(rawName)
        local isGemini = string.find(lower, "gemini", 1, true) ~= nil
        local gShort = isGemini and "Gemini"
          or (string.find(lower, "claude", 1, true) and "3P" or rawName)
        local wins = safeTable(g.windows)
        local wParts: { string } = {}
        if wins then
          for _, w in ipairs(wins) do
            if type(w) == "table" then
              local rem = math.max(0, math.min(100, safeNum(w.remaining_pct, 100 - safeNum(w.used_pct, 0))))
              if overallLowest == nil or rem < overallLowest then
                overallLowest = rem
              end
              if isGemini and (geminiLowest == nil or rem < geminiLowest) then
                geminiLowest = rem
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
  return geminiLowest ~= nil and geminiLowest or overallLowest, table.concat(groupParts, " · "), warn
end

local function loadState()
  loadBarConfig()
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

local function claimAlertBanner(data: any): (boolean, string)
  if not barConfig.show_claim_alerts then
    return false, ""
  end
  local alerts = safeTable(data and data.alerts)
  if not alerts or #alerts == 0 then
    return false, ""
  end
  local pools = safeTable(data and data.pools)
  local oai = safeTable(pools and pools.openai_api)
  local first = safeTable(alerts[1])
  if not first then
    return false, ""
  end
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
  return true, safeStr(first.title, "Action required")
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

local function buildRingItem(kind: string, pct: number?, defaultColor: string, darkMode: boolean, showPct: boolean, sizePx: number, stale: boolean)
  local ringPath, accentColor = ensureRingSvg(kind, pct, defaultColor, darkMode)
  local img = ui.image({
    key = kind .. "-ring",
    path = ringPath,
    width = sizePx,
    height = sizePx,
    fit = "contain",
    opacity = stale and 0.65 or 1.0,
  })
  if not showPct then
    return img
  end
  local txt = pct ~= nil and string.format("%d%%", math.floor((pct :: number) + 0.5)) or "—"
  return ui.row({ key = kind .. "-wrap", gap = 4, align = "center" }, {
    img,
    ui.label({
      text = txt,
      fontSize = 11,
      fontWeight = "semibold",
      color = pct ~= nil and accentColor or TEXT_MUTED,
    }),
  })
end

local function render()
  local vertical = barWidget.isVertical()
  local iconOnly = noctalia.getConfig("icon_only") == true
  local darkMode = noctalia.isDarkMode()

  if type(currentState) ~= "table" or type(currentState.pools) ~= "table" then
    barWidget.setTooltip("AI SubTrack · state unavailable (" .. safeStr(lastError, "run subtrack sync") .. ")")
    local missingIcon = ui.image({
      path = iconPathForState(false, true),
      width = 18,
      height = 18,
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
      radius = 12,
      paddingH = 8,
      gap = 5,
      align = "center",
    }, {
      missingIcon,
      ui.label({ text = "SubTrack", fontSize = 11, color = TEXT_MUTED }),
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
  local geminiLowest, googleTip, googleWarn = summarizeGoogleAIPlan(safeTable(usageLimits.google_ai_plan))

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
  local claimActive, claimText = claimAlertBanner(currentState)

  local syncLabel = "Synced " .. formatAgeShort(age)
  if stale then
    syncLabel = syncLabel .. " (stale)"
  end

  -- Complete tooltip regardless of how minimal the bar pill is configured
  local tooltipRows: { any } = {}
  if codexTip ~= "" then
    table.insert(tooltipRows, { key = "Codex Limits", value = codexTip })
  end
  if googleTip ~= "" then
    table.insert(tooltipRows, { key = "Google AI Plan", value = googleTip })
  end
  local oaiTip = string.format("$%.2f left · %dd (%s)", oaiRem, oaiDays, safeStr(oai.status, "OK"))
  if oaiPrepaid > 0 then
    oaiTip = oaiTip .. string.format(" +$%.2f prepaid", oaiPrepaid)
  end
  table.insert(tooltipRows, { key = "OpenAI API", value = oaiTip })
  table.insert(tooltipRows, { key = "GCP Ultra", value = string.format("$%.2f / $%.2f", gcpRem, safeNum(gcp.total, 40)) })
  table.insert(tooltipRows, {
    key = "Colab CCUs",
    value = colabBank > 0
      and string.format("%d CCU (+%d bank)", math.floor(colabRem), math.floor(colabBank))
      or string.format("%d CCU", math.floor(colabRem)),
  })
  if aiTotal > 0 then
    local aiTip = aiTopUp > 0
      and string.format("%d / %d (+%d top-up)", math.floor(aiRem), math.floor(aiTotal), math.floor(aiTopUp))
      or string.format("%d / %d", math.floor(aiRem), math.floor(aiTotal))
    table.insert(tooltipRows, { key = "AI Credits", value = aiTip })
  end
  table.insert(tooltipRows, { key = "Status", value = syncLabel })
  barWidget.setTooltip(tooltipRows)

  local anyWarn = claimActive or codexWarn or googleWarn
  local barIcon = ui.image({
    path = iconPathForState(anyWarn, stale),
    width = 16,
    height = 16,
    fit = "contain",
    opacity = stale and 0.65 or 1.0,
  })

  if iconOnly then
    barWidget.render(ui.row({ align = "center", paddingH = 2 }, { barIcon }))
    return
  end

  if claimActive and not vertical then
    barWidget.render(ui.row({
      fill = AMBER_BG,
      border = AMBER,
      borderWidth = 1,
      radius = 12,
      paddingH = 8,
      gap = 5,
      align = "center",
    }, {
      barIcon,
      ui.label({
        text = claimText,
        fontSize = 11,
        fontWeight = "semibold",
        color = AMBER,
      }),
    }))
    return
  end

  -- Vertical bar: stack circular rings cleanly (or fallback icon)
  if vertical then
    local vChildren: { any } = {}
    if barConfig.show_codex then
      table.insert(vChildren, buildRingItem("codex", codexLowest, EMERALD, darkMode, false, 20, stale))
    end
    if barConfig.show_gemini then
      table.insert(vChildren, buildRingItem("gemini", geminiLowest, GEMINI_BLUE, darkMode, false, 20, stale))
    end
    if #vChildren == 0 then
      table.insert(vChildren, barIcon)
    end
    barWidget.render(ui.column({
      fill = claimActive and AMBER_BG or SURFACE,
      border = claimActive and AMBER or BORDER,
      borderWidth = 1,
      radius = 12,
      paddingH = 4,
      paddingV = 5,
      gap = 5,
      align = "center",
    }, vChildren))
    return
  end

  -- Horizontal bar: sleek circular rings + only the credit chips the user opted into
  local ringItems: { any } = {}
  local ringSize = barConfig.show_ring_percent and 20 or 22

  if barConfig.show_codex then
    table.insert(ringItems, buildRingItem("codex", codexLowest, EMERALD, darkMode, barConfig.show_ring_percent, ringSize, stale))
  end
  if barConfig.show_gemini then
    table.insert(ringItems, buildRingItem("gemini", geminiLowest, GEMINI_BLUE, darkMode, barConfig.show_ring_percent, ringSize, stale))
  end

  local chipItems: { any } = {}
  if barConfig.show_openai_api then
    local oaiColor = safeStr(oai.status, "OK") == "UNDER_BURNING" and AMBER or EMERALD
    table.insert(chipItems, ui.label({
      text = string.format("OAI %s · %dd", formatDollarsShort(oaiRem), oaiDays),
      fontSize = 11,
      fontWeight = "semibold",
      color = oaiColor,
    }))
  end
  if barConfig.show_gcp then
    table.insert(chipItems, ui.label({
      text = string.format("GCP %s", formatDollarsShort(gcpRem)),
      fontSize = 11,
      fontWeight = "medium",
      color = BLUE,
    }))
  end
  if barConfig.show_colab then
    table.insert(chipItems, ui.label({
      text = formatCompactCount(colabRem + colabBank, " CCU"),
      fontSize = 11,
      fontWeight = "medium",
      color = TEXT_PRIMARY,
    }))
  end
  if barConfig.show_ai_credits and aiTotal > 0 then
    table.insert(chipItems, ui.label({
      text = formatCompactCount(aiRem + aiTopUp, " AI"),
      fontSize = 11,
      fontWeight = "medium",
      color = VIOLET,
    }))
  end

  -- If user turned off every item, fall back cleanly to the minimalist SubTrack icon
  if #ringItems == 0 and #chipItems == 0 then
    barWidget.render(ui.row({ align = "center", paddingH = 2 }, { barIcon }))
    return
  end

  local children: { any } = {}
  if #ringItems == 0 then
    table.insert(children, barIcon)
  else
    for _, r in ipairs(ringItems) do
      table.insert(children, r)
    end
  end

  if #chipItems > 0 then
    if #ringItems > 0 then
      table.insert(children, ui.box({ width = 1, height = 14, fill = BORDER }))
    end
    for i, c in ipairs(chipItems) do
      if i > 1 then
        table.insert(children, ui.label({ text = "·", fontSize = 11, color = TEXT_MUTED }))
      end
      table.insert(children, c)
    end
  end

  if stale then
    table.insert(children, ui.glyph({ name = "clock", size = 11, color = AMBER }))
  end

  local pureRings = (#ringItems > 0 and #chipItems == 0 and not barConfig.show_ring_percent and not stale)
  barWidget.render(ui.row({
    fill = SURFACE,
    border = BORDER,
    borderWidth = 1,
    radius = 12,
    paddingH = pureRings and 7 or 8,
    paddingV = 2,
    gap = pureRings and 7 or 6,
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
