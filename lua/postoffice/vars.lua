local env = require("postoffice.env")

local M = {}

---@class PostofficeVarEntry
---@field name string
---@field value string
---@field scope "global"|"collection"|"folder"|"environment"|"dynamic"
---@field secret boolean
---@field enabled boolean
---@field folder_path? string

---@class PostofficeResolvedVar
---@field name string
---@field status "defined"|"disabled"|"undefined"|"dynamic"
---@field value string|nil
---@field display_value string
---@field scope string|nil
---@field secret boolean
---@field env_name string|nil

---@class PostofficeCompletionItem
---@field word string
---@field menu string
---@field info string
---@field kind string
---@field scope string
---@field secret boolean
---@field display_value string

---@class PostofficeCursorVar
---@field name string
---@field start_col integer 0-based inclusive
---@field end_col integer 0-based exclusive

local DYNAMIC_VARS = {
  {
    name = "$guid",
    description = "Dynamic variable: random UUID v4",
  },
  {
    name = "$randomUUID",
    description = "Dynamic variable: random UUID v4",
  },
  {
    name = "$timestamp",
    description = "Dynamic variable: current UNIX timestamp (seconds)",
  },
  {
    name = "$isoTimestamp",
    description = "Dynamic variable: current ISO 8601 UTC timestamp",
  },
  {
    name = "$randomInt",
    description = "Dynamic variable: random integer between 0 and 1000",
  },
  {
    name = "$randomEmail",
    description = "Dynamic variable: random email address",
  },
}

---@type table<string, { name: string, description: string }>
local DYNAMIC_VAR_MAP = {}
for _, dv in ipairs(DYNAMIC_VARS) do
  DYNAMIC_VAR_MAP[dv.name] = dv
end

local SCOPE_ORDER = {
  global = 1,
  collection = 2,
  folder = 3,
  environment = 4,
  dynamic = 5,
}

---@param val any
---@return string
local function to_value_string(val)
  if val == nil or val == vim.NIL then
    return ""
  end
  return tostring(val)
end

---@param val any
---@return string|nil
local function non_empty_string(val)
  if type(val) == "string" and val ~= "" then
    return val
  end
  return nil
end

---@param path string|nil
---@return string[]
local function split_folder_path(path)
  if type(path) ~= "string" or path == "" then
    return {}
  end
  local parts = {}
  local buf = {}
  local escaped = false
  for i = 1, #path do
    local ch = path:sub(i, i)
    if escaped then
      table.insert(buf, ch)
      escaped = false
    elseif ch == "\\" then
      escaped = true
    elseif ch == "/" then
      local seg = table.concat(buf)
      if seg ~= "" then
        table.insert(parts, seg)
      end
      buf = {}
    else
      table.insert(buf, ch)
    end
  end
  if escaped then
    table.insert(buf, "\\")
  end
  local tail = table.concat(buf)
  if tail ~= "" then
    table.insert(parts, tail)
  end
  return parts
end

---@param parts string[]
---@return string
local function join_folder_path(parts)
  local escaped = {}
  for _, p in ipairs(parts) do
    local s = p:gsub("\\", "\\\\"):gsub("/", "\\/")
    table.insert(escaped, s)
  end
  return table.concat(escaped, "/")
end

---@param cp integer
---@return string|nil
local function encode_utf8(cp)
  if cp < 0 or cp > 0x10FFFF or (cp >= 0xD800 and cp <= 0xDFFF) then
    return nil
  end
  if cp <= 0x7F then
    return string.char(cp)
  elseif cp <= 0x7FF then
    return string.char(0xC0 + math.floor(cp / 0x40), 0x80 + (cp % 0x40))
  elseif cp <= 0xFFFF then
    return string.char(
      0xE0 + math.floor(cp / 0x1000),
      0x80 + (math.floor(cp / 0x40) % 0x40),
      0x80 + (cp % 0x40)
    )
  else
    return string.char(
      0xF0 + math.floor(cp / 0x40000),
      0x80 + (math.floor(cp / 0x1000) % 0x40),
      0x80 + (math.floor(cp / 0x40) % 0x40),
      0x80 + (cp % 0x40)
    )
  end
end

local BASIC_ESCAPES = {
  ['"'] = '"',
  ["\\"] = "\\",
  b = "\b",
  t = "\t",
  n = "\n",
  f = "\f",
  r = "\r",
}

