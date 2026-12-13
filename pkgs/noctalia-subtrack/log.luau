--!nonstrict
-- AI SubTrack Log Usage & Set Accumulated Balances Window (Noctalia Shell Plugin API v3)
-- Centered floating panel with two tabs:
--   1. Log Usage: Colab GPU hours, Google AI Credits (Flow/Veo), GCP manual USD spend
--   2. Set Balances: Seed real accumulated GCP credits, Colab banked CCUs, AI Credits (+top-up),
--      and OpenAI grant/prepaid balance without touching the terminal.

local STATE_PATH = "~/.local/state/subtrack/state.json"

local OPENAI_BILLING_URL = "https://platform.openai.com/settings/organization/billing/overview"
local GCP_BILLING_URL = "https://console.cloud.google.com/billing"
local COLAB_URL = "https://colab.research.google.com/"
local GOOGLE_AI_URL = "https://one.google.com/ai"

-- Noctalia flat dark-surface palette
local CARD_BG = "#1E1E24"
local BORDER = "#2E2E34"
local EMERALD = "#30D158"
local AMBER = "#FF9F0A"
local RED = "#FF453A"
local TEXT_PRIMARY = "#F2F2F7"
local TEXT_MUTED = "#9A9AA6"

local GPU_KEYS = { "t4", "l4", "g4", "a100" }
local GPU_LABELS = {
  "T4 · 1.9 CCU/hr",
  "L4 · 4.8 CCU/hr",
  "G4 · 6.5 CCU/hr",
  "A100 · 14.0 CCU/hr",
}

local activeTab = "log" -- "log" | "balances"
local formRev = 0
local busy = false
local feedbackText: string? = nil
local feedbackError = false

-- Tab 1: Log Usage inputs
local gpuIndex = 3 -- default A100
local colabHours = "1"
local aiCreditsSpent = ""
local gcpSpendUsd = ""

-- Tab 2: Set Accumulated Balances inputs (seeded from state.json on open)
local balGcpUsd = "40"
local balColabTotal = "2000"
local balAiMonthly = "25000"
local balAiTopUp = "0"
local balOaiRem = "100"
local balOaiPrepaid = "0"

local function trim(s: string): string
  return (string.match(s, "^%s*(.-)%s*$") or "")
end

local function safeNum(v: any, fallback: number): number
  if type(v) == "number" and v == v then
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

local function bumpSharedRevision()
  local rev = noctalia.state.get("subtrack.rev")
  local n = type(rev) == "number" and rev or 0
  noctalia.state.set("subtrack.rev", n + 1)
end

local function openExternalUrl(url: string)
  if not string.match(url, "^https?://[%w%-%._~:/%?#%[%]@!$&'%(%)%*%+,;=%%]+$") then
    return
  end
  local quoted = "'" .. string.gsub(url, "'", "'\\''") .. "'"
  noctalia.runAsync("xdg-open " .. quoted)
end

local function seedFromState()
  local raw = noctalia.readFile(STATE_PATH)
  if type(raw) ~= "string" or raw == "" then
    return
  end
  local decoded = noctalia.json.decode(raw)
  local pools = safeTable(type(decoded) == "table" and decoded.pools or nil)
  if not pools then
    return
  end

  local oai = safeTable(pools.openai_api)
  if oai then
    balOaiRem = string.format("%.2f", safeNum(oai.remaining, 100))
    balOaiPrepaid = string.format("%.2f", safeNum(oai.prepaid_balance_usd, 0))
  end

  local gcp = safeTable(pools.gcp_credits)
  if gcp then
    balGcpUsd = string.format("%.2f", safeNum(gcp.remaining, 40))
  end

  local colab = safeTable(pools.colab_ccu)
  if colab then
    local total = math.floor(safeNum(colab.remaining, 2000) + safeNum(colab.banked_extra, 0) + 0.5)
    balColabTotal = tostring(total)
  end

  local ai = safeTable(pools.google_ai_credits)
  if ai then
    balAiMonthly = tostring(math.floor(safeNum(ai.remaining, 25000) + 0.5))
    balAiTopUp = tostring(math.floor(safeNum(ai.topup_credits, 0) + 0.5))
  end
end

local render: () -> ()

