local buffer = require("postoffice.buffer")
local cli = require("postoffice.cli")
local response = require("postoffice.response")
local treesitter = require("postoffice.treesitter")

local M = {}

---@class PostofficeSavedResponseContext
---@field source_path string
---@field req_idx integer
---@field req_id? string

---@type PostofficeSavedResponseContext|nil
M._last_context = nil

---@param ctx PostofficeSavedResponseContext|nil
function M.set_last_context(ctx)
  M._last_context = ctx
end

---@param bufnr integer
---@return string|nil
function M.get_source_path(bufnr)
  local source_path = vim.b[bufnr].postoffice_source_json
  if type(source_path) == "string" and source_path ~= "" then
    return source_path
  end
  local name = vim.api.nvim_buf_get_name(bufnr)
  if vim.startswith(name, "postoffice://") and name ~= "postoffice://response" then
    return buffer.uri_to_path(name)
  end
  return nil
end

---@param raw string
---@return string|nil
local function parse_toml_string_literal(raw)
  local s = vim.trim(raw)
  if s == "" then
    return nil
  end
  local first = s:sub(1, 1)
  if first == '"' then
    local chars = {}
    local escaped = false
    for i = 2, #s do
      local ch = s:sub(i, i)
      if escaped then
        if ch == "n" then
          table.insert(chars, "\n")
        elseif ch == "t" then
          table.insert(chars, "\t")
        elseif ch == "r" then
          table.insert(chars, "\r")
        else
          table.insert(chars, ch)
        end
        escaped = false
      elseif ch == "\\" then
        escaped = true
      elseif ch == '"' then
        return table.concat(chars)
      else
        table.insert(chars, ch)
      end
    end
    return nil
  elseif first == "'" then
    local end_idx = s:find("'", 2, true)
    if end_idx then
      return s:sub(2, end_idx - 1)
    end
  end
  return nil
end

---@param line string
---@return string|nil
local function detect_unclosed_multiline(line)
  for _, delim in ipairs({ "'''", '"""' }) do
    local count = 0
    local start = 1
    while true do
      local pos = line:find(delim, start, true)
      if not pos then
        break
      end
      count = count + 1
      start = pos + #delim
    end
    if count % 2 == 1 then
      return delim
    end
  end
  return nil
end

---@param bufnr integer
---@param req_idx integer
---@return string|nil
function M.get_request_id(bufnr, req_idx)
  if not bufnr or not vim.api.nvim_buf_is_valid(bufnr) or req_idx == nil or req_idx < 0 then
    return nil
  end

  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local cur_req_idx = -1
  local in_target_request = false
  local in_multiline = false
  local multiline_delim = ""

  for _, raw_line in ipairs(lines) do
    if in_multiline then
      if raw_line:find(multiline_delim, 1, true) then
        in_multiline = false
        multiline_delim = ""
      end
    else
      local trimmed = vim.trim(raw_line)
      if trimmed ~= "" and not vim.startswith(trimmed, "#") then
        local delim = detect_unclosed_multiline(raw_line)
        if delim then
          in_multiline = true
          multiline_delim = delim
        elseif trimmed:match("^%[%[%s*request%s*%]%]") then
          cur_req_idx = cur_req_idx + 1
          if cur_req_idx == req_idx then
            in_target_request = true
          elseif in_target_request then
            break
          end
        elseif trimmed:match("^%[") then
          if in_target_request then
            break
          end
        elseif in_target_request then
          local val_part = trimmed:match("^id%s*=%s*(.+)$")
          if val_part then
            local parsed = parse_toml_string_literal(val_part)
            if parsed and parsed ~= "" then
              return parsed
            end
          end
        end
      end
    end
  end

  return nil
end

---@param item table
---@return string
local function format_saved_response_item(item)
  local name = (type(item.name) == "string" and item.name ~= "") and item.name or "(no name)"
  local status = (type(item.status_text) == "string" and item.status_text ~= "") and item.status_text
    or tostring(item.status_code or "")
  local dur = tonumber(item.duration_ms) or 0
  return string.format("%s [%s, %d ms]", name, status, dur)