---TOML 基本文字列（"..." / """..."""）のエスケープシーケンスを単一パスでデコードする。
---@param raw string
---@param multiline? boolean true の場合は先頭改行除去および複数行基本文字列の行末バックスラッシュも処理する
---@return string
function M.decode_basic_string(raw, multiline)
  local s = raw
  if multiline then
    s = s:gsub("^\r?\n", "")
  end

  local out = {}
  local i = 1
  local n = #s
  while i <= n do
    local ch = s:sub(i, i)
    if ch == "\\" and i < n then
      local nxt = s:sub(i + 1, i + 1)
      local simple = BASIC_ESCAPES[nxt]
      if simple then
        table.insert(out, simple)
        i = i + 2
      elseif nxt == "u" and i + 5 <= n then
        local hex = s:sub(i + 2, i + 5)
        local cp = hex:match("^%x%x%x%x$") and tonumber(hex, 16) or nil
        local utf8_ch = cp and encode_utf8(cp) or nil
        if utf8_ch then
          table.insert(out, utf8_ch)
          i = i + 6
        else
          table.insert(out, ch)
          i = i + 1
        end
      elseif nxt == "U" and i + 9 <= n then
        local hex = s:sub(i + 2, i + 9)
        local cp = hex:match("^%x%x%x%x%x%x%x%x$") and tonumber(hex, 16) or nil
        local utf8_ch = cp and encode_utf8(cp) or nil
        if utf8_ch then
          table.insert(out, utf8_ch)
          i = i + 10
        else
          table.insert(out, ch)
          i = i + 1
        end
      elseif multiline then
        local _, ws_end = s:find("^[ \t]*\r?\n[ \t\r\n]*", i + 1)
        if ws_end then
          i = ws_end + 1
        else
          table.insert(out, ch)
          i = i + 1
        end
      else
        table.insert(out, ch)
        i = i + 1
      end
    else
      table.insert(out, ch)
      i = i + 1
    end
  end
  return table.concat(out)
end

---@param s string
---@param start_idx integer
---@return integer|nil close_idx
local function find_unescaped_quote(s, start_idx)
  local i = start_idx
  local n = #s
  while i <= n do
    local ch = s:sub(i, i)
    if ch == "\\" then
      i = i + 2
    elseif ch == '"' then
      return i
    else
      i = i + 1
    end
  end
  return nil
end

---@param s string
---@param start_idx integer
---@return integer|nil close_idx
local function find_unescaped_triple_dquote(s, start_idx)
  local i = start_idx
  local n = #s
  while i <= n do
    local ch = s:sub(i, i)
    if ch == "\\" then
      i = i + 2
    elseif s:sub(i, i + 2) == '"""' then
      return i
    else
      i = i + 1
    end
  end
  return nil
end

---@param s string
---@param start_idx integer
---@param delim "'''"|'"""'
---@return integer|nil content_end, integer|nil after_close
local function find_multiline_close(s, start_idx, delim)
  local pos
  if delim == "'''" then
    pos = s:find("'''", start_idx, true)
  else
    pos = find_unescaped_triple_dquote(s, start_idx)
  end
  if not pos then
    return nil, nil
  end
  local qch = delim:sub(1, 1)
  local j = pos + 3
  local n = #s
  while j <= n and s:sub(j, j) == qch do
    j = j + 1
  end
  if j - pos <= 5 then
    return j - 4, j
  end
  return pos - 1, pos + 3
end

---@param s string
---@param pattern string
---@return boolean
local function valid_digit_group(s, pattern)
  return s ~= "" and s:match(pattern) ~= nil and not s:find("_$") and not s:find("__")
end

---@param s string
---@return boolean
local function valid_dec_int_part(s)
  if s == "0" then
    return true
  end
  return valid_digit_group(s, "^[1-9][0-9_]*$")
end

---@param num number
---@return string
local function format_toml_number(num)
  if num == 0 then
    return "0"
  end
  if num == math.floor(num) and math.abs(num) < 9007199254740992 then
    return string.format("%.0f", num)
  end
  return tostring(num)
end

