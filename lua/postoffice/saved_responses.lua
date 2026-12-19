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

---@param cp integer
---@return string
local function codepoint_to_utf8(cp)
  if cp < 0 or cp > 0x10FFFF or (cp >= 0xD800 and cp <= 0xDFFF) then
    return ""
  end
  if vim.fn and vim.fn.nr2char then
    return vim.fn.nr2char(cp, true)
  end
  return ""
end

---@param text string
---@param pos integer
---@return string|nil, integer
local function decode_basic_escapes(text, pos, multiline)
  local chars = {}
  local len = #text
  local i = pos
  while i <= len do
    if multiline and text:sub(i, i + 2) == '"""' then
      local j = i + 3
      local extra = 0
      while j <= len and text:sub(j, j) == '"' and extra < 2 do
        table.insert(chars, '"')
        j = j + 1
        extra = extra + 1
      end
      return table.concat(chars), j
    end
    local ch = text:sub(i, i)
    if not multiline and ch == '"' then
      return table.concat(chars), i + 1
    elseif not multiline and (ch == "\n" or ch == "\r") then
      return nil, i
    elseif ch == "\\" then
      local nxt = text:sub(i + 1, i + 1)
      if multiline and (nxt == "\n" or nxt == "\r") then
        i = i + 2
        while i <= len and text:sub(i, i):match("[ \t\r\n]") do
          i = i + 1
        end
      elseif nxt == '"' or nxt == "\\" then
        table.insert(chars, nxt)
        i = i + 2
      elseif nxt == "b" then
        table.insert(chars, "\b")
        i = i + 2
      elseif nxt == "f" then
        table.insert(chars, "\f")
        i = i + 2
      elseif nxt == "n" then
        table.insert(chars, "\n")
        i = i + 2
      elseif nxt == "r" then
        table.insert(chars, "\r")
        i = i + 2
      elseif nxt == "t" then
        table.insert(chars, "\t")
        i = i + 2
      elseif nxt == "u" then
        local hex = text:sub(i + 2, i + 5)
        if hex:match("^%x%x%x%x$") then
          table.insert(chars, codepoint_to_utf8(tonumber(hex, 16)))
          i = i + 6
        else
          return nil, i + 2
        end
      elseif nxt == "U" then
        local hex = text:sub(i + 2, i + 9)
        if hex:match("^%x%x%x%x%x%x%x%x$") then
          table.insert(chars, codepoint_to_utf8(tonumber(hex, 16)))
          i = i + 10
        else
          return nil, i + 2
        end
      else
        table.insert(chars, nxt)
        i = i + 2
      end
    else
      table.insert(chars, ch)
      i = i + 1
    end
  end
  return nil, len + 1
end

---@param raw string
---@return string|nil
local function decode_toml_string(raw)
  local s = vim.trim(raw)
  if s == "" then
    return nil
  end
  if vim.startswith(s, '"""') then
    local start = 4
    if s:sub(start, start + 1) == "\r\n" then
      start = start + 2
    elseif s:sub(start, start) == "\n" then
      start = start + 1
    end
    local val, next_pos = decode_basic_escapes(s, start, true)
    if val ~= nil and next_pos > #s then
      return val
    end
    return val
  elseif vim.startswith(s, "'''") then
    local start = 4
    if s:sub(start, start + 1) == "\r\n" then
      start = start + 2
    elseif s:sub(start, start) == "\n" then
      start = start + 1
    end
    local end_idx = s:find("'''", start, true)
    if end_idx then
      return s:sub(start, end_idx - 1)
    end
    return nil
  elseif s:sub(1, 1) == '"' then
    local val = decode_basic_escapes(s, 2, false)
    return val
  elseif s:sub(1, 1) == "'" then
    local end_idx = s:find("'", 2, true)
    if end_idx then
      return s:sub(2, end_idx - 1)
    end
  end
  return nil
end