local function runSubtrackCmd(cmd: string, successTitle: string)
  if busy then
    return
  end
  busy = true
  feedbackError = false
  feedbackText = "Updating…"
  render()

  local ok = noctalia.runAsync(cmd, function(res)
    busy = false
    if res and res.exitCode == 0 then
      feedbackError = false
      local out = trim(res.stdout or "")
      feedbackText = out ~= "" and out or successTitle
      seedFromState()
      formRev = formRev + 1
      bumpSharedRevision()
    else
      feedbackError = true
      local errMsg = trim(res and res.stderr or "")
      feedbackText = errMsg ~= "" and errMsg or "Command failed"
    end
    render()
  end, 15000)

  if not ok then
    busy = false
    feedbackError = true
    feedbackText = "Could not run subtrack command"
    render()
  end
end

local function buildLogTab(): { any }
  return {
    -- Card 1: Colab GPU Session
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.label({ text = "Google Colab GPU Session (FIFO)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
      ui.select({
        key = "log-gpu-" .. tostring(formRev),
        options = GPU_LABELS,
        selectedIndex = gpuIndex,
        controlSize = "sm",
        onChange = "onGpuChanged",
      }),
      ui.row({ gap = 8, align = "center" }, {
        ui.input({
          key = "log-hrs-" .. tostring(formRev),
          value = colabHours,
          placeholder = "Hours (e.g. 2.5)",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onColabHoursChanged",
          onSubmit = "onLogColabClicked",
        }),
        ui.button({
          text = "Log CCU",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onLogColabClicked",
        }),
      }),
    }),

    -- Card 2: Google AI Credits (Flow / Whisk / Veo)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.label({ text = "Google AI Credits (Flow / Whisk / Veo)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
      ui.row({ gap = 8, align = "center" }, {
        ui.input({
          key = "log-ai-" .. tostring(formRev),
          value = aiCreditsSpent,
          placeholder = "Credits spent (e.g. 500)",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onAiSpentChanged",
          onSubmit = "onLogAiCreditsClicked",
        }),
        ui.button({
          text = "Log AI",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onLogAiCreditsClicked",
        }),
      }),
    }),

    -- Card 3: GCP Spend (Manual Mode)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 12,
      gap = 8,
      align = "stretch",
    }, {
      ui.label({ text = "Google Cloud Credits (Manual USD)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
      ui.row({ gap = 8, align = "center" }, {
        ui.input({
          key = "log-gcp-" .. tostring(formRev),
          value = gcpSpendUsd,
          placeholder = "USD spent (e.g. 8.50)",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onGcpSpentChanged",
          onSubmit = "onLogGcpClicked",
        }),
        ui.button({
          text = "Log USD",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onLogGcpClicked",
        }),
      }),
    }),
  }
end

