--!nonstrict
-- AI SubTrack Popout Panel (Noctalia Shell Plugin API v3)
-- 350px declarative dark-surface panel displaying OpenAI Pro burn-pace + cycle usage,
-- Google AI Ultra stacked micro-bars (GCP Credits, Colab CCUs, AI Credits),
-- conditional claim drawer / FIFO status card, and quick Log / TUI / Refresh actions.

local STATE_PATH = "~/.local/state/subtrack/state.json"
local CONFIG_PATH = "~/.config/subtrack/config.toml"
local SYSTEM_CONFIG_PATH = "/etc/subtrack/config.toml"
local LOG_PANEL_ID = "local/noctalia-subtrack:log"
local SETTINGS_PANEL_ID = "local/noctalia-subtrack:settings"
local POLL_MS = 10000
local STALE_AFTER_SEC = 45 * 60

-- Noctalia flat dark-surface palette
local CARD_BG = "#1E1E24"
local BORDER = "#2E2E34"
local EMERALD = "#30D158"
local BLUE = "#0A84FF"
local VIOLET = "#BF5AF2"
local AMBER = "#FF9F0A"
local RED = "#FF453A"
local AMBER_BG = "#2B2214"
local RED_BG = "#2D1819"
local TEXT_PRIMARY = "#F2F2F7"
local TEXT_MUTED = "#9A9AA6"
local WHITE = "#FFFFFF"

local MONTHS = {
  "Jan", "Feb", "Mar", "Apr", "May", "Jun",
  "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
}

local currentState: any = nil
local lastError: string? = nil
local isSyncing: boolean = false
local isSyncingFlow: boolean = false
local isClaiming: boolean = false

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

local function clamp(v: number, lo: number, hi: number): number
  if v < lo then
    return lo
  end
  if v > hi then
    return hi
  end
  return v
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

local function formatMonthYear(ts: any): string
  if type(ts) ~= "string" then
    return "—"
  end
  local y, m = string.match(ts, "^(%d%d%d%d)%-(%d%d)")
  if not y or not m then
    return "—"
  end
  local moIdx = tonumber(m) or 0
  local mon = MONTHS[moIdx] or m
  return mon .. " " .. y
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

local function formatSyncedBadge(secs: number?): (string, boolean)
  if not secs then
    return "Not synced", true
  end
  local stale = secs > STALE_AFTER_SEC
  if secs < 60 then
    return "Synced just now", false
  end
  if secs < 3600 then
    return string.format("Synced %dm ago", math.floor(secs / 60)), stale
  end
  if secs < 86400 then
    return string.format("Synced %dh ago", math.floor(secs / 3600)), true
  end
  return string.format("Synced %dd ago", math.floor(secs / 86400)), true
end

local function formatCommaInt(n: number): string
  local rounded = math.floor(math.max(0, n) + 0.5)
  local s = tostring(rounded)
  local out = s
  while true do
    local nextStr, k = string.gsub(out, "^(%d+)(%d%d%d)", "%1,%2")
    out = nextStr
    if k == 0 then
      break
    end
  end
  return out
end

local function formatCompactNum(n: number): string
  if n >= 1000000 then
    return string.format("%.1fM", n / 1000000)
  end
  if n >= 1000 then
    return string.format("%.1fk", n / 1000)
  end
  return tostring(math.floor(n + 0.5))
end

local function formatCountdown(ts: any): string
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

local function formatPlanType(plan: any): string
  local p = string.lower(safeStr(plan, ""))
  if p == "prolite" or p == "pro_lite" or p == "pro-lite" then
    return "PRO LITE"
  elseif p == "pro" then
    return "PRO"
  elseif p == "plus" then
    return "PLUS"
  elseif p == "team" then
    return "TEAM"
  elseif p == "enterprise" then
    return "ENT"
  elseif p ~= "" then
    return string.upper(p)
  end
  return ""
end

local function compactGroupName(name: string): string
  local lower = string.lower(name)
  if string.find(lower, "gemini", 1, true) then
    return "Gemini"
  end
  if string.find(lower, "claude", 1, true) then
    return "Claude & GPT"
  end
  return name
end

local function limitAccentColor(remPct: number, status: string, defaultColor: string): string
  if status == "LIMIT_REACHED" or remPct <= 10 then
    return RED
  end
  if status == "HIGH_USAGE" or remPct <= 25 then
    return AMBER
  end
  return defaultColor
end