---TOML 数値リテラル（基数表記・アンダースコア・指数表記）を解析し、CLI の ExtractString と整合する文字列へ正規化する。
---@param raw string
---@return string|nil
local function parse_toml_number(raw)
  if raw == "" then
    return nil
  end

  local hex = raw:match("^0x(.+)$")
  if hex then
    if valid_digit_group(hex, "^[0-9a-fA-F][0-9a-fA-F_]*$") then
      local num = tonumber((hex:gsub("_", "")), 16)
      if num then
        return format_toml_number(num)
      end
    end
    return nil
  end

  local oct = raw:match("^0o(.+)$")
  if oct then
    if valid_digit_group(oct, "^[0-7][0-7_]*$") then
      local num = tonumber((oct:gsub("_", "")), 8)
      if num then
        return format_toml_number(num)
      end
    end
    return nil
  end

  local bin = raw:match("^0b(.+)$")
  if bin then
    if valid_digit_group(bin, "^[01][01_]*$") then
      local num = tonumber((bin:gsub("_", "")), 2)
      if num then
        return format_toml_number(num)
      end
    end
    return nil
  end

  local _, rest = raw:match("^([+-]?)(.+)$")
  if not rest then
    return nil
  end

  if valid_dec_int_part(rest) then
    local num = tonumber((raw:gsub("_", "")))
    return num and format_toml_number(num) or nil
  end

  local mantissa, exp_digits
  local m, _, e = rest:match("^([^eE]+)[eE]([+-]?)(.+)$")
  if m then
    mantissa = m
    exp_digits = e
  else
    mantissa = rest
  end

  if exp_digits and not valid_digit_group(exp_digits, "^[0-9][0-9_]*$") then
    return nil
  end

  if mantissa:find(".", 1, true) then
    local int_part, frac_part = mantissa:match("^([^%.]+)%.([^%.]+)$")
    if not int_part or not valid_dec_int_part(int_part) or not valid_digit_group(frac_part, "^[0-9][0-9_]*$") then
      return nil
    end
  elseif not exp_digits or not valid_dec_int_part(mantissa) then
    return nil
  end

  local num = tonumber((raw:gsub("_", "")))
  if not num or num ~= num then
    return nil
  end
  return format_toml_number(num)
end

---@param s string
---@return string|nil key, integer|nil next_idx
local function parse_toml_key(s)
  local trimmed = s:match("^%s*(.*)$")
  local lead_offset = #s - #trimmed
  if trimmed == "" then
    return nil, nil
  end
  local first = trimmed:sub(1, 1)
  if first == '"' then
    local close_idx = find_unescaped_quote(trimmed, 2)
    if not close_idx then
      return nil, nil
    end
    local key = M.decode_basic_string(trimmed:sub(2, close_idx - 1), false)
    return key, lead_offset + close_idx + 1
  elseif first == "'" then
    local close_idx = trimmed:find("'", 2, true)
    if not close_idx then
      return nil, nil
    end
    local key = trimmed:sub(2, close_idx - 1)
    return key, lead_offset + close_idx + 1
  else
    local key, rest_idx = trimmed:match("^([A-Za-z0-9_%-]+)()")
    if not key then
      return nil, nil
    end
    return key, lead_offset + rest_idx
  end
end

---@param line string
---@return string|nil key, string|nil val, string|nil multiline_delim, string|nil multiline_first_line
local function parse_toml_kv_line(line)
  local key, next_idx = parse_toml_key(line)
  if not key or not next_idx then
    return nil, nil, nil, nil
  end
  local after_key = line:sub(next_idx)
  local rhs = after_key:match("^%s*=%s*(.*)$")
  if not rhs or rhs == "" then
    return nil, nil, nil, nil
  end

  if vim.startswith(rhs, "'''") then
    local content_end, after_close = find_multiline_close(rhs, 4, "'''")
    if content_end and after_close then
      local trail = vim.trim(rhs:sub(after_close))
      if trail ~= "" and not vim.startswith(trail, "#") then
        return nil, nil, nil, nil
      end
      local inner = rhs:sub(4, content_end):gsub("^\r?\n", "")
      return key, inner, nil, nil
    end
    return key, nil, "'''", rhs:sub(4)
  elseif vim.startswith(rhs, '"""') then
    local content_end, after_close = find_multiline_close(rhs, 4, '"""')
    if content_end and after_close then
      local trail = vim.trim(rhs:sub(after_close))
      if trail ~= "" and not vim.startswith(trail, "#") then
        return nil, nil, nil, nil
      end
      return key, M.decode_basic_string(rhs:sub(4, content_end), true), nil, nil
    end
    return key, nil, '"""', rhs:sub(4)
  elseif vim.startswith(rhs, '"') then
    local close_idx = find_unescaped_quote(rhs, 2)
    if not close_idx then
      return nil, nil, nil, nil
    end
    local trail = vim.trim(rhs:sub(close_idx + 1))
    if trail ~= "" and not vim.startswith(trail, "#") then
      return nil, nil, nil, nil
    end
    return key, M.decode_basic_string(rhs:sub(2, close_idx - 1), false), nil, nil
  elseif vim.startswith(rhs, "'") then
    local close_idx = rhs:find("'", 2, true)
    if not close_idx then
      return nil, nil, nil, nil
    end
    local trail = vim.trim(rhs:sub(close_idx + 1))
    if trail ~= "" and not vim.startswith(trail, "#") then
      return nil, nil, nil, nil
    end
    return key, rhs:sub(2, close_idx - 1), nil, nil
  else
    local bare_val = vim.trim(rhs:gsub("#.*$", ""))
    if bare_val == "true" or bare_val == "false" then
      return key, bare_val, nil, nil
    end
    local num_val = parse_toml_number(bare_val)
    if num_val ~= nil then
      return key, num_val, nil, nil
    end
    return nil, nil, nil, nil
  end
