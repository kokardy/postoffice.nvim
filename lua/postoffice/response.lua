local config = require("postoffice.config")

local M = {}

local BUF_NAME = "postoffice://response"
local VIEWS = { "body", "headers", "request", "verbose" }
local VIEW_LABELS = {
  body = "Body",
  headers = "Headers",
  request = "Request",
  verbose = "Verbose",
}

local ns_id = vim.api.nvim_create_namespace("postoffice_response")

M._bufnr = nil
M._last_data = nil
M._current_view = "body"
M._highlights_defined = false

local function ensure_highlights()
  if M._highlights_defined then
    return
  end
  M._highlights_defined = true
  vim.api.nvim_set_hl(0, "PostofficeStatusOk", { default = true, link = "DiagnosticOk" })
  vim.api.nvim_set_hl(0, "PostofficeStatusRedirect", { default = true, link = "DiagnosticInfo" })
  vim.api.nvim_set_hl(0, "PostofficeStatusWarn", { default = true, link = "DiagnosticWarn" })
  vim.api.nvim_set_hl(0, "PostofficeStatusErr", { default = true, link = "DiagnosticError" })
  vim.api.nvim_set_hl(0, "PostofficeTabActive", { default = true, link = "Title" })
  vim.api.nvim_set_hl(0, "PostofficeVerboseMeta", { default = true, link = "Comment" })
  vim.api.nvim_set_hl(0, "PostofficeVerboseReq", { default = true, link = "DiagnosticWarn" })
  vim.api.nvim_set_hl(0, "PostofficeVerboseResp", { default = true, link = "DiagnosticOk" })
end

---@param bytes integer
---@return string
local function format_size(bytes)
  if not bytes or bytes < 1024 then
    return string.format("%d B", bytes or 0)
  elseif bytes < 1024 * 1024 then
    return string.format("%.1f KB", bytes / 1024)
  else
    return string.format("%.2f MB", bytes / (1024 * 1024))
  end
end

---@param status_code integer
---@return string
local function status_hl_group(status_code)
  if not status_code or status_code == 0 then
    return "PostofficeVerboseMeta"
  elseif status_code >= 500 then
    return "PostofficeStatusErr"
  elseif status_code >= 400 then
    return "PostofficeStatusWarn"
  elseif status_code >= 300 then
    return "PostofficeStatusRedirect"
  elseif status_code >= 200 then
    return "PostofficeStatusOk"
  end
  return "PostofficeStatusRedirect"
end

---@param ct? string
---@return string
local function filetype_from_content_type(ct)
  local lower = (ct or ""):lower()
  if lower:find("json", 1, true) then
    return "json"
  elseif lower:find("xml", 1, true) then
    return "xml"
  elseif lower:find("html", 1, true) then
    return "html"
  elseif lower:find("yaml", 1, true) or lower:find("yml", 1, true) then
    return "yaml"
  elseif lower:find("javascript", 1, true) then
    return "javascript"
  end
  return "text"
end

---@param s string
---@return string
local function escape_winbar(s)
  return (s:gsub("%%", "%%%%"))
end

---@return string
local function build_winbar()
  local tabs = {}
  for _, v in ipairs(VIEWS) do
    local label = VIEW_LABELS[v]
    if v == M._current_view then
      table.insert(tabs, string.format("%%#PostofficeTabActive#[%s]%%*", label))
    else
      table.insert(tabs, label)
    end
  end
  local tab_str = table.concat(tabs, "  ")

  if not M._last_data then
    return string.format(" Postoffice: Running...  |  %s", tab_str)
  end

  local d = M._last_data
  local hl = status_hl_group(d.status_code)
  local status_part = escape_winbar(d.status_text or tostring(d.status_code or ""))
  local dur_part = string.format("%d ms", d.duration_ms or 0)
  local size_part = format_size(d.size_bytes or 0)
  return string.format(" %%#%s#%s%%*  |  %s  |  %s  |  %s", hl, status_part, dur_part, size_part, tab_str)