local function readTerminalCmd(): string?
  local content = noctalia.readFile(CONFIG_PATH)
  if type(content) ~= "string" or content == "" then
    content = noctalia.readFile(SYSTEM_CONFIG_PATH)
  end
  if type(content) ~= "string" then
    return nil
  end
  for line in string.gmatch(content, "[^\r\n]+") do
    local trimmed = string.match(line, "^%s*(.-)%s*$") or ""
    if string.sub(trimmed, 1, 1) ~= "#" then
      local val = string.match(trimmed, '^terminal_cmd%s*=%s*"([^"]+)"')
      if not val then
        val = string.match(trimmed, "^terminal_cmd%s*=%s*'([^']+)'")
      end
      if val and val ~= "" then
        return val
      end
    end
  end
  return nil
end

local function bumpSharedRevision()
  local rev = safeNum(noctalia.state.get("subtrack.rev"), 0)
  noctalia.state.set("subtrack.rev", rev + 1)
end

local function loadState()
  local content, readErr = noctalia.readFile(STATE_PATH)
  if type(content) ~= "string" or content == "" then
    currentState = nil
    lastError = readErr or "state.json not found"
    return
  end

  local decoded, decErr = noctalia.json.decode(content)
  if type(decoded) ~= "table" then
    currentState = nil
    lastError = decErr or "invalid JSON in state.json"
    return
  end

  currentState = decoded
  lastError = nil
end

-- Renders a 6px remaining-credits bar with a crisp 2px vertical white Pace Target
-- tick at ideal remaining (1 - elapsed/cycle). Excess unburned balance past the
-- pace tick highlights in warm amber when status is UNDER_BURNING.
local function buildPaceProgressBar(remRatio: number, idealRemRatio: number, underBurning: boolean)
  local rem = clamp(remRatio, 0, 1)
  local target = clamp(idealRemRatio, 0, 1)
  local segments: { any } = {}

  local function pushSeg(weight: number, fill: string, leftCap: boolean, rightCap: boolean)
    if weight <= 0.002 then
      return
    end
    local r = (leftCap and rightCap) and 3 or 0
    table.insert(segments, ui.box({
      flexGrow = weight,
      height = 6,
      fill = fill,
      radius = r,
    }))
  end

  local tick = ui.box({
    width = 2,
    height = 10,
    fill = WHITE,
    radius = 1,
  })

  if rem <= target then
    pushSeg(rem, EMERALD, true, false)
    pushSeg(target - rem, BORDER, rem <= 0.002, false)
    table.insert(segments, tick)
    pushSeg(1 - target, BORDER, false, true)
  else
    local excessColor = underBurning and AMBER or EMERALD
    pushSeg(target, EMERALD, true, false)
    table.insert(segments, tick)
    pushSeg(rem - target, excessColor, false, rem >= 0.998)
    pushSeg(1 - rem, BORDER, false, true)
  end

  return ui.row({
    height = 10,
    align = "center",
  }, segments)
end

local function firstAlert(): any
  local alerts = safeTable(currentState and currentState.alerts)
  if alerts and #alerts > 0 then
    return safeTable(alerts[1])
  end
  return nil
end

local function renderHeader(syncText: string, stale: boolean)
  local badgeText = isSyncing and "Syncing…" or (isSyncingFlow and "Syncing Flow…" or (isClaiming and "Claiming…" or syncText))
  local badgeWarn = stale or isSyncing or isSyncingFlow or isClaiming
  local dotColor = badgeWarn and AMBER or EMERALD
  local headerIcon = badgeWarn and "icons/subtrack-warn.svg" or (noctalia.isDarkMode() and "icons/subtrack.svg" or "icons/subtrack-light.svg")
  return ui.row({ justify = "space_between", align = "center", gap = 6 }, {
    ui.row({ gap = 6, align = "center" }, {
      ui.image({
        path = headerIcon,
        width = 16,
        height = 16,
        fit = "contain",
      }),
      ui.label({
        text = "AI SUBTRACK",
        fontSize = 11,
        fontWeight = "bold",
        color = TEXT_MUTED,
      }),
    }),
    ui.row({ gap = 5, align = "center" }, {
      ui.row({
        fill = "#25252D",
        border = BORDER,
        borderWidth = 1,
        radius = 6,
        height = 26,
        paddingH = 7,
        gap = 5,
        align = "center",
      }, {
        ui.box({ width = 6, height = 6, radius = 3, fill = dotColor }),
        ui.label({ text = badgeText, fontSize = 10, color = badgeWarn and AMBER or TEXT_MUTED }),
      }),
      ui.button({
        glyph = "refresh",
        glyphSize = 13,
        variant = "outline",
        contentAlign = "center",
        width = 26,
        height = 26,
        enabled = not isSyncing,
        tooltip = "Run subtrack sync",
        onClick = "onRefreshClicked",
      }),
      ui.button({
        glyph = "settings",
        glyphSize = 13,
        variant = "outline",
        contentAlign = "center",
        width = 26,
        height = 26,
        tooltip = "Open SubTrack settings",
        onClick = "onOpenSettingsClicked",
      }),
    }),
  })
