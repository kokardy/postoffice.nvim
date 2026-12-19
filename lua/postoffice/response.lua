local config = require("postoffice.config")

local M = {}

local BUF_NAME = "postoffice://response"
local BASE_VIEWS = { "body", "headers", "request", "verbose" }
local ALL_VIEWS = { "body", "headers", "request", "verbose", "tests" }
local VIEW_LABELS = {
  body = "Body",
  headers = "Headers",
  request = "Request",
  verbose = "Verbose",
  tests = "Tests",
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

---@return boolean
local function has_script_output()
  local d = M._last_data
  if type(d) ~= "table" then
    return false
  end
  return (type(d.tests) == "table" and #d.tests > 0)
    or (type(d.console_logs) == "table" and #d.console_logs > 0)
    or (type(d.script_errors) == "table" and #d.script_errors > 0)
end

---@return string[]
local function visible_views()
  if has_script_output() then
    return ALL_VIEWS
  end
  return BASE_VIEWS
end

---@param view string
---@return string
local function view_tab_label(view)
  if view == "tests" and type(M._last_data) == "table" and type(M._last_data.tests) == "table" and #M._last_data.tests > 0 then
    local passed = 0
    for _, t in ipairs(M._last_data.tests) do
      if t.passed then
        passed = passed + 1
      end
    end
    return string.format("Tests (%d/%d)", passed, #M._last_data.tests)
  end
  return VIEW_LABELS[view] or view
end

---@return string
local function build_winbar()
  local tabs = {}
  for _, v in ipairs(visible_views()) do
    local label = view_tab_label(v)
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
  if km.tests and km.tests ~= "" then
    vim.keymap.set("n", km.tests, function()
      M.set_view("tests")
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
---@param body_range? { start_line?: integer, end_line?: integer }
local function apply_verbose_highlights(bufnr, lines, body_range)
  vim.api.nvim_buf_clear_namespace(bufnr, ns_id, 0, -1)
  local body_start = type(body_range) == "table" and type(body_range.start_line) == "number" and body_range.start_line or nil
  local body_end = type(body_range) == "table" and type(body_range.end_line) == "number" and body_range.end_line or nil
  for idx, line in ipairs(lines) do
    local in_body = body_start and body_end and idx >= body_start and idx <= body_end
    if not in_body then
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
end

---@param bufnr integer
---@param lines string[]
---@param line_hls table<integer, string>
local function apply_line_highlights(bufnr, lines, line_hls)
  vim.api.nvim_buf_clear_namespace(bufnr, ns_id, 0, -1)
  for idx, hl in pairs(line_hls) do
    local line = lines[idx] or ""
    if hl and #line > 0 then
      vim.api.nvim_buf_set_extmark(bufnr, ns_id, idx - 1, 0, {
        end_row = idx - 1,
        end_col = #line,
        hl_group = hl,
      })
    end
  end
end

---@param d table
---@return string[], table<integer, string>
local function build_tests_lines(d)
  local lines = {}
  local line_hls = {}

  local function push_line(text, hl)
    local safe = (text or ""):gsub("\r", "")
    for _, part in ipairs(vim.split(safe, "\n", { plain = true })) do
      table.insert(lines, part)
      if hl then
        line_hls[#lines] = hl
      end
    end
  end

  local tests = type(d.tests) == "table" and d.tests or {}
  if #tests > 0 then
    for _, t in ipairs(tests) do
      local name = tostring(t.name or ""):gsub("[\r\n]+", " ")
      if t.passed then
        push_line("[PASS] " .. name, "PostofficeStatusOk")
      else
        push_line("[FAIL] " .. name, "PostofficeStatusErr")
        if type(t.error) == "string" and t.error ~= "" then
          for _, el in ipairs(vim.split(t.error:gsub("\r", ""), "\n", { plain = true })) do
            push_line("  " .. el, "PostofficeStatusErr")
          end
        end
      end
    end
  end

  local logs = type(d.console_logs) == "table" and d.console_logs or {}
  if #logs > 0 then
    if #lines > 0 then
      push_line("", nil)
    end
    push_line("--- Console Logs ---", "PostofficeVerboseMeta")
    for _, entry in ipairs(logs) do
      local level = tostring(entry.level or "log")
      local msg = tostring(entry.message or "")
      local hl = nil
      if level == "error" then
        hl = "PostofficeStatusErr"
      elseif level == "warn" then
        hl = "PostofficeStatusWarn"
      elseif level == "info" or level == "log" then
        hl = "PostofficeVerboseMeta"
      end
      local prefix = string.format("[%s] ", level)
      local parts = vim.split(msg:gsub("\r", ""), "\n", { plain = true })
      for i, part in ipairs(parts) do
        if i == 1 then
          push_line(prefix .. part, hl)
        else
          push_line("  " .. part, hl)
        end
      end
    end
  end

  local script_errs = type(d.script_errors) == "table" and d.script_errors or {}
  if #script_errs > 0 then
    if #lines > 0 then
      push_line("", nil)
    end
    push_line("--- Script Errors ---", "PostofficeStatusErr")
    for _, err_msg in ipairs(script_errs) do
      push_line(tostring(err_msg), "PostofficeStatusErr")
    end
  end

  if #lines == 0 then
    push_line("(no test results)", "PostofficeVerboseMeta")
  end

  return lines, line_hls
end

local function render()
  ensure_highlights()
  local bufnr = ensure_buffer()
  local win = ensure_window()

  local lines = {}
  local ft = "text"
  local test_line_hls = nil

  if not M._last_data then
    lines = { "Running..." }
  else
    local d = M._last_data
    if M._current_view == "body" then
      local has_body_file = type(d.body_file) == "string" and d.body_file ~= ""
      if d.is_binary then
        if has_body_file then
          lines = {
            string.format("[Binary response: %s (%s)]", d.content_type or "unknown", format_size(d.size_bytes or 0)),
            "Binary response written to file.",
            "File path (press gf on the path to open):",
            d.body_file,
          }
        else
          lines = {
            string.format("[Binary response: %s (%d bytes)]", d.content_type or "unknown", d.size_bytes or 0),
            "Binary response omitted from text preview.",
          }
        end
        ft = "text"
      elseif has_body_file then
        lines = {
          string.format("[Large response: %s (%s)]", d.content_type or "unknown", format_size(d.size_bytes or 0)),
          "Response exceeded inline display limit and was written to file.",
          "File path (press gf on the path to open):",
          d.body_file,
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
    elseif M._current_view == "tests" then
      lines, test_line_hls = build_tests_lines(d)
      ft = "postoffice_tests"
    end
  end

  vim.bo[bufnr].modifiable = true
  vim.api.nvim_buf_set_lines(bufnr, 0, -1, false, lines)
  vim.bo[bufnr].modifiable = false
  vim.bo[bufnr].filetype = ft

  if M._current_view == "verbose" and M._last_data then
    apply_verbose_highlights(bufnr, lines, M._last_data.verbose_body_range)
  elseif M._current_view == "tests" and M._last_data and test_line_hls then
    apply_line_highlights(bufnr, lines, test_line_hls)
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

---@param view "body"|"headers"|"request"|"verbose"|"tests"
function M.set_view(view)
  if not VIEW_LABELS[view] then
    return
  end
  M._current_view = view
  render()
end

---@param delta integer
function M.cycle_view(delta)
  local views = visible_views()
  local cur_idx = 1
  for i, v in ipairs(views) do
    if v == M._current_view then
      cur_idx = i
      break
    end
  end
  local next_idx = ((cur_idx - 1 + delta) % #views) + 1
  M._current_view = views[next_idx]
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
    vim.notify("No response history available yet", vim.log.levels.INFO)
    return
  end
  render()
end

---@return string|nil
function M.get_current_view()
  return M._current_view
end

return M