end

---@param bufnr integer
local function bind_keymaps(bufnr)
  local km = config.options.response_keymaps
  local opts = { buffer = bufnr, silent = true, nowait = true }

  if km.body and km.body ~= "" then
    vim.keymap.set("n", km.body, function()
      M.set_view("body")
    end, opts)
  end
  if km.headers and km.headers ~= "" then
    vim.keymap.set("n", km.headers, function()
      M.set_view("headers")
    end, opts)
  end
  if km.request and km.request ~= "" then
    vim.keymap.set("n", km.request, function()
      M.set_view("request")
    end, opts)
  end
  if km.verbose and km.verbose ~= "" then
    vim.keymap.set("n", km.verbose, function()
      M.set_view("verbose")
    end, opts)
  end
  if km.next_view and km.next_view ~= "" then
    vim.keymap.set("n", km.next_view, function()
      M.cycle_view(1)
    end, opts)
  end
  if km.prev_view and km.prev_view ~= "" then
    vim.keymap.set("n", km.prev_view, function()
      M.cycle_view(-1)
    end, opts)
  end
  if km.save and km.save ~= "" then
    vim.keymap.set("n", km.save, function()
      require("postoffice.saved_responses").save_latest()
    end, opts)
  end
  if km.close and km.close ~= "" then
    vim.keymap.set("n", km.close, function()
      M.close()
    end, opts)
  end
end

---@return integer
local function ensure_buffer()
  if M._bufnr and vim.api.nvim_buf_is_valid(M._bufnr) then
    return M._bufnr
  end

  local existing = vim.fn.bufnr(BUF_NAME)
  if existing ~= -1 and vim.api.nvim_buf_is_valid(existing) then
    M._bufnr = existing
    return existing
  end

  local bufnr = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_buf_set_name(bufnr, BUF_NAME)
  vim.bo[bufnr].buftype = "nofile"
  vim.bo[bufnr].bufhidden = "hide"
  vim.bo[bufnr].swapfile = false
  vim.bo[bufnr].modifiable = false
  bind_keymaps(bufnr)
  M._bufnr = bufnr
  return bufnr
end

---@return integer|nil
local function find_response_win()
  if not M._bufnr or not vim.api.nvim_buf_is_valid(M._bufnr) then
    return nil
  end
  local wins = vim.fn.win_findbuf(M._bufnr)
  if wins and #wins > 0 then
    return wins[1]
  end
  return nil
end

---@return integer
local function ensure_window()
  local bufnr = ensure_buffer()
  local win = find_response_win()
  if win and vim.api.nvim_win_is_valid(win) then
    return win
  end

  local split_cmd = (config.options.split_direction == "split") and "botright split" or "botright vsplit"
  vim.cmd(split_cmd)
  win = vim.api.nvim_get_current_win()
  vim.api.nvim_win_set_buf(win, bufnr)
  return win
end

---@param bufnr integer
---@param lines string[]
local function apply_verbose_highlights(bufnr, lines)
  vim.api.nvim_buf_clear_namespace(bufnr, ns_id, 0, -1)
  for idx, line in ipairs(lines) do
    local hl = nil
    if vim.startswith(line, "* ") or line == "*" then
      hl = "PostofficeVerboseMeta"
    elseif vim.startswith(line, "> ") or line == ">" then
      hl = "PostofficeVerboseReq"
    elseif vim.startswith(line, "< ") or line == "<" then
      hl = "PostofficeVerboseResp"
    end
    if hl then
      vim.api.nvim_buf_set_extmark(bufnr, ns_id, idx - 1, 0, {
        end_row = idx - 1,
        end_col = #line,
        hl_group = hl,
      })
    end
  end
end