end

local function renderOpenAICard(oai: any, codex: any)
  local remaining = safeNum(oai.remaining, 0)
  local total = math.max(0.01, safeNum(oai.total, 100))
  local prepaid = safeNum(oai.prepaid_balance_usd, 0)
  local usedPct = clamp(safeNum(oai.used_pct, 0), 0, 100)
  local paceTarget = safeNum(oai.pace_target_usd, 0)
  local dailyTarget = safeNum(oai.daily_target_usd, 0)
  local daysLeft = math.max(0, math.floor(safeNum(oai.days_left, 0)))
  local status = safeStr(oai.status, "OK")
  local usage = safeTable(oai.usage)
  local reqs = safeNum(usage and usage.requests, 0)
  local inTok = safeNum(usage and usage.input_tokens, 0)
  local outTok = safeNum(usage and usage.output_tokens, 0)

  local warnBadge = (status == "UNDER_BURNING" or status == "CLAIM_PENDING" or daysLeft <= 7)
  local badgeColor = warnBadge and AMBER or TEXT_MUTED
  local badgeBg = warnBadge and AMBER_BG or "#25252D"
  local badgeBorder = warnBadge and AMBER or BORDER

  local leftText = prepaid > 0
    and string.format("$%.2f ($%.2f + $%.2f)", remaining + prepaid, remaining, prepaid)
    or string.format("$%.2f left", remaining)

  local isStandardTier = (math.abs(total - 100) < 0.01 or math.abs(total - 200) < 0.01 or math.abs(total - 500) < 0.01)
  local titleText = isStandardTier
    and string.format("OpenAI Pro ($%.0f/mo)", total)
    or string.format("OpenAI Pro ($%.0f grant)", total)

  local cardChildren: { any } = {
    ui.row({ justify = "space_between", align = "center", gap = 6 }, {
      ui.label({
        text = titleText,
        fontSize = 13,
        fontWeight = "semibold",
        color = TEXT_PRIMARY,
      }),
      ui.row({
        fill = badgeBg,
        border = badgeBorder,
        borderWidth = 1,
        radius = 6,
        paddingH = 6,
        paddingV = 2,
        align = "center",
      }, {
        ui.label({
          text = string.format("Resets %dd · HARD", daysLeft),
          fontSize = 10,
          fontWeight = "semibold",
          color = badgeColor,
        }),
      }),
    }),
    buildPaceProgressBar(clamp(remaining / total, 0, 1), clamp(1 - (paceTarget / total), 0, 1), status == "UNDER_BURNING"),
    ui.row({ justify = "space_between", align = "center" }, {
      ui.label({
        text = leftText,
        fontSize = 12,
        fontWeight = "semibold",
        color = TEXT_PRIMARY,
      }),
      ui.label({
        text = string.format("$%.2f/day target", dailyTarget),
        fontSize = 11,
        fontWeight = "medium",
        color = status == "UNDER_BURNING" and AMBER or TEXT_MUTED,
      }),
    }),
  }

  if reqs > 0 then
    table.insert(cardChildren, ui.label({
      text = string.format("Cycle API: %s reqs · %s in / %s out tok",
        formatCommaInt(reqs), formatCompactNum(inTok), formatCompactNum(outTok)),
      fontSize = 10,
      color = TEXT_MUTED,
    }))
  end

  -- Codex subscription usage limits (5h / Weekly windows from /backend-api/wham/usage)
  if codex and codex.configured == true then
    local windows = safeTable(codex.windows)
    local planTag = formatPlanType(codex.plan_type)
    local cxStatus = safeStr(codex.status, "OK")
    local cxErr = safeStr(codex.error, "")

    local cxTagText = cxStatus == "LIMIT_REACHED" and "LIMIT HIT" or (planTag ~= "" and planTag or "ACTIVE")
    local cxTagColor = cxStatus == "LIMIT_REACHED" and RED or (cxStatus == "HIGH_USAGE" and AMBER or TEXT_MUTED)
    local cxTagBg = cxStatus == "LIMIT_REACHED" and RED_BG or (cxStatus == "HIGH_USAGE" and AMBER_BG or "#25252D")
    local cxTagBorder = cxStatus == "LIMIT_REACHED" and RED or (cxStatus == "HIGH_USAGE" and AMBER or BORDER)

    table.insert(cardChildren, ui.separator({ color = BORDER, thickness = 1 }))
    table.insert(cardChildren, ui.row({ justify = "space_between", align = "center", gap = 6 }, {
      ui.label({ text = "Codex Usage Limits", fontSize = 11, fontWeight = "semibold", color = TEXT_PRIMARY }),
      ui.row({
        fill = cxTagBg,
        border = cxTagBorder,
        borderWidth = 1,
        radius = 5,
        paddingH = 5,
        paddingV = 1,
        align = "center",
      }, {
        ui.label({ text = cxTagText, fontSize = 9, fontWeight = "bold", color = cxTagColor }),
      }),
    }))

    if windows and #windows > 0 then
      for _, win in ipairs(windows) do
        if type(win) == "table" then
          local wLabel = safeStr(win.label, "Limit")
          local remPct = clamp(safeNum(win.remaining_pct, 100 - safeNum(win.used_pct, 0)), 0, 100)
          local wStatus = safeStr(win.status, "OK")
          local wColor = limitAccentColor(remPct, wStatus, EMERALD)
          local resetStr = formatCountdown(win.reset_at)
          local rightText = string.format("%d%% left", math.floor(remPct + 0.5))
          if resetStr ~= "" then
            rightText = rightText .. " · " .. resetStr
          end

          table.insert(cardChildren, ui.column({ gap = 3, align = "stretch" }, {
            ui.row({ justify = "space_between", align = "center" }, {
              ui.label({ text = wLabel .. " limit", fontSize = 11, color = TEXT_MUTED }),
              ui.label({ text = rightText, fontSize = 11, fontWeight = "medium", color = wColor }),
            }),
            ui.progress({
              progress = clamp(remPct / 100, 0, 1),
              fill = wColor,
              track = BORDER,
              height = 5,
              radius = 3,
            }),
          }))
        end
      end
    end

    if cxErr ~= "" then
      table.insert(cardChildren, ui.label({
        text = "Cached · " .. cxErr,
        fontSize = 9,
        color = AMBER,
        maxLines = 1,
      }))
    end
  elseif codex and safeStr(codex.error, "") ~= "" then
    table.insert(cardChildren, ui.separator({ color = BORDER, thickness = 1 }))
    table.insert(cardChildren, ui.label({
      text = "Codex Limits · " .. safeStr(codex.error, ""),
      fontSize = 10,
      color = AMBER,
      maxLines = 2,
    }))
  end

  return ui.column({
    fill = CARD_BG,
    border = BORDER,
    borderWidth = 1,
    radius = 8,
    padding = 11,
    gap = 7,
    align = "stretch",
  }, cardChildren)