end

---@param header string
---@return string|nil
local function normalize_toml_header(header)
  local segments = {}
  local i = 1
  local n = #header
  while i <= n do
    while i <= n and header:sub(i, i):match("%s") do
      i = i + 1
    end
    if i > n then
      break
    end
    local ch = header:sub(i, i)
    local seg
    if ch == '"' then
      local j = i + 1
      local buf = {}
      while j <= n do
        local c = header:sub(j, j)
        if c == "\\" and j < n then
          table.insert(buf, header:sub(j, j + 1))
          j = j + 2
        elseif c == '"' then
          break
        else
          table.insert(buf, c)
          j = j + 1
        end
      end
      if j > n then
        return nil
      end
      seg = M.decode_basic_string(table.concat(buf), false)
      i = j + 1
    elseif ch == "'" then
      local close_idx = header:find("'", i + 1, true)
      if not close_idx then
        return nil
      end
      seg = header:sub(i + 1, close_idx - 1)
      i = close_idx + 1
    else
      local start_idx = i
      while i <= n do
        local c = header:sub(i, i)
        if c == "." or c:match("%s") then
          break
        end
        i = i + 1
      end
      seg = header:sub(start_idx, i - 1)
      if seg == "" then
        return nil
      end
    end
    table.insert(segments, seg)
    while i <= n and header:sub(i, i):match("%s") do
      i = i + 1
    end
    if i <= n then
      if header:sub(i, i) ~= "." then
        return nil
      end
      i = i + 1
    end
  end
  if #segments == 0 then
    return nil
  end
  return table.concat(segments, ".")
end

---@param trimmed string
---@return string|nil kind ("array"|"table"), string|nil header
local function parse_toml_header(trimmed)
  if vim.startswith(trimmed, "[[") then
    local header = trimmed:match("^%[%[(.-)%]%]%s*$") or trimmed:match("^%[%[(.-)%]%]%s*#")
    if header then
      local target = vim.trim(header)
      if target ~= "" and not target:find("[%[%]]") then
        local normalized = normalize_toml_header(target)
        return normalized and "array" or nil, normalized
      end
    end
    return nil, nil
  elseif vim.startswith(trimmed, "[") then
    local header = trimmed:match("^%[(.-)%]%s*$") or trimmed:match("^%[(.-)%]%s*#")
    if header then
      local target = vim.trim(header)
      if target ~= "" and not target:find("[%[%]]") then
        local normalized = normalize_toml_header(target)
        return normalized and "table" or nil, normalized
      end
    end
    return nil, nil
  end
  return nil, nil
end