local function render()
  ensure_highlights()
  local bufnr = ensure_buffer()
  local win = ensure_window()

  local lines = {}
  local ft = "text"

  if not M._last_data then
    lines = { "実行中..." }
  else
    local d = M._last_data
    if M._current_view == "body" then
      if d.is_binary then
        lines = {
          string.format("[Binary response: %s (%d bytes)]", d.content_type or "unknown", d.size_bytes or 0),
          "バイナリレスポンスのためテキスト表示を省略しました。",
        }
        ft = "text"
      else
        local body_text = d.body or ""
        if body_text == "" then
          lines = { "(empty body)" }
          ft = "text"
        else
          lines = vim.split(body_text, "\n", { plain = true })
          ft = filetype_from_content_type(d.content_type)
        end
      end
    elseif M._current_view == "headers" then
      table.insert(lines, string.format("%s %s", d.proto or "HTTP/1.1", d.status_text or tostring(d.status_code or "")))
      table.insert(lines, "")
      for _, h in ipairs(d.headers or {}) do
        table.insert(lines, string.format("%s: %s", h.key or "", h.value or ""))
      end
      ft = "http"
    elseif M._current_view == "request" then
      local req = d.request or {}
      table.insert(lines, string.format("%s %s", req.method or "GET", req.url or ""))
      table.insert(lines, "")
      for _, h in ipairs(req.headers or {}) do
        table.insert(lines, string.format("%s: %s", h.key or "", h.value or ""))
      end
      if req.body and req.body ~= "" then
        table.insert(lines, "")
        for _, bl in ipairs(vim.split(req.body, "\n", { plain = true })) do
          table.insert(lines, bl)
        end
      end
      ft = "http"
    elseif M._current_view == "verbose" then
      local vtext = d.verbose or ""
      if vtext == "" then
        lines = { "(no verbose trace)" }
      else
        lines = vim.split(vtext, "\n", { plain = true })
      end
      ft = "postoffice_verbose"
    end
  end

  vim.bo[bufnr].modifiable = true
  vim.api.nvim_buf_set_lines(bufnr, 0, -1, false, lines)
  vim.bo[bufnr].modifiable = false
  vim.bo[bufnr].filetype = ft

  if M._current_view == "verbose" and M._last_data then
    apply_verbose_highlights(bufnr, lines)
  else
    vim.api.nvim_buf_clear_namespace(bufnr, ns_id, 0, -1)
  end

  if vim.api.nvim_win_is_valid(win) then
    vim.wo[win].winbar = build_winbar()
    vim.wo[win].wrap = false
    vim.wo[win].number = false
    vim.wo[win].relativenumber = false
  end
end

function M.show_loading()
  local caller_win = vim.api.nvim_get_current_win()
  M._last_data = nil
  render()
  if vim.api.nvim_win_is_valid(caller_win) then
    vim.api.nvim_set_current_win(caller_win)
  end
end

---@param data table
function M.show(data)
  local caller_win = vim.api.nvim_get_current_win()
  M._last_data = data
  M._current_view = "body"
  render()
  if vim.api.nvim_win_is_valid(caller_win) then
    vim.api.nvim_set_current_win(caller_win)
  end
end

---@param view "body"|"headers"|"request"|"verbose"
function M.set_view(view)
  if not VIEW_LABELS[view] then
    return
  end
  M._current_view = view
  render()
end

---@param delta integer
function M.cycle_view(delta)
  local cur_idx = 1
  for i, v in ipairs(VIEWS) do
    if v == M._current_view then
      cur_idx = i
      break
    end
  end
  local next_idx = ((cur_idx - 1 + delta) % #VIEWS) + 1
  M._current_view = VIEWS[next_idx]
  render()
end

function M.close()
  local win = find_response_win()
  if win and vim.api.nvim_win_is_valid(win) then
    vim.api.nvim_win_close(win, true)
  end
end

function M.toggle()
  local win = find_response_win()
  if win and vim.api.nvim_win_is_valid(win) then
    vim.api.nvim_win_close(win, true)
    return
  end
  if not M._last_data then
    vim.notify("表示できるレスポンス履歴がまだありません", vim.log.levels.INFO)
    return
  end
  render()
end

---@return string|nil
function M.get_current_view()
  return M._current_view
end

return M
