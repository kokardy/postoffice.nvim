local vars = require("postoffice.vars")

local M = {}

---@class PostofficeRequestItem
---@field index integer 0-based request index
---@field row integer 1-based line number
---@field name string
---@field method string
---@field folder string
---@field url string

---@param raw string
---@return string
local function unquote_toml_string(raw)
  local s = vim.trim(raw)
  if #s >= 6 and vim.startswith(s, '"""') and vim.endswith(s, '"""') then
    local inner = s:sub(4, -4)
    inner = inner:gsub("^\r?\n", "")
    return (inner:gsub('\\"', '"'):gsub("\\\\", "\\"):gsub("\\n", "\n"):gsub("\\r", "\r"):gsub("\\t", "\t"))
  elseif #s >= 6 and vim.startswith(s, "'''") and vim.endswith(s, "'''") then
    local inner = s:sub(4, -4)
    return (inner:gsub("^\r?\n", ""))
  elseif #s >= 2 and vim.startswith(s, '"') and vim.endswith(s, '"') then
    local inner = s:sub(2, -2)
    return (inner:gsub('\\"', '"'):gsub("\\\\", "\\"):gsub("\\n", "\n"):gsub("\\r", "\r"):gsub("\\t", "\t"))
  elseif #s >= 2 and vim.startswith(s, "'") and vim.endswith(s, "'") then
    return s:sub(2, -2)
  end
  return s
end

---@param node TSNode
---@param bufnr integer
---@return string|nil
local function extract_header_key(node, bufnr)
  for child in node:iter_children() do
    local t = child:type()
    if t == "bare_key" or t == "quoted_key" then
      return unquote_toml_string(vim.treesitter.get_node_text(child, bufnr))
    elseif t == "dotted_key" then
      return vim.treesitter.get_node_text(child, bufnr):gsub("%s+", "")
    end
  end
  return nil
end

---@param bufnr integer
---@return PostofficeRequestItem[]|nil
local function list_requests_treesitter(bufnr)
  local ok, parser = pcall(vim.treesitter.get_parser, bufnr, "toml")
  if not ok or not parser then
    return nil
  end
  local trees = parser:parse()
  if not trees or not trees[1] then
    return nil
  end

  local root = trees[1]:root()
  local items = {}

  for child in root:iter_children() do
    if child:type() == "table_array_element" then
      local header_key = extract_header_key(child, bufnr)
      if header_key == "request" then
        local sr = child:range()
        local item = {
          index = #items,
          row = sr + 1,
          name = "",
          method = "GET",
          folder = "",
          url = "",
        }
        for sub in child:iter_children() do
          if sub:type() == "pair" then
            local k_text = nil
            local v_text = nil
            for part in sub:iter_children() do
              local pt = part:type()
              if (pt == "bare_key" or pt == "quoted_key") and not k_text then
                k_text = unquote_toml_string(vim.treesitter.get_node_text(part, bufnr))
              elseif pt ~= "=" and k_text and not v_text then
                v_text = unquote_toml_string(vim.treesitter.get_node_text(part, bufnr))
              end
            end
            if k_text and v_text ~= nil then
              if k_text == "name" then
                item.name = v_text
              elseif k_text == "method" then
                item.method = v_text ~= "" and v_text:upper() or "GET"
              elseif k_text == "folder" then
                item.folder = v_text
              elseif k_text == "url" then
                item.url = v_text
              end
            end
          end
        end
        table.insert(items, item)
      end
    end
  end

  return items
end

---@param bufnr integer
---@return PostofficeRequestItem[]
local function list_requests_fallback(bufnr)
  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local doc = vars.parse_toml_document(lines)
  local items = {}
  for _, req in ipairs(doc.requests) do
    table.insert(items, {
      index = req.index,
      row = req.row,
      name = req.name or "",
      method = (req.method and req.method ~= "") and req.method:upper() or "GET",
      folder = req.folder or "",
      url = req.url or "",
    })
  end
  return items
end

---バッファ内のすべての `[[request]]` 一覧を取得する。
---@param bufnr? integer
---@return PostofficeRequestItem[]
function M.list_requests(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  if not vim.api.nvim_buf_is_valid(target) then
    return {}
  end

  local ts_items = list_requests_treesitter(target)
  if ts_items then
    return ts_items
  end

  return list_requests_fallback(target)
end

---@param item PostofficeRequestItem
---@return string
local function format_request_item(item)
  local method = (item.method and item.method ~= "") and item.method:upper() or "GET"
  local title
  if item.folder ~= "" and item.name ~= "" then
    title = item.folder .. " / " .. item.name
  elseif item.folder ~= "" then
    title = item.folder .. " / (unnamed)"
  elseif item.name ~= "" then
    title = item.name
  else
    title = "(unnamed)"
  end
  local url = item.url ~= "" and item.url or "(no url)"
  return string.format("[%s] %s - %s", method, title, url)
end

---リクエスト一覧ピッカーを開き、選択した `[[request]]` の行へカーソルを移動する。
---@param bufnr? integer
function M.open(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  local items = M.list_requests(target)
  if #items == 0 then
    vim.notify("バッファ内に `[[request]]` が定義されていません", vim.log.levels.WARN)
    return
  end

  local target_win = vim.api.nvim_get_current_win()
  if not vim.api.nvim_win_is_valid(target_win) or vim.api.nvim_win_get_buf(target_win) ~= target then
    local winid = vim.fn.bufwinid(target)
    target_win = winid ~= -1 and winid or nil
  end

  vim.ui.select(items, {
    prompt = "Postoffice Request を選択:",
    format_item = format_request_item,
  }, function(choice)
    if not choice then
      return
    end
    local win = (target_win and vim.api.nvim_win_is_valid(target_win) and vim.api.nvim_win_get_buf(target_win) == target)
        and target_win
      or vim.fn.bufwinid(target)
    if win and win ~= -1 and vim.api.nvim_win_is_valid(win) then
      vim.api.nvim_win_set_cursor(win, { choice.row, 0 })
    end
  end)
end

return M