---@param lines string[]
---@return table
function M.parse_toml_document(lines)
  local doc = {
    collection_vars = {},
    collection_disabled = {},
    folders = {},
    requests = {},
    has_collection = false,
  }

  local current_section = ""
  local current_folder = nil
  local current_request = nil
  local pending_multiline = nil
  local line_count = #lines

  local function close_active_folder(row0)
    if current_folder and current_folder.end_row == nil then
      current_folder.end_row = row0
    end
  end

  local function close_active_request(row0)
    if current_request and current_request.end_row == nil then
      current_request.end_row = row0
    end
  end

  local function apply_kv(section, folder_obj, request_obj, k, v)
    if section == "collection.variables" then
      doc.collection_vars[k] = v
      doc.collection_disabled[k] = nil
    elseif section == "folder" and folder_obj then
      if k == "path" then
        folder_obj.path = v
      elseif k == "name" then
        folder_obj.name = v
      end
    elseif section == "folder.variables" and folder_obj then
      folder_obj.variables[k] = v
      folder_obj.disabled[k] = nil
    elseif section == "request" and request_obj then
      if k == "name" then
        request_obj.name = v
      elseif k == "method" then
        request_obj.method = v ~= "" and v:upper() or "GET"
      elseif k == "folder" then
        request_obj.folder = v
      elseif k == "url" then
        request_obj.url = v
      end
    elseif section == "request.path_variables" and request_obj then
      request_obj.path_variables[k] = v
      request_obj.path_variables_disabled[k] = nil
    end
  end

  for idx, raw_line in ipairs(lines) do
    local row0 = idx - 1
    local line = raw_line:gsub("\r$", "")

    if pending_multiline then
      local content_end, after_close = find_multiline_close(line, 1, pending_multiline.delim)
      if content_end and after_close then
        table.insert(pending_multiline.lines, line:sub(1, content_end))
        local trail = vim.trim(line:sub(after_close))
        if trail == "" or vim.startswith(trail, "#") then
          local raw = table.concat(pending_multiline.lines, "\n")
          local val
          if pending_multiline.delim == '"""' then
            val = M.decode_basic_string(raw, true)
          else
            val = raw:gsub("^\r?\n", "")
          end
          apply_kv(
            pending_multiline.section,
            pending_multiline.folder,
            pending_multiline.request,
            pending_multiline.key,
            val
          )
        end
        pending_multiline = nil
      else
        table.insert(pending_multiline.lines, line)
      end
    else
      local trimmed = vim.trim(line)
      if trimmed == "" then
        -- 空行はスキップ
      elseif vim.startswith(trimmed, "#") then
        local comment_body = vim.trim(trimmed:sub(2))
        if comment_body ~= "" then
          if current_section == "collection.variables" then
            local k, v, ml = parse_toml_kv_line(comment_body)
            if k and v ~= nil and not ml then
              if doc.collection_vars[k] == nil then
                doc.collection_disabled[k] = v
              end
            end
          elseif current_section == "folder.variables" and current_folder then
            local k, v, ml = parse_toml_kv_line(comment_body)
            if k and v ~= nil and not ml then
              if current_folder.variables[k] == nil then
                current_folder.disabled[k] = v
              end
            end
          elseif current_section == "request.path_variables" and current_request then
            local k, v, ml = parse_toml_kv_line(comment_body)
            if k and v ~= nil and not ml then
              if current_request.path_variables[k] == nil then
                current_request.path_variables_disabled[k] = v
              end
            end
          end
        end
      else
        local header_kind, header_name = parse_toml_header(trimmed)
        if header_kind == "array" then
          if header_name == "folder" then
            close_active_request(row0)
            close_active_folder(row0)
            current_request = nil
            current_folder = {
              path = "",
              name = "",
              start_row = row0,
              end_row = nil,
              variables = {},
              disabled = {},
            }
            table.insert(doc.folders, current_folder)
            current_section = "folder"
          elseif header_name == "request" then
            close_active_folder(row0)
            close_active_request(row0)
            current_folder = nil
            current_request = {
              index = #doc.requests,
              row = idx, -- 1-based
              start_row = row0,
              end_row = nil,
              name = "",
              method = "GET",
              folder = "",
              url = "",
              path_variables = {},
              path_variables_disabled = {},
            }
            table.insert(doc.requests, current_request)
            current_section = "request"
          elseif current_request and vim.startswith(header_name, "request.") then
            -- [[request.body.fields]] 等は現在の [[request]] ブロックを継続
            current_section = header_name
          else
            close_active_folder(row0)
            close_active_request(row0)
            current_folder = nil
            current_request = nil
            current_section = header_name or ""
          end
        elseif header_kind == "table" then
          if header_name == "collection.variables" then
            close_active_folder(row0)
            close_active_request(row0)
            current_folder = nil
            current_request = nil
            current_section = "collection.variables"
            doc.has_collection = true
          elseif header_name == "collection" or vim.startswith(header_name, "collection.") then
            close_active_folder(row0)
            close_active_request(row0)
            current_folder = nil
            current_request = nil
            current_section = header_name
            doc.has_collection = true
          elseif header_name == "folder.variables" and current_folder then
            current_section = "folder.variables"
          elseif vim.startswith(header_name, "folder.") and current_folder then
            current_section = header_name
          elseif current_request and vim.startswith(header_name, "request.") then
            current_section = header_name
          else
            close_active_folder(row0)
            close_active_request(row0)
            current_folder = nil
            current_request = nil
            current_section = header_name or ""
          end
        else
          local k, v, ml, ml_first = parse_toml_kv_line(line)
          if ml and k then
            pending_multiline = {
              key = k,
              delim = ml,
              lines = { ml_first or "" },
              section = current_section,
              folder = current_folder,
              request = current_request,
            }
          elseif k and v ~= nil then
            apply_kv(current_section, current_folder, current_request, k, v)
          end
        end
      end
    end
  end

  close_active_folder(line_count)
  close_active_request(line_count)

  return doc
end

