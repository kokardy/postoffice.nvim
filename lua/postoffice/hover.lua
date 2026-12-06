local vars = require("postoffice.vars")

local M = {}

local STATUS_LABELS = {
  defined = "定義済み (defined)",
  disabled = "無効化 (disabled)",
  dynamic = "動的変数 (dynamic)",
  undefined = "未定義 (undefined)",
}

---解決済み変数情報をホバー表示用 Markdown 行配列へ整形する。
---@param info PostofficeResolvedVar
---@return string[]
function M.format_hover(info)
  local lines = {
    string.format("### `{{%s}}`", info.name or ""),
    "",
    string.format("- **Status**: %s", STATUS_LABELS[info.status] or tostring(info.status or "unknown")),
  }

  if type(info.scope) == "string" and info.scope ~= "" then
    table.insert(lines, string.format("- **Scope**: %s", info.scope))
  end

  if type(info.env_name) == "string" and info.env_name ~= "" then
    table.insert(lines, string.format("- **Environment**: %s", info.env_name))
  end

  if info.secret then
    table.insert(lines, "- **Value**: `********` (secret)")
  elseif info.status == "undefined" then
    table.insert(lines, "- **Value**: *(未定義)*")
  else
    local val = info.display_value ~= nil and tostring(info.display_value) or ""
    table.insert(lines, string.format("- **Value**: `%s`", val))
  end

  return lines
end

---カーソル位置の変数 (`{{...}}`) の解決情報をフローティングウィンドウで表示する。
---@param bufnr? integer
---@return integer|nil float_bufnr, integer|nil float_winid
function M.show(bufnr)
  local target = bufnr or vim.api.nvim_get_current_buf()
  local cursor = vim.api.nvim_win_get_cursor(0)
  local row = cursor[1] - 1
  local col = cursor[2]

  local found = vars.get_var_under_cursor(target, row, col)
  if not found then
    vim.notify("カーソル位置に変数がありません ({{var}} の上にカーソルを置いてください)", vim.log.levels.INFO)
    return nil, nil
  end

  local info = vars.resolve_var(target, found.name, row)
  local lines = M.format_hover(info)
  return vim.lsp.util.open_floating_preview(lines, "markdown", {
    border = "rounded",
    focus_id = "postoffice_hover",
  })
end

return M