end

---@param bufnr? integer
function M.browse(bufnr)
  bufnr = bufnr or vim.api.nvim_get_current_buf()
  local source_path = M.get_source_path(bufnr)
  if not source_path or source_path == "" then
    vim.notify("collection.json から開いたバッファでのみ保存済みレスポンスを閲覧できます", vim.log.levels.WARN)
    return
  end

  local req_idx, ts_err = treesitter.get_request_index(bufnr)
  if req_idx == nil then
    vim.notify(ts_err or "対象リクエストを特定できませんでした", vim.log.levels.WARN)
    return
  end

  local req_id = M.get_request_id(bufnr, req_idx)
  local args = { "responses", "list", "--source", source_path, "--index", tostring(req_idx) }
  if req_id and req_id ~= "" then
    table.insert(args, "--id")
    table.insert(args, req_id)
  end

  local stdout, err = cli.run_sync(args)
  if err or not stdout then
    vim.notify("保存済みレスポンスの取得に失敗しました: " .. (err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  local ok, items = pcall(vim.json.decode, stdout)
  if not ok or type(items) ~= "table" then
    vim.notify("保存済みレスポンスの JSON パースに失敗しました", vim.log.levels.ERROR)
    return
  end

  if #items == 0 then
    vim.notify("このリクエストには保存済みレスポンスがありません", vim.log.levels.INFO)
    return
  end

  vim.ui.select(items, {
    prompt = "保存済みレスポンスを選択:",
    format_item = format_saved_response_item,
  }, function(choice)
    if not choice then
      return
    end
    M.set_last_context({
      source_path = source_path,
      req_idx = req_idx,
      req_id = req_id,
    })
    response.show(choice)
  end)
end

---@param bufnr? integer
---@param name? string
function M.save_latest(bufnr, name)
  if not response._last_data then
    vim.notify("保存できるレスポンスがまだありません", vim.log.levels.WARN)
    return
  end

  local target_buf = bufnr or vim.api.nvim_get_current_buf()
  local source_path = M.get_source_path(target_buf)
  local req_idx
  local req_id

  if source_path and source_path ~= "" then
    local ts_err
    req_idx, ts_err = treesitter.get_request_index(target_buf)
    if req_idx == nil then
      vim.notify(ts_err or "対象リクエストを特定できませんでした", vim.log.levels.WARN)
      return
    end
    req_id = M.get_request_id(target_buf, req_idx)
  elseif M._last_context and M._last_context.source_path and M._last_context.req_idx ~= nil then
    source_path = M._last_context.source_path
    req_idx = M._last_context.req_idx
    req_id = M._last_context.req_id
  else
    vim.notify("collection.json から開いたバッファでのみレスポンスを保存できます", vim.log.levels.WARN)
    return
  end

  local function perform_save(resp_name)
    local trimmed = vim.trim(resp_name or "")
    if trimmed == "" then
      return
    end
    local args = {
      "responses",
      "save",
      "--source",
      source_path,
      "--index",
      tostring(req_idx),
      "--name",
      trimmed,
    }
    if req_id and req_id ~= "" then
      table.insert(args, "--id")
      table.insert(args, req_id)
    end

    local payload = vim.json.encode(response._last_data)
    local stdout, err = cli.run_sync(args, payload)
    if err or not stdout then
      vim.notify("レスポンスの保存に失敗しました: " .. (err or "unknown error"), vim.log.levels.ERROR)
      return
    end

    vim.notify("レスポンスを保存しました: " .. trimmed, vim.log.levels.INFO)
  end

  if type(name) == "string" and vim.trim(name) ~= "" then
    perform_save(name)
    return
  end

  local default_name = response._last_data.status_text or ""
  vim.ui.input({
    prompt = "保存するレスポンス名: ",
    default = default_name,
  }, function(input)
    if input then
      perform_save(input)
    end
  end)
end

return M