local function buildBalancesTab(): { any }
  return {
    -- Card 1: GCP Accumulated 12-month Balance
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 11,
      gap = 6,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "GCP Accumulated Credits (USD)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.button({
          text = "Check GCP",
          glyph = "external-link",
          glyphSize = 11,
          fontSize = 10,
          height = 22,
          variant = "ghost",
          contentAlign = "center",
          onClick = "onCheckGcpUrl",
        }),
      }),
      ui.row({ gap = 8, align = "center" }, {
        ui.input({
          key = "bal-gcp-" .. tostring(formRev),
          value = balGcpUsd,
          placeholder = "Total USD (e.g. 120.00)",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalGcpChanged",
          onSubmit = "onSetGcpBalClicked",
        }),
        ui.button({
          text = "Set",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onSetGcpBalClicked",
        }),
      }),
    }),

    -- Card 2: Colab Total CCUs (Current + Banked 90d)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 11,
      gap = 6,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "Colab Total CCUs (incl. banked)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.button({
          text = "Check Colab",
          glyph = "external-link",
          glyphSize = 11,
          fontSize = 10,
          height = 22,
          variant = "ghost",
          contentAlign = "center",
          onClick = "onCheckColabUrl",
        }),
      }),
      ui.row({ gap = 8, align = "center" }, {
        ui.input({
          key = "bal-colab-" .. tostring(formRev),
          value = balColabTotal,
          placeholder = "Total CCUs (e.g. 4840)",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalColabChanged",
          onSubmit = "onSetColabBalClicked",
        }),
        ui.button({
          text = "Set",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onSetColabBalClicked",
        }),
      }),
    }),

    -- Card 3: Google AI Credits (Monthly + Non-Expiring Top-Up)
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 11,
      gap = 6,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "Google AI Credits (Monthly + Top-Up)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.button({
          text = "Check AI",
          glyph = "external-link",
          glyphSize = 11,
          fontSize = 10,
          height = 22,
          variant = "ghost",
          contentAlign = "center",
          onClick = "onCheckAiUrl",
        }),
      }),
      ui.row({ gap = 6, align = "center" }, {
        ui.input({
          key = "bal-ai-m-" .. tostring(formRev),
          value = balAiMonthly,
          placeholder = "Monthly left",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalAiMonthlyChanged",
          onSubmit = "onSetAiBalClicked",
        }),
        ui.input({
          key = "bal-ai-t-" .. tostring(formRev),
          value = balAiTopUp,
          placeholder = "Top-up",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalAiTopUpChanged",
          onSubmit = "onSetAiBalClicked",
        }),
        ui.button({
          text = "Set",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onSetAiBalClicked",
        }),
      }),
    }),

    -- Card 4: OpenAI API Grant + Prepaid Balance
    ui.column({
      fill = CARD_BG,
      border = BORDER,
      borderWidth = 1,
      radius = 8,
      padding = 11,
      gap = 6,
      align = "stretch",
    }, {
      ui.row({ justify = "space_between", align = "center" }, {
        ui.label({ text = "OpenAI API (Grant Left + Prepaid $)", fontSize = 12, fontWeight = "semibold", color = TEXT_PRIMARY }),
        ui.button({
          text = "Check OAI",
          glyph = "external-link",
          glyphSize = 11,
          fontSize = 10,
          height = 22,
          variant = "ghost",
          contentAlign = "center",
          onClick = "onCheckOaiUrl",
        }),
      }),
      ui.row({ gap = 6, align = "center" }, {
        ui.input({
          key = "bal-oai-r-" .. tostring(formRev),
          value = balOaiRem,
          placeholder = "Grant left",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalOaiRemChanged",
          onSubmit = "onSetOaiBalClicked",
        }),
        ui.input({
          key = "bal-oai-p-" .. tostring(formRev),
          value = balOaiPrepaid,
          placeholder = "Prepaid $",
          fontSize = 12,
          controlSize = "sm",
          flexGrow = 1,
          onChange = "onBalOaiPrepaidChanged",
          onSubmit = "onSetOaiBalClicked",
        }),
        ui.button({
          text = "Set",
          glyph = "check",
          glyphSize = 12,
          fontSize = 11,
          height = 32,
          variant = "primary",
          contentAlign = "center",
          enabled = not busy,
          onClick = "onSetOaiBalClicked",
        }),
      }),
    }),
  }
end

render = function()
  local bodyCards = activeTab == "balances" and buildBalancesTab() or buildLogTab()

  local rootChildren: { any } = {
    -- Pinned Header
    ui.row({ justify = "space_between", align = "center" }, {
      ui.column({ gap = 2 }, {
        ui.label({ text = "LOG USAGE & BALANCES", fontSize = 12, fontWeight = "bold", color = TEXT_PRIMARY }),
        ui.label({ text = "Deduct sessions FIFO or enter accumulated credits", fontSize = 10, color = TEXT_MUTED }),
      }),
      ui.button({
        glyph = "close",
        glyphSize = 13,
        width = 28,
        height = 26,
        variant = "ghost",
        contentAlign = "center",
        tooltip = "Close window",
        onClick = "onCloseClicked",
      }),
    }),

    -- Tab Switcher
    ui.row({ gap = 8, align = "center" }, {
      ui.button({
        text = "Log Usage",
        glyph = "plus",
        glyphSize = 12,
        fontSize = 11,
        height = 30,
        variant = activeTab == "log" and "primary" or "outline",
        contentAlign = "center",
        flexGrow = 1,
        onClick = "onTabLogClicked",
      }),
      ui.button({
        text = "Set Accumulated Balances",
        glyph = "check",
        glyphSize = 12,
        fontSize = 11,
        height = 30,
        variant = activeTab == "balances" and "primary" or "outline",
        contentAlign = "center",
        flexGrow = 1,
        onClick = "onTabBalancesClicked",
      }),
    }),

    -- Scrollable content cards
    ui.scroll({
      flexGrow = 1,
      gap = 9,
      align = "stretch",
    }, bodyCards),
  }

  if feedbackText then
    table.insert(rootChildren, ui.label({
      text = feedbackText,
      fontSize = 11,
      fontWeight = "medium",
      color = feedbackError and RED or (busy and AMBER or EMERALD),
      maxLines = 2,
    }))
  end

  table.insert(rootChildren, ui.row({ justify = "end", align = "center" }, {
    ui.button({
      text = "Done",
      fontSize = 12,
      height = 30,
      variant = "outline",
      contentAlign = "center",
      onClick = "onCloseClicked",
    }),
  }))

  panel.render(ui.column({
    flexGrow = 1,
    gap = 9,
    align = "stretch",
  }, rootChildren))
end

