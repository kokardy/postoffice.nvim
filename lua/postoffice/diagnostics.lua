local config = require("postoffice.config")
local vars = require("postoffice.vars")

local M = {}

local postoffice_diagnostics = vim.api.nvim_create_namespace("postoffice_diagnostics")
M.namespace = postoffice_diagnostics

---@type table<integer, uv_timer_t>
M._timers = {}
---@type table<integer, boolean>
M._tracked_bufs = {}

local DEBOUNCE_MS = 200

---@param bufnr integer
local function stop_timer(bufnr)
  local timer = M._timers[bufnr]
  if not timer then
    return
  end
  M._timers[bufnr] = nil
  pcall(function()
    if not timer:is_closing() then
      timer:stop()
      timer:close()
    end
  end)
end

---@param bufnr integer
local function schedule_refresh(bufnr)
  stop_timer(bufnr)
  local timer = vim.uv.new_timer()
  if not timer then
    M.refresh(bufnr)
    return
  end
  M._timers[bufnr] = timer
  timer:start(
    DEBOUNCE_MS,
    0,
    vim.schedule_wrap(function()
      if M._timers[bufnr] == timer then
        M._timers[bufnr] = nil
      end
      pcall(function()
        if not timer:is_closing() then
          timer:stop()
          timer:close()
        end
      end)
      if vim.api.nvim_buf_is_valid(bufnr) then
        M.refresh(bufnr)
      end
    end)
  )
end

---指定バッファの診断をすべてクリアする。
---@param bufnr? integer
function M.clear(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  if vim.api.nvim_buf_is_valid(target) then
    vim.diagnostic.reset(postoffice_diagnostics, target)
  end
end

---指定バッファ内のテンプレート変数を検証し、未定義・無効化変数の警告診断を更新する。
---@param bufnr? integer
function M.refresh(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  if not vim.api.nvim_buf_is_valid(target) then
    return
  end

  M._tracked_bufs[target] = true

  local diag_opts = config.options.diagnostics
  if diag_opts and diag_opts.enabled == false then
    M.clear(target)
    return
  end

  local lines = vim.api.nvim_buf_get_lines(target, 0, -1, false)
  local evaluator = vars.new_evaluator(target)
  local diags = {}

  for idx, line in ipairs(lines) do
    local row = idx - 1
    -- 行頭が # のコメント行はスキップ
    if not line:match("^%s*#") then
      local pos = 1
      while pos <= #line do
        local s, e, inner = line:find("{{([^{}]+)}}", pos)
        if not s then
          break
        end
        local name = vim.trim(inner)
        if name ~= "" then
          local res = evaluator.resolve(name, row)
          if res.status == "undefined" then
            table.insert(diags, {
              bufnr = target,
              lnum = row,
              col = s - 1,
              end_lnum = row,
              end_col = e,
              severity = vim.diagnostic.severity.WARN,
              source = "postoffice",
              message = "未定義の変数です: {{" .. name .. "}}",
            })
          elseif res.status == "disabled" then
            table.insert(diags, {
              bufnr = target,
              lnum = row,
              col = s - 1,
              end_lnum = row,
              end_col = e,
              severity = vim.diagnostic.severity.WARN,
              source = "postoffice",
              message = "無効化されている変数です: {{" .. name .. "}}",
            })
          end
        end
        pos = e + 1
      end
    end
  end

  vim.diagnostic.set(postoffice_diagnostics, target, diags, {})
end

---バッファローカルな自動診断更新 autocmd を設定し、初回の診断を実行する。
---@param bufnr integer
function M.attach(bufnr)
  if not vim.api.nvim_buf_is_valid(bufnr) then
    return
  end

  vim.b[bufnr].postoffice_diagnostics_attached = true
  M._tracked_bufs[bufnr] = true

  local group = vim.api.nvim_create_augroup("PostofficeDiagnostics_" .. bufnr, { clear = true })

  vim.api.nvim_create_autocmd({ "BufEnter", "BufWritePost" }, {
    group = group,
    buffer = bufnr,
    callback = function()
      M.refresh(bufnr)
    end,
  })

  vim.api.nvim_create_autocmd({ "TextChanged", "TextChangedI" }, {
    group = group,
    buffer = bufnr,
    callback = function()
      schedule_refresh(bufnr)
    end,
  })

  vim.api.nvim_create_autocmd("BufWipeout", {
    group = group,
    buffer = bufnr,
    callback = function()
      stop_timer(bufnr)
      M._tracked_bufs[bufnr] = nil
    end,
  })

  M.refresh(bufnr)
end

---管理対象となっているすべてのバッファの診断を再評価する。
function M.refresh_all()
  for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
    if vim.api.nvim_buf_is_valid(bufnr) and vim.api.nvim_buf_is_loaded(bufnr) then
      local name = vim.api.nvim_buf_get_name(bufnr)
      local is_postoffice_buf = vim.startswith(name, "postoffice://") and name ~= "postoffice://response"
      if vim.b[bufnr].postoffice_diagnostics_attached or M._tracked_bufs[bufnr] or is_postoffice_buf then
        M.refresh(bufnr)
      end
    end
  end
end

return M
