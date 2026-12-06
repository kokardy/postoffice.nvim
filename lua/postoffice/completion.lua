local vars = require("postoffice.vars")

local M = {}

---Vim omnifunc 実装 (`{{` 以降で定義済み変数・動的変数を補完する)。
---@param findstart integer 1: 補完開始位置探索, 0: 候補一覧返却
---@param base string findstart==0 時の入力済みプレフィックス
---@return integer|table[]
function M.omnifunc(findstart, base)
  if findstart == 1 then
    local cursor = vim.api.nvim_win_get_cursor(0)
    local col = cursor[2]
    local line = vim.api.nvim_get_current_line()
    local before = line:sub(1, col)

    local last_open = nil
    local pos = 1
    while true do
      local s = before:find("{{", pos, true)
      if not s then
        break
      end
      last_open = s
      pos = s + 2
    end

    if not last_open then
      return -3
    end

    if before:find("}}", last_open + 2, true) then
      return -3
    end

    return last_open + 1
  end

  local bufnr = vim.api.nvim_get_current_buf()
  local row = vim.api.nvim_win_get_cursor(0)[1] - 1
  local prefix = base or ""
  local candidates = vars.list_completions(bufnr, row)
  local items = {}

  for _, item in ipairs(candidates) do
    if prefix == "" or vim.startswith(item.word, prefix) then
      local display_val = item.secret and "********" or (item.display_value or "")
      table.insert(items, {
        word = item.word,
        abbr = item.word,
        menu = "[" .. (item.scope or "unknown") .. "]",
        info = display_val,
        kind = item.kind or "v",
      })
    end
  end

  return items
end

return M