---@param raw string
---@return string
local function unquote_toml_key(raw)
  local decoded = decode_toml_string(raw)
  if decoded ~= nil then
    return decoded
  end
  return vim.trim(raw)
end

---@param node TSNode
---@param bufnr integer
---@return string|nil
local function extract_ts_header_key(node, bufnr)
  for child in node:iter_children() do
    local t = child:type()
    if t == "bare_key" or t == "quoted_key" then
      return unquote_toml_key(vim.treesitter.get_node_text(child, bufnr))
    elseif t == "dotted_key" then
      local parts = {}
      for sub in child:iter_children() do
        local st = sub:type()
        if st == "bare_key" or st == "quoted_key" then
          table.insert(parts, unquote_toml_key(vim.treesitter.get_node_text(sub, bufnr)))
        end
      end
      if #parts > 0 then
        return table.concat(parts, ".")
      end
      return vim.treesitter.get_node_text(child, bufnr):gsub("%s+", "")
    end
  end
  return nil
end

---@param bufnr integer
---@param req_idx integer
---@return boolean, string|nil
local function get_request_id_from_treesitter(bufnr, req_idx)
  local ok, parser = pcall(vim.treesitter.get_parser, bufnr, "toml")
  if not ok or not parser then
    return false, nil
  end
  local trees = parser:parse()
  if not trees or not trees[1] then
    return false, nil
  end

  local root = trees[1]:root()
  local cur_req_idx = -1
  for child in root:iter_children() do
    if child:type() == "table_array_element" and extract_ts_header_key(child, bufnr) == "request" then
      cur_req_idx = cur_req_idx + 1
      if cur_req_idx == req_idx then
        for sub in child:iter_children() do
          if sub:type() == "pair" then
            local key_name = nil
            local val_node = nil
            for pchild in sub:iter_children() do
              local pt = pchild:type()
              if not key_name and (pt == "bare_key" or pt == "quoted_key") then
                key_name = unquote_toml_key(vim.treesitter.get_node_text(pchild, bufnr))
              elseif pt ~= "=" and key_name then
                val_node = pchild
              end
            end
            if key_name == "id" and val_node then
              local parsed = decode_toml_string(vim.treesitter.get_node_text(val_node, bufnr))
              if parsed and parsed ~= "" then
                return true, parsed
              end
              return true, nil
            end
          end
        end
        return true, nil
      elseif cur_req_idx > req_idx then
        break
      end
    end
  end
  return true, nil
end

---@param text string
---@param pos integer
---@return integer
local function skip_ws_and_comments(text, pos)
  local len = #text
  while pos <= len do
    local ch = text:sub(pos, pos)
    if ch == " " or ch == "\t" or ch == "\r" or ch == "\n" then
      pos = pos + 1
    elseif ch == "#" then
      local nl = text:find("\n", pos, true)
      if not nl then
        return len + 1
      end
      pos = nl + 1
    else
      break
    end
  end
  return pos
end

---@param text string
---@param pos integer
---@return integer
local function skip_inline_ws(text, pos)
  local len = #text
  while pos <= len do
    local ch = text:sub(pos, pos)
    if ch == " " or ch == "\t" then
      pos = pos + 1
    else
      break
    end
  end
  return pos
end