-- ── Handlers (named globals for plugin_api = 3) ─────────────────────────────

function onTabLogClicked()
  activeTab = "log"
  feedbackText = nil
  render()
end

function onTabBalancesClicked()
  activeTab = "balances"
  feedbackText = nil
  seedFromState()
  formRev = formRev + 1
  render()
end

function onCloseClicked()
  panel.close()
end

function onGpuChanged(idx, _text)
  gpuIndex = tonumber(idx) or 0
end

function onColabHoursChanged(val) colabHours = val or "" end
function onAiSpentChanged(val) aiCreditsSpent = val or "" end
function onGcpSpentChanged(val) gcpSpendUsd = val or "" end

function onBalGcpChanged(val) balGcpUsd = val or "" end
function onBalColabChanged(val) balColabTotal = val or "" end
function onBalAiMonthlyChanged(val) balAiMonthly = val or "" end
function onBalAiTopUpChanged(val) balAiTopUp = val or "" end
function onBalOaiRemChanged(val) balOaiRem = val or "" end
function onBalOaiPrepaidChanged(val) balOaiPrepaid = val or "" end

function onLogColabClicked()
  local hrs = tonumber(trim(colabHours))
  if not hrs or hrs <= 0 then
    feedbackError = true
    feedbackText = "Enter positive GPU hours (e.g. 2.5)."
    render()
    return
  end
  local gpu = GPU_KEYS[gpuIndex + 1] or "a100"
  runSubtrackCmd(string.format("subtrack log-colab %s %.4f", gpu, hrs), "Logged Colab session")
end

function onLogAiCreditsClicked()
  local amt = tonumber(trim(aiCreditsSpent))
  if not amt or amt <= 0 then
    feedbackError = true
    feedbackText = "Enter positive AI Credits spent (e.g. 500)."
    render()
    return
  end
  aiCreditsSpent = ""
  runSubtrackCmd(string.format("subtrack log-ai-credits %.2f", amt), "Logged Google AI Credits")
end

function onLogGcpClicked()
  local amt = tonumber(trim(gcpSpendUsd))
  if not amt or amt <= 0 then
    feedbackError = true
    feedbackText = "Enter positive USD amount (e.g. 8.50)."
    render()
    return
  end
  gcpSpendUsd = ""
  runSubtrackCmd(string.format("subtrack log-gcp %.2f", amt), "Logged GCP spend")
end

function onSetGcpBalClicked()
  local amt = tonumber(trim(balGcpUsd))
  if not amt or amt < 0 then
    feedbackError = true
    feedbackText = "Enter a valid non-negative GCP USD balance."
    render()
    return
  end
  runSubtrackCmd(string.format("subtrack set-balance gcp_credits %.2f", amt), "Updated GCP accumulated balance")
end

function onSetColabBalClicked()
  local amt = tonumber(trim(balColabTotal))
  if not amt or amt < 0 then
    feedbackError = true
    feedbackText = "Enter a valid non-negative Colab CCU balance."
    render()
    return
  end
  runSubtrackCmd(string.format("subtrack set-balance colab_ccu %.2f", amt), "Updated Colab CCU balance")
end

function onSetAiBalClicked()
  local m = tonumber(trim(balAiMonthly))
  local tu = tonumber(trim(balAiTopUp)) or 0
  if not m or m < 0 or tu < 0 then
    feedbackError = true
    feedbackText = "Enter valid non-negative AI Credit amounts."
    render()
    return
  end
  runSubtrackCmd(string.format("subtrack set-balance --topup %.2f google_ai_credits %.2f", tu, m), "Updated Google AI Credits")
end

function onSetOaiBalClicked()
  local rem = tonumber(trim(balOaiRem))
  local pre = tonumber(trim(balOaiPrepaid)) or 0
  if not rem or rem < 0 or pre < 0 then
    feedbackError = true
    feedbackText = "Enter valid non-negative OpenAI USD amounts."
    render()
    return
  end
  runSubtrackCmd(string.format("subtrack set-balance --prepaid %.2f openai_api %.2f", pre, rem), "Updated OpenAI balance")
end

function onCheckGcpUrl() openExternalUrl(GCP_BILLING_URL) end
function onCheckColabUrl() openExternalUrl(COLAB_URL) end
function onCheckAiUrl() openExternalUrl(GOOGLE_AI_URL) end
function onCheckOaiUrl() openExternalUrl(OPENAI_BILLING_URL) end

function onOpen(_context)
  busy = false
  feedbackText = nil
  feedbackError = false
  seedFromState()
  formRev = formRev + 1
  render()
end