end

local function renderGoogleUltraCard(gcp: any, colab: any, aiCreds: any, planLimits: any)
  local gcpRem = safeNum(gcp.remaining, 0)
  local gcpTotal = math.max(0.01, safeNum(gcp.total, 40))
  local gcpRemPct = clamp((gcpRem / gcpTotal) * 100, 0, 100)
  local gcpExp = formatMonthYear(gcp.next_expiry_at)
  local gcpBuckets = safeTable(gcp.buckets)
  local gcpBatchCount = gcpBuckets and #gcpBuckets or 0
  local gcpSub = gcpBatchCount > 1
    and string.format("%s next exp · %d FIFO batches", gcpExp, gcpBatchCount)
    or (gcpExp .. " expiration")

  local ccuRem = safeNum(colab.remaining, 0)
  local ccuTotal = math.max(1, safeNum(colab.total, 2000))
  local ccuBank = safeNum(colab.banked_extra, 0)
  local ccuDaily = math.floor(safeNum(colab.daily_target_ccu, 0))
  local ccuActiveRate = safeNum(colab.active_rate_per_hr, 0)
  local ccuActiveVms = math.floor(safeNum(colab.active_vms, 0))
  local ccuRatio = clamp(ccuRem / ccuTotal, 0, 1)
  local ccuExp = formatMonthYear(colab.next_expiry_at)

  local ccuSub = ccuBank > 0
    and string.format("(+%s banked) · %s exp", formatCommaInt(ccuBank), ccuExp)
    or string.format("%s expiration · %d CCU/day", ccuExp, ccuDaily)
  if ccuActiveVms > 0 or ccuActiveRate > 0 then
    ccuSub = ccuSub .. string.format(" · LIVE %d VM (%.1f/hr)", ccuActiveVms, ccuActiveRate)
  end

  local aiTotal = safeNum(aiCreds and aiCreds.total, 0)
  local ultraTitle = (aiTotal >= 25000 or gcpTotal >= 100)
    and "Google AI Ultra ($199.99/mo)"
    or "Google AI Ultra ($99.99/mo)"

  local cardChildren: { any } = {
    ui.label({
      text = ultraTitle,
      fontSize = 13,
      fontWeight = "semibold",
      color = TEXT_PRIMARY,
    }),

    -- Micro-bar 1: GCP Credits
    ui.column({ gap = 3, align = "stretch" }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "GCP Credits", fontSize = 12, fontWeight = "medium", color = TEXT_PRIMARY }),
        ui.label({
          text = string.format("$%.2f / $%.2f (%.0f%%)", gcpRem, gcpTotal, gcpRemPct),
          fontSize = 11,
          fontWeight = "medium",
          color = BLUE,
        }),
      }),
      ui.progress({
        progress = clamp(gcpRem / gcpTotal, 0, 1),
        fill = BLUE,
        track = BORDER,
        height = 6,
        radius = 3,
      }),
      ui.label({
        text = gcpSub,
        fontSize = 10,
        color = TEXT_MUTED,
      }),
    }),

    ui.separator({ color = BORDER, thickness = 1 }),

    -- Micro-bar 2: Colab CCUs
    ui.column({ gap = 3, align = "stretch" }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "Colab CCUs", fontSize = 12, fontWeight = "medium", color = TEXT_PRIMARY }),
        ui.label({
          text = string.format("%s / %s CCU", formatCommaInt(ccuRem), formatCommaInt(ccuTotal)),
          fontSize = 11,
          fontWeight = "medium",
          color = EMERALD,
        }),
      }),
      ui.progress({
        progress = ccuRatio,
        fill = EMERALD,
        track = BORDER,
        height = 6,
        radius = 3,
      }),
      ui.label({
        text = ccuSub,
        fontSize = 10,
        color = TEXT_MUTED,
      }),
    }),
  }

  -- Micro-bar 3: Google AI Credits (Flow / Whisk / Veo)
  if aiTotal > 0 then
    local aiRem = safeNum(aiCreds.remaining, 0)
    local aiTopUp = safeNum(aiCreds.topup_credits, 0)
    local aiDays = math.max(0, math.floor(safeNum(aiCreds.days_left, 0)))
    local aiDaily = math.floor(safeNum(aiCreds.daily_target_credits, 0))
    local aiSub = aiTopUp > 0
      and string.format("Resets %dd · HARD (+%s top-up)", aiDays, formatCommaInt(aiTopUp))
      or string.format("Resets %dd · HARD · %s/day", aiDays, formatCommaInt(aiDaily))

    table.insert(cardChildren, ui.separator({ color = BORDER, thickness = 1 }))
    table.insert(cardChildren, ui.column({ gap = 3, align = "stretch" }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "AI Credits (Flow/Veo)", fontSize = 12, fontWeight = "medium", color = TEXT_PRIMARY }),
        ui.label({
          text = string.format("%s / %s", formatCommaInt(aiRem), formatCommaInt(aiTotal)),
          fontSize = 11,
          fontWeight = "medium",
          color = VIOLET,
        }),
      }),
      ui.progress({
        progress = clamp(aiRem / aiTotal, 0, 1),
        fill = VIOLET,
        track = BORDER,
        height = 6,
        radius = 3,
      }),
      ui.row({ justify = "space_between", align = "center", gap = 4 }, {
        ui.label({
          text = aiSub,
          fontSize = 10,
          color = TEXT_MUTED,
          flexGrow = 1,
          maxLines = 1,
        }),
        ui.button({
          text = isSyncingFlow and "Sync…" or "Sync",
          glyph = "refresh",
          glyphSize = 10,
          fontSize = 10,
          height = 20,
          variant = "ghost",
          contentAlign = "center",
          enabled = not isSyncingFlow,
          tooltip = "Open Google Flow in $BROWSER and capture live AI Credits via local bridge",
          onClick = "onSyncFlowClicked",
        }),
      }),
    }))
  end

  -- Micro-bar 4: Google AI Plan Usage Limits (Gemini / Claude & GPT 5h & Weekly windows)
  if planLimits and planLimits.configured == true then
    local groups = safeTable(planLimits.groups)
    if groups and #groups > 0 then
      local gpStatus = safeStr(planLimits.status, "OK")
      local gpTagText = gpStatus == "LIMIT_REACHED" and "LIMIT HIT" or (gpStatus == "HIGH_USAGE" and "HIGH USE" or "ULTRA")
      local gpTagColor = gpStatus == "LIMIT_REACHED" and RED or (gpStatus == "HIGH_USAGE" and AMBER or TEXT_MUTED)
      local gpTagBg = gpStatus == "LIMIT_REACHED" and RED_BG or (gpStatus == "HIGH_USAGE" and AMBER_BG or "#25252D")
      local gpTagBorder = gpStatus == "LIMIT_REACHED" and RED or (gpStatus == "HIGH_USAGE" and AMBER or BORDER)

      table.insert(cardChildren, ui.separator({ color = BORDER, thickness = 1 }))
      table.insert(cardChildren, ui.row({ justify = "space_between", align = "center", gap = 6 }, {
        ui.label({ text = "AI Plan Usage Limits", fontSize = 11, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.row({
          fill = gpTagBg,
          border = gpTagBorder,
          borderWidth = 1,
          radius = 5,
          paddingH = 5,
          paddingV = 1,
          align = "center",
        }, {
          ui.label({ text = gpTagText, fontSize = 9, fontWeight = "bold", color = gpTagColor }),
        }),
      }))

      for _, grp in ipairs(groups) do
        if type(grp) == "table" then
          local gName = compactGroupName(safeStr(grp.name, "Google AI"))
          local gWins = safeTable(grp.windows)
          if gWins and #gWins > 0 then
            local resetNotes: { string } = {}
            local miniCols: { any } = {}
            for _, w in ipairs(gWins) do
              if type(w) == "table" then
                local wLbl = safeStr(w.label, "Limit")
                local remPct = clamp(safeNum(w.remaining_pct, 100 - safeNum(w.used_pct, 0)), 0, 100)
                local wStatus = safeStr(w.status, "OK")
                local baseColor = string.find(string.lower(gName), "gemini", 1, true) and BLUE or VIOLET
                local wColor = limitAccentColor(remPct, wStatus, baseColor)
                local cd = formatCountdown(w.reset_at)
                if cd ~= "" then
                  local shortKey = wLbl == "Weekly" and "7d" or wLbl
                  table.insert(resetNotes, shortKey .. ": " .. cd)
                end
                table.insert(miniCols, ui.column({ gap = 3, flexGrow = 1, align = "stretch" }, {
                  ui.row({ justify = "space_between", align = "center" }, {
                    ui.label({ text = wLbl, fontSize = 10, color = TEXT_MUTED }),
                    ui.label({ text = string.format("%d%%", math.floor(remPct + 0.5)), fontSize = 10, fontWeight = "semibold", color = wColor }),
                  }),
                  ui.progress({
                    progress = clamp(remPct / 100, 0, 1),
                    fill = wColor,
                    track = BORDER,
                    height = 5,
                    radius = 3,
                  }),
                }))
              end
            end

            local rightNote = #resetNotes > 0 and table.concat(resetNotes, " · ") or "Full quota"
            table.insert(cardChildren, ui.column({ gap = 4, align = "stretch" }, {
              ui.row({ justify = "space_between", align = "center", gap = 6 }, {
                ui.label({ text = gName, fontSize = 11, fontWeight = "medium", color = TEXT_PRIMARY }),
                ui.label({ text = rightNote, fontSize = 9, color = TEXT_MUTED, maxLines = 1 }),
              }),
              ui.row({ gap = 8, align = "center" }, miniCols),
            }))
          end
        end
      end

      local gpErr = safeStr(planLimits.error, "")
      if gpErr ~= "" then
        table.insert(cardChildren, ui.label({
          text = "Cached · " .. gpErr,
          fontSize = 9,
          color = AMBER,
          maxLines = 1,
        }))
      end
    end
  elseif planLimits and safeStr(planLimits.error, "") ~= "" then
    table.insert(cardChildren, ui.separator({ color = BORDER, thickness = 1 }))
    table.insert(cardChildren, ui.label({
      text = "AI Plan Limits · " .. safeStr(planLimits.error, ""),
      fontSize = 10,
      color = AMBER,
      maxLines = 2,
    }))
  end

  return ui.column({
    fill = CARD_BG,
    border = BORDER,
    borderWidth = 1,
    radius = 8,
    padding = 11,
    gap = 7,
    align = "stretch",
  }, cardChildren)
end

local function renderClaimDrawer(alert: any)
  local title = safeStr(alert.title, "Manual Claim Pending · $100 OpenAI API Grant")
  local id = safeStr(alert.id, "oai_claim")
  local claimLabel = id == "gcp_claim" and "Mark GCP Claimed" or "Mark OpenAI Claimed"

  return ui.column({
    fill = AMBER_BG,
    border = AMBER,
    borderWidth = 1,
    radius = 8,
    padding = 10,
    gap = 7,
    align = "stretch",
  }, {
    ui.row({ gap = 6, align = "center" }, {
      ui.glyph({ name = "alert-triangle", size = 14, color = AMBER }),
      ui.label({
        text = title,
        fontSize = 11,
        fontWeight = "semibold",
        color = AMBER,
        maxLines = 2,
        flexGrow = 1,
      }),
    }),
    ui.row({ gap = 6, align = "center" }, {
      ui.button({
        text = isClaiming and "Claiming…" or claimLabel,
        glyph = "check",
        glyphSize = 12,
        variant = "primary",
        contentAlign = "center",
        height = 28,
        fontSize = 11,
        enabled = not isClaiming,
        flexGrow = 1,
        onClick = "onClaimClicked",
      }),
      ui.button({
        text = "Billing",
        glyph = "external-link",
        glyphSize = 12,
        variant = "outline",
        contentAlign = "center",
        height = 28,
        fontSize = 11,
        onClick = "onOpenBillingClicked",
      }),
    }),
  })
end

local function renderStatusCard(oai: any, colab: any)
  local oaiStatus = safeStr(oai.status, "OK")
  local oaiRem = safeNum(oai.remaining, 0)
  local oaiDays = math.max(0, math.floor(safeNum(oai.days_left, 0)))

  local headlineIcon = "check"
  local headlineColor = EMERALD
  local headlineText = "All subscription grants active"
  if oaiStatus == "UNDER_BURNING" then
    headlineIcon = "alert-triangle"
    headlineColor = AMBER
    headlineText = string.format("Under-burning · $%.2f left (%dd)", oaiRem, oaiDays)
  end

  local fifoText = ""
  local buckets = safeTable(colab.buckets)
  if buckets and #buckets > 0 then
    local parts: { string } = {}
    for _, b in ipairs(buckets) do
      if type(b) == "table" then
        local rem = safeNum(b.remaining, 0)
        local exp = formatMonthYear(b.expires_at)
        table.insert(parts, string.format("%s CCU (%s)", formatCommaInt(rem), exp))
      end
    end
    fifoText = "Colab FIFO: " .. table.concat(parts, " → ")
  else
    fifoText = string.format("Colab FIFO: %s CCU (%s)", formatCommaInt(safeNum(colab.remaining, 0)), formatMonthYear(colab.next_expiry_at))
  end

  return ui.column({
    fill = CARD_BG,
    border = BORDER,
    borderWidth = 1,
    radius = 8,
    padding = 9,
    gap = 3,
    align = "stretch",
  }, {
    ui.row({ gap = 6, align = "center" }, {
      ui.glyph({ name = headlineIcon, size = 13, color = headlineColor }),
      ui.label({
        text = headlineText,
        fontSize = 11,
        fontWeight = "semibold",
        color = headlineColor,
      }),
    }),
    ui.label({
      text = fifoText,
      fontSize = 10,
      color = TEXT_MUTED,
      maxLines = 2,
    }),
  })
end

local function renderFooter()
  return ui.row({ gap = 6, justify = "space_between", align = "center" }, {
    ui.button({
      text = "Log / Bal",
      glyph = "plus",
      glyphSize = 13,
      fontSize = 11,
      height = 30,
      variant = "primary",
      contentAlign = "center",
      flexGrow = 1,
      tooltip = "Log usage or set accumulated credit balances",
      onClick = "onOpenLogClicked",
    }),
    ui.button({
      text = "TUI",
      glyph = "terminal-2",
      glyphSize = 13,
      fontSize = 11,
      height = 30,
      variant = "secondary",
      contentAlign = "center",
      flexGrow = 1,
      tooltip = "Open watch TUI in terminal",
      onClick = "onOpenTuiClicked",
    }),
    ui.button({
      text = isSyncing and "Sync…" or "Sync",
      glyph = "refresh",
      glyphSize = 13,
      fontSize = 11,
      height = 30,
      variant = "outline",
      contentAlign = "center",
      enabled = not isSyncing,
      flexGrow = 1,
      tooltip = "Run subtrack sync",
      onClick = "onRefreshClicked",
    }),
  })
end

local function render()
  local rootChildren: { any } = {}

  if type(currentState) ~= "table" or type(currentState.pools) ~= "table" then
    table.insert(rootChildren, renderHeader("No state", true))
    table.insert(rootChildren, ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 14,
      gap = 6,
      align = "stretch",
    }, {
      ui.label({
        text = "No subscription state found",
        fontSize = 13,
        fontWeight = "semibold",
        color = TEXT_PRIMARY,
      }),
      ui.label({
        text = safeStr(lastError, "~/.local/state/subtrack/state.json not initialized yet."),
        fontSize = 11,
        color = TEXT_MUTED,
        maxLines = 3,
      }),
    }))
    table.insert(rootChildren, ui.spacer({ flexGrow = 1 }))
    table.insert(rootChildren, renderFooter())
    panel.render(ui.column({
      flexGrow = 1,
      gap = 8,
      align = "stretch",
    }, rootChildren))
    return
  end

  local syncText, stale = formatSyncedBadge(ageSeconds(currentState.updated_at))
  local pools = currentState.pools
  local oai = safeTable(pools.openai_api) or {}
  local gcp = safeTable(pools.gcp_credits) or {}
  local colab = safeTable(pools.colab_ccu) or {}
  local aiCreds = safeTable(pools.google_ai_credits)
  local usageLimits = safeTable(currentState.usage_limits) or {}
  local codexLimits = safeTable(usageLimits.codex)
  local planLimits = safeTable(usageLimits.google_ai_plan)

  local middleCards: { any } = {
    renderOpenAICard(oai, codexLimits),
    renderGoogleUltraCard(gcp, colab, aiCreds, planLimits),
  }

  local alert = firstAlert()
  if alert then
    table.insert(middleCards, renderClaimDrawer(alert))
  else
    table.insert(middleCards, renderStatusCard(oai, colab))
  end

  table.insert(rootChildren, renderHeader(syncText, stale))
  table.insert(rootChildren, ui.scroll({
    flexGrow = 1,
    gap = 8,
    align = "stretch",
  }, middleCards))
  table.insert(rootChildren, renderFooter())

  panel.render(ui.column({
    flexGrow = 1,
    gap = 8,
    align = "stretch",
  }, rootChildren))