---@param text string
---@param pos integer
---@return string|nil, integer
local function scan_toml_string_token(text, pos)
  if text:sub(pos, pos + 2) == '"""' then
    local start = pos + 3
    if text:sub(start, start + 1) == "\r\n" then
      start = start + 2
    elseif text:sub(start, start) == "\n" then
      start = start + 1
    end
    return decode_basic_escapes(text, start, true)
  elseif text:sub(pos, pos + 2) == "'''" then
    local start = pos + 3
    if text:sub(start, start + 1) == "\r\n" then
      start = start + 2
    elseif text:sub(start, start) == "\n" then
      start = start + 1
    end
    local end_idx = text:find("'''", start, true)
    if end_idx then
      local j = end_idx + 3
      local extra = 0
      local tail = ""
      while j <= #text and text:sub(j, j) == "'" and extra < 2 do
        tail = tail .. "'"
        j = j + 1
        extra = extra + 1
      end
      return text:sub(start, end_idx - 1) .. tail, j
    end
    return nil, #text + 1
  elseif text:sub(pos, pos) == '"' then
    return decode_basic_escapes(text, pos + 1, false)
  elseif text:sub(pos, pos) == "'" then
    local end_idx = text:find("'", pos + 1, true)
    if end_idx then
      return text:sub(pos + 1, end_idx - 1), end_idx + 1
    end
    local nl = text:find("\n", pos + 1, true)
    return nil, nl or (#text + 1)
  end
  return nil, pos
end

---@param text string
---@param pos integer
---@return string|nil, integer
local function scan_key_part(text, pos)
  pos = skip_inline_ws(text, pos)
  local ch = text:sub(pos, pos)
  if ch == '"' or ch == "'" then
    return scan_toml_string_token(text, pos)
  end
  local s, e = text:find("^[A-Za-z0-9_%-]+", pos)
  if s then
    return text:sub(s, e), e + 1
  end
  return nil, pos
end

---@param text string
---@param pos integer
---@return string|nil, integer
local function scan_dotted_key(text, pos)
  local parts = {}
  local part, next_pos = scan_key_part(text, pos)
  if not part then
    return nil, pos
  end
  table.insert(parts, part)
  pos = skip_inline_ws(text, next_pos)
  while text:sub(pos, pos) == "." do
    part, next_pos = scan_key_part(text, pos + 1)
    if not part then
      break
    end
    table.insert(parts, part)
    pos = skip_inline_ws(text, next_pos)
  end
  return table.concat(parts, "."), pos
end

---@param text string
---@param pos integer
---@return integer
local function skip_toml_value(text, pos)
  pos = skip_inline_ws(text, pos)
  local len = #text
  local depth = 0
  while pos <= len do
    local ch = text:sub(pos, pos)
    if ch == '"' or ch == "'" then
      local _, next_pos = scan_toml_string_token(text, pos)
      pos = next_pos
    elseif ch == "[" or ch == "{" then
      depth = depth + 1
      pos = pos + 1
    elseif ch == "]" or ch == "}" then
      if depth > 0 then
        depth = depth - 1
      end
      pos = pos + 1
      if depth == 0 then
        return pos
      end
    elseif ch == "#" then
      local nl = text:find("\n", pos, true)
      if not nl then
        return len + 1
      end
      if depth == 0 then
        return nl + 1
      end
      pos = nl + 1
    elseif (ch == "\n" or ch == "\r") and depth == 0 then
      return pos + 1
    else
      pos = pos + 1
    end
  end
  return len + 1
end

---@param text string
---@param req_idx integer
---@return string|nil
local function get_request_id_fallback(text, req_idx)
  local cur_req_idx = -1
  local in_target_request = false
  local pos = 1
  local len = #text

  while pos <= len do
    pos = skip_ws_and_comments(text, pos)
    if pos > len then
      break
    end

    if text:sub(pos, pos) == "[" then
      local is_array_table = text:sub(pos, pos + 1) == "[["
      pos = pos + (is_array_table and 2 or 1)
      local header_key
      header_key, pos = scan_dotted_key(text, pos)
      pos = skip_inline_ws(text, pos)
      local close_pat = is_array_table and "]]" or "]"
      local close_pos = text:find(close_pat, pos, true)
      if close_pos then
        pos = close_pos + #close_pat
      else
        local nl = text:find("\n", pos, true)
        pos = nl and (nl + 1) or (len + 1)
      end

      if is_array_table and header_key == "request" then
        cur_req_idx = cur_req_idx + 1
        if cur_req_idx == req_idx then
          in_target_request = true
        elseif in_target_request then
          break
        else
          in_target_request = false
        end
      else
        if in_target_request then
          break
        end
        in_target_request = false
      end
    else
      local key_name, after_key = scan_dotted_key(text, pos)
      after_key = skip_inline_ws(text, after_key)
      if key_name and text:sub(after_key, after_key) == "=" then
        local val_start = skip_inline_ws(text, after_key + 1)
        if in_target_request and key_name == "id" then
          local ch = text:sub(val_start, val_start)
          if ch == '"' or ch == "'" then
            local decoded, next_pos = scan_toml_string_token(text, val_start)
            if decoded and decoded ~= "" then
              return decoded
            end
            pos = next_pos
          else
            pos = skip_toml_value(text, val_start)
          end
        else
          pos = skip_toml_value(text, val_start)
        end
      else
        local nl = text:find("\n", pos, true)
        pos = nl and (nl + 1) or (len + 1)
      end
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

  local used_ts, ts_id = get_request_id_from_treesitter(bufnr, req_idx)
  if used_ts then
    return ts_id
  end

  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  return get_request_id_fallback(table.concat(lines, "\n"), req_idx)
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
    vim.notify("Saved responses can only be viewed in buffers opened from collection.json", vim.log.levels.WARN)
    return
  end

  local req_idx, ts_err = treesitter.get_request_index(bufnr)
  if req_idx == nil then
    vim.notify(ts_err or "Could not identify target request", vim.log.levels.WARN)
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
    vim.notify("Failed to fetch saved responses: " .. (err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  local ok, items = pcall(vim.json.decode, stdout)
  if not ok or type(items) ~= "table" then
    vim.notify("Failed to parse saved responses JSON", vim.log.levels.ERROR)
    return
  end

  if #items == 0 then
    vim.notify("No saved responses for this request", vim.log.levels.INFO)
    return
  end

  vim.ui.select(items, {
    prompt = "Select saved response:",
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

---@param _bufnr? integer
---@param name? string
function M.save_latest(_bufnr, name)
  local data = response._last_data
  if type(data) ~= "table" then
    vim.notify("No response available to save yet", vim.log.levels.WARN)
    return
  end

  local ctx = M._last_context and vim.deepcopy(M._last_context) or nil
  if not ctx or type(ctx.source_path) ~= "string" or ctx.source_path == "" or ctx.req_idx == nil then
    vim.notify("Responses can only be saved in buffers opened from collection.json", vim.log.levels.WARN)
    return
  end

  local payload = vim.json.encode(data)
  local default_name = data.status_text or ""

  local function perform_save(resp_name)
    local trimmed = vim.trim(resp_name or "")
    if trimmed == "" then
      return
    end
    local args = {
      "responses",
      "save",
      "--source",
      ctx.source_path,
      "--index",
      tostring(ctx.req_idx),
      "--name",
      trimmed,
    }
    if ctx.req_id and ctx.req_id ~= "" then
      table.insert(args, "--id")
      table.insert(args, ctx.req_id)
    end

    local stdout, err = cli.run_sync(args, payload)
    if err or not stdout then
      vim.notify("Failed to save response: " .. (err or "unknown error"), vim.log.levels.ERROR)
      return
    end

    vim.notify("Saved response: " .. trimmed, vim.log.levels.INFO)
    local ok_dec, decoded = pcall(vim.json.decode, stdout)
    if ok_dec and type(decoded) == "table" and type(decoded.warnings) == "table" and #decoded.warnings > 0 then
      local msgs = {}
      for _, w in ipairs(decoded.warnings) do
        if type(w) == "string" and w ~= "" then
          table.insert(msgs, w)
        end
      end
      if #msgs > 0 then
        vim.notify(table.concat(msgs, "\n"), vim.log.levels.WARN)
      end
    end
  end

  if type(name) == "string" and vim.trim(name) ~= "" then
    perform_save(name)
    return
  end

  vim.ui.input({
    prompt = "Response name to save: ",
    default = default_name,
  }, function(input)
    if input then
      perform_save(input)
    end
  end)
end

return M
