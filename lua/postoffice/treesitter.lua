local M = {}

---@param raw string
---@return string
local function unquote_toml_key(raw)
  local s = vim.trim(raw)
  if #s >= 2 then
    local first = s:sub(1, 1)
    local last = s:sub(-1)
    if (first == '"' and last == '"') or (first == "'" and last == "'") then
      return s:sub(2, -2)
    end
  end
  return s
end

---@param node TSNode
---@param bufnr integer
---@return string|nil
local function extract_table_header_key(node, bufnr)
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
---@param cursor_row? integer 0-based row
---@return integer|nil, string|nil
function M.get_request_index(bufnr, cursor_row)
  local ok, parser = pcall(vim.treesitter.get_parser, bufnr, "toml")
  if not ok or not parser then
    return nil, "Treesitter `toml` parser not found. Install it with `:TSInstall toml`."
  end

  local trees = parser:parse()
  if not trees or not trees[1] then
    return nil, "Failed to parse TOML buffer."
  end

  local root = trees[1]:root()
  if not cursor_row then
    cursor_row = vim.api.nvim_win_get_cursor(0)[1] - 1
  end

  local line_count = vim.api.nvim_buf_line_count(bufnr)
  local blocks = {}
  local active_block = nil

  for child in root:iter_children() do
    local ntype = child:type()
    if ntype == "table_array_element" or ntype == "table" then
      local sr, _, _, _ = child:range()
      local key = extract_table_header_key(child, bufnr)

      if ntype == "table_array_element" and key == "request" then
        if active_block then
          active_block.end_row = sr
        end
        active_block = {
          index = #blocks,
          start_row = sr,
          end_row = line_count,
        }
        table.insert(blocks, active_block)
      elseif active_block and key and vim.startswith(key, "request.") then
        -- [[request]] に紐づく [request.*] サブテーブルなので同一ブロックを継続
      else
        if active_block then
          active_block.end_row = sr
          active_block = nil
        end
      end
    end
  end

  if #blocks == 0 then
    return nil, "No `[[request]]` defined in buffer."
  end

  for _, b in ipairs(blocks) do
    if cursor_row >= b.start_row and cursor_row < b.end_row then
      return b.index, nil
    end
  end

  return nil, "No `[[request]]` under cursor."
end

return M