---バッファ内に有効な `[[request]]` テーブル配列ヘッダが存在するか判定する（複数行文字列内は無視）。
---@param bufnr? integer
---@return boolean
function M.has_request_table(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  if not vim.api.nvim_buf_is_valid(target) then
    return false
  end
  local lines = vim.api.nvim_buf_get_lines(target, 0, -1, false)
  local doc = M.parse_toml_document(lines)
  return #doc.requests > 0
end

---バッファ内に有効な `[collection]`（または `[collection.*]`）、`[[folder]]`、`[[request]]` セクションが存在するか判定する（複数行文字列内は無視）。
---@param bufnr? integer
---@return boolean
function M.has_postoffice_sections(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  if not vim.api.nvim_buf_is_valid(target) then
    return false
  end
  local lines = vim.api.nvim_buf_get_lines(target, 0, -1, false)
  local doc = M.parse_toml_document(lines)
  return doc.has_collection or #doc.folders > 0 or #doc.requests > 0
end

---@param path string|nil
---@return string|nil
local function local_override_path(path)
  if type(path) ~= "string" or path == "" then
    return nil
  end
  if vim.endswith(path, ".json") and not vim.endswith(path, ".local.json") then
    return path:sub(1, -6) .. ".local.json"
  end
  return nil
end

---@param path string
---@return table|nil
local function read_json_file(path)
  local ok_read, lines = pcall(vim.fn.readfile, path)
  if not ok_read or type(lines) ~= "table" then
    return nil
  end
  local ok_json, parsed = pcall(vim.json.decode, table.concat(lines, "\n"))
  if not ok_json or type(parsed) ~= "table" then
    return nil
  end
  return parsed
end

---@param parsed table
---@return string|nil name, table[] values
local function extract_env_payload(parsed)
  local name = non_empty_string(parsed.name)
  local values = type(parsed.values) == "table" and parsed.values or nil

  if type(parsed.environment) == "table" then
    name = non_empty_string(parsed.environment.name) or name
    if type(parsed.environment.values) == "table" then
      values = parsed.environment.values
    end
  elseif type(parsed.globals) == "table" then
    name = non_empty_string(parsed.globals.name) or name
    if type(parsed.globals.values) == "table" then
      values = parsed.globals.values
    end
  end

  return name, values or {}
end

---@param path string|nil
---@param apply_local boolean
---@return { name: string|nil, active: table<string, table>, disabled: table<string, table> }|nil
local function load_env_file(path, apply_local)
  if type(path) ~= "string" or path == "" then
    return nil
  end
  local parsed = read_json_file(path)
  if not parsed then
    return nil
  end

  local env_name, base_values = extract_env_payload(parsed)
  if not env_name then
    env_name = vim.fn.fnamemodify(path, ":t")
  end

  local active = {}
  local disabled = {}

  for _, entry in ipairs(base_values) do
    if type(entry) == "table" then
      local key = non_empty_string(entry.key)
      if key then
        local val = to_value_string(entry.value)
        local is_secret = entry.type == "secret"
        local is_enabled = entry.enabled ~= false
        if is_enabled then
          active[key] = {
            name = key,
            value = val,
            secret = is_secret,
            enabled = true,
          }
          disabled[key] = nil
        else
          if not active[key] then
            disabled[key] = {
              name = key,
              value = val,
              secret = is_secret,
              enabled = false,
            }
          end
        end
      end
    end
  end

  local override_path = apply_local and local_override_path(path) or nil
  if override_path and vim.uv.fs_stat(override_path) then
    local override_parsed = read_json_file(override_path)
    if override_parsed then
      local _, override_values = extract_env_payload(override_parsed)
      local override_last = {}
      local override_keys = {}
      for _, entry in ipairs(override_values) do
        if type(entry) == "table" then
          local key = non_empty_string(entry.key)
          if key then
            if override_last[key] == nil then
              table.insert(override_keys, key)
            end
            override_last[key] = {
              name = key,
              value = to_value_string(entry.value),
              secret = entry.type == "secret",
              enabled = entry.enabled ~= false,
            }
          end
        end
      end

      for _, key in ipairs(override_keys) do
        local ov = override_last[key]
        local base_secret = (active[key] and active[key].secret) or (disabled[key] and disabled[key].secret) or false
        local is_secret = ov.secret or base_secret
        if not ov.enabled then
          active[key] = nil
          disabled[key] = {
            name = key,
            value = ov.value,
            secret = is_secret,
            enabled = false,
          }
        else
          disabled[key] = nil
          active[key] = {
            name = key,
            value = ov.value,
            secret = is_secret,
            enabled = true,
          }
        end
      end
    end
  end

  return {
    name = env_name,
    active = active,
    disabled = disabled,
  }
end

---@param bufnr integer
---@param default_row? integer
---@return integer
local function resolve_row(bufnr, default_row)
  if type(default_row) == "number" then
    return default_row
  end
  if bufnr == vim.api.nvim_get_current_buf() then
    local ok, cursor = pcall(vim.api.nvim_win_get_cursor, 0)
    if ok and cursor then
      return cursor[1] - 1
    end
  end
  return 0
end

---@param doc table
---@param globals_data table|nil
---@param env_data table|nil
---@param env_path string|nil
---@param globals_path string|nil
---@param row integer 0-based
---@return table
local function build_context_from_loaded(doc, globals_data, env_data, env_path, globals_path, row)
  local active_req = nil
  for _, req in ipairs(doc.requests) do
    if row >= req.start_row and row < req.end_row then
      active_req = req
      break
    end
  end

  local target_folder_path = nil
  if active_req and active_req.folder ~= "" then
    target_folder_path = active_req.folder
  else
    for _, f in ipairs(doc.folders) do
      if row >= f.start_row and row < f.end_row then
        local fp = f.path ~= "" and f.path or f.name
        if fp ~= "" then
          target_folder_path = fp
        end
        break
      end
    end
  end

  local folder_by_path = {}
  for _, f in ipairs(doc.folders) do
    local fp = f.path ~= "" and f.path or f.name
    if fp ~= "" then
      folder_by_path[fp] = f
    end
  end

  local active = {}
  local disabled = {}

  -- 1. Global (lowest precedence)
  if globals_data then
    for k, entry in pairs(globals_data.active) do
      active[k] = {
        name = k,
        value = entry.value,
        scope = "global",
        secret = entry.secret,
        enabled = true,
      }
    end
    for k, entry in pairs(globals_data.disabled) do
      disabled[k] = {
        name = k,
        value = entry.value,
        scope = "global",
        secret = entry.secret,
        enabled = false,
      }
    end
  end

  -- 2. Collection
  for k, v in pairs(doc.collection_vars) do
    active[k] = {
      name = k,
      value = v,
      scope = "collection",
      secret = false,
      enabled = true,
    }
  end
  for k, v in pairs(doc.collection_disabled) do
    disabled[k] = {
      name = k,
      value = v,
      scope = "collection",
      secret = false,
      enabled = false,
    }
  end

  -- 3. Folder (outer -> inner)
  if target_folder_path then
    local parts = split_folder_path(target_folder_path)
    for i = 1, #parts do
      local prefix_parts = {}
      for j = 1, i do
        prefix_parts[j] = parts[j]
      end
      local prefix_path = join_folder_path(prefix_parts)
      local f = folder_by_path[prefix_path]
      if f then
        for k, v in pairs(f.variables) do
          active[k] = {
            name = k,
            value = v,
            scope = "folder",
            secret = false,
            enabled = true,
            folder_path = prefix_path,
          }
        end
        for k, v in pairs(f.disabled) do
          disabled[k] = {
            name = k,
            value = v,
            scope = "folder",
            secret = false,
            enabled = false,
            folder_path = prefix_path,
          }
        end
      end
    end
  end

  -- 4. Environment (highest precedence)
  local env_name = nil
  if env_data then
    env_name = env_data.name
    for k, entry in pairs(env_data.active) do
      active[k] = {
        name = k,
        value = entry.value,
        scope = "environment",
        secret = entry.secret,
        enabled = true,
      }
    end
    for k, entry in pairs(env_data.disabled) do
      disabled[k] = {
        name = k,
        value = entry.value,
        scope = "environment",
        secret = entry.secret,
        enabled = false,
      }
    end
  end

  local active_list = {}
  for _, entry in pairs(active) do
    table.insert(active_list, entry)
  end
  table.sort(active_list, function(a, b)
    if a.name ~= b.name then
      return a.name < b.name
    end
    return (SCOPE_ORDER[a.scope] or 99) < (SCOPE_ORDER[b.scope] or 99)
  end)

  return {
    row = row,
    request = active_req,
    folder_path = target_folder_path,
    env_name = env_name,
    env_path = env_path,
    globals_path = globals_path,
    active = active,
    disabled = disabled,
    vars = active_list,
  }
end

---@param ctx table
---@param name string
---@return PostofficeResolvedVar
local function resolve_var_in_context(ctx, name)
  local active_entry = ctx.active[name]
  if active_entry then
    local display_val = active_entry.secret and "********" or active_entry.value
    return {
      name = name,
      status = "defined",
      value = active_entry.value,
      display_value = display_val,
      scope = active_entry.scope,
      secret = active_entry.secret,
      env_name = ctx.env_name,
    }
  end

  local disabled_entry = ctx.disabled[name]
  if disabled_entry then
    local display_val = disabled_entry.secret and "********" or disabled_entry.value
    return {
      name = name,
      status = "disabled",
      value = disabled_entry.value,
      display_value = display_val,
      scope = disabled_entry.scope,
      secret = disabled_entry.secret,
      env_name = ctx.env_name,
    }
  end

  local dyn = DYNAMIC_VAR_MAP[name]
  if dyn then
    return {
      name = name,
      status = "dynamic",
      value = nil,
      display_value = dyn.description,
      scope = "dynamic",
      secret = false,
      env_name = ctx.env_name,
    }
  end

  return {
    name = name,
    status = "undefined",
    value = nil,
    display_value = "",
    scope = nil,
    secret = false,
    env_name = ctx.env_name,
  }
end

---バッファの1回の走査用に TOML/Env/Globals をまとめて読み込んだ評価器を生成する。
---@param bufnr integer
---@return { resolve: fun(name: string, row?: integer): PostofficeResolvedVar }
function M.new_evaluator(bufnr)
  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local doc = M.parse_toml_document(lines)
  local globals_path = env.find_globals(bufnr)
  local env_path = env.get_active_env(bufnr)
  local globals_data = load_env_file(globals_path, true)
  local env_data = load_env_file(env_path, true)
  local ctx_cache = {}

  return {
    resolve = function(name, row)
      local r = resolve_row(bufnr, row)
      local cache_key = -1
      for _, req in ipairs(doc.requests) do
        if r >= req.start_row and r < req.end_row then
          cache_key = req.index
          break
        end
      end
      local ctx = ctx_cache[cache_key]
      if not ctx then
        ctx = build_context_from_loaded(doc, globals_data, env_data, env_path, globals_path, r)
        if cache_key >= 0 then
          ctx_cache[cache_key] = ctx
        end
      end
      return resolve_var_in_context(ctx, name)
    end,
  }
end

---指定バッファ・0-based 行の変数コンテキスト（スコープ解決済みマップと変数一覧）を返す。
---@param bufnr integer
---@param row? integer 0-based row
---@return table
function M.collect_context(bufnr, row)
  local r = resolve_row(bufnr, row)
  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local doc = M.parse_toml_document(lines)
  local globals_path = env.find_globals(bufnr)
  local env_path = env.get_active_env(bufnr)
  local globals_data = load_env_file(globals_path, true)
  local env_data = load_env_file(env_path, true)
  return build_context_from_loaded(doc, globals_data, env_data, env_path, globals_path, r)
end

---変数名をスコープ優先順位（Global < Collection < Folder(外->内) < Environment）と動的変数で解決する。
---@param bufnr integer
---@param name string
---@param row? integer 0-based row
---@return PostofficeResolvedVar
function M.resolve_var(bufnr, name, row)
  local ctx = M.collect_context(bufnr, row)
  return resolve_var_in_context(ctx, name)
end

---補完候補一覧（有効変数 + 動的変数、重複排除済み、シークレット平文非露出）を返す。
---@param bufnr integer
---@param row? integer 0-based row
---@return PostofficeCompletionItem[]
function M.list_completions(bufnr, row)
  local ctx = M.collect_context(bufnr, row)
  local items = {}
  local seen = {}

  for _, entry in ipairs(ctx.vars) do
    if not seen[entry.name] then
      seen[entry.name] = true
      local display_val = entry.secret and "********" or entry.value
      table.insert(items, {
        word = entry.name,
        menu = "[" .. entry.scope .. "]",
        info = display_val,
        kind = "v",
        scope = entry.scope,
        secret = entry.secret,
        display_value = display_val,
      })
    end
  end

  for _, dv in ipairs(DYNAMIC_VARS) do
    if not seen[dv.name] then
      seen[dv.name] = true
      table.insert(items, {
        word = dv.name,
        menu = "[dynamic]",
        info = dv.description,
        kind = "v",
        scope = "dynamic",
        secret = false,
        display_value = dv.description,
      })
    end
  end

  return items
end

---カーソル位置（0-based row, 0-based col）の `{{var_name}}` を検出して返す。
---@param bufnr integer
---@param row? integer 0-based row
---@param col? integer 0-based byte col
---@return PostofficeCursorVar|nil
function M.get_var_under_cursor(bufnr, row, col)
  local r = row
  local c = col
  if type(r) ~= "number" or type(c) ~= "number" then
    local ok, cursor = pcall(vim.api.nvim_win_get_cursor, 0)
    if not ok or not cursor then
      return nil
    end
    r = type(r) == "number" and r or (cursor[1] - 1)
    c = type(c) == "number" and c or cursor[2]
  end

  local lines = vim.api.nvim_buf_get_lines(bufnr, r, r + 1, false)
  local line = lines[1]
  if not line then
    return nil
  end

  local pos = 1
  while pos <= #line do
    local s, e, inner = line:find("{{([^{}]+)}}", pos)
    if not s then
      break
    end
    local start_col = s - 1 -- 0-based inclusive
    local end_col = e -- 0-based exclusive
    local name = vim.trim(inner)
    if name ~= "" and c >= start_col and c < end_col then
      return {
        name = name,
        start_col = start_col,
        end_col = end_col,
      }
    end
    pos = e + 1
  end

  return nil
end

return M