end

-- ── Named global UI handlers (compatible with plugin_api = 3) ───────────────

function onRefreshClicked()
  if isSyncing then
    return
  end
  isSyncing = true
  render()
  local ok = noctalia.runAsync("subtrack sync", function(res)
    isSyncing = false
    if not res or res.exitCode ~= 0 then
      noctalia.notifyError("AI SubTrack", "Sync failed — check subtrack config/logs.")
    end
    loadState()
    bumpSharedRevision()
    render()
  end, 30000)
  if not ok then
    isSyncing = false
    noctalia.notifyError("AI SubTrack", "Could not start subtrack sync.")
    render()
  end
end

function onSyncFlowClicked()
  if isSyncingFlow then
    return
  end
  isSyncingFlow = true
  render()
  local ok = noctalia.runAsync("subtrack sync-flow --timeout 35", function(res)
    isSyncingFlow = false
    loadState()
    bumpSharedRevision()
    if res and res.exitCode == 0 then
      noctalia.notify("AI SubTrack", "Synced Flow AI Credits via browser bridge.")
    else
      local detail = safeStr(res and (res.stderr ~= "" and res.stderr or res.stdout), "")
      noctalia.notifyError("AI SubTrack", detail ~= "" and detail or "Flow sync timed out — install the browser bridge in Settings.")
    end
    render()
  end, 40000)
  if not ok then
    isSyncingFlow = false
    noctalia.notifyError("AI SubTrack", "Could not start subtrack sync-flow.")
    render()
  end
end

function onClaimClicked()
  if isClaiming then
    return
  end
  local alert = firstAlert()
  local poolArg = "openai_api"
  if alert and safeStr(alert.id, "") == "gcp_claim" then
    poolArg = "gcp_credits"
  end
  isClaiming = true
  render()
  local ok = noctalia.runAsync("subtrack claim " .. poolArg, function(res)
    isClaiming = false
    if res and res.exitCode == 0 then
      noctalia.notify("AI SubTrack", "Marked " .. poolArg .. " as claimed.")
    else
      noctalia.notifyError("AI SubTrack", "Failed to mark " .. poolArg .. " claimed.")
    end
    loadState()
    bumpSharedRevision()
    render()
  end, 15000)
  if not ok then
    isClaiming = false
    noctalia.notifyError("AI SubTrack", "Could not start subtrack claim.")
    render()
  end
end

function onOpenBillingClicked()
  local alert = firstAlert()
  local url = safeStr(alert and alert.action_url, "https://platform.openai.com/settings/organization/billing/overview")
  if not string.match(url, "^https?://[%w%-%._~:/%?#%[%]@!$&'%(%)%*%+,;=%%]+$") then
    noctalia.notify("AI SubTrack", "Refused invalid billing URL.")
    return
  end
  local quoted = "'" .. string.gsub(url, "'", "'\\''") .. "'"
  noctalia.runAsync("xdg-open " .. quoted)
end

function onOpenTuiClicked()
  local customCmd = readTerminalCmd()
  if customCmd and customCmd ~= "" then
    noctalia.runAsync(customCmd)
  else
    noctalia.runInTerminal("subtrack -w")
  end
  panel.close()
end

function onOpenLogClicked()
  panel.close()
  noctalia.togglePanel(LOG_PANEL_ID)
end

function onOpenSettingsClicked()
  panel.close()
  noctalia.togglePanel(SETTINGS_PANEL_ID)
end

-- ── Panel lifecycle & shared state synchronization ──────────────────────────

noctalia.state.watch("subtrack.rev", function(_rev)
  loadState()
  render()
end)

function onOpen(_context)
  noctalia.setUpdateInterval(POLL_MS)
  isSyncing = false
  isSyncingFlow = false
  isClaiming = false
  loadState()
  render()
end

function update()
  loadState()
  render()
end
