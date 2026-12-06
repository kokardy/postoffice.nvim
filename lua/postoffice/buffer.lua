local cli = require("postoffice.cli")

local M = {}

local URI_PREFIX = "postoffice://"

---@param uri string
---@return string
function M.uri_to_path(uri)
  local path = uri:gsub("^postoffice://", "")
  -- Windows パス (/C:/...) の先頭スラッシュ補正
  if path:match("^/[A-Za-z]:/") then
    path = path:sub(2)
  end
  return vim.fn.fnamemodify(path, ":p")
end

---@param path string
---@return string
function M.path_to_uri(path)
  local abs = vim.fn.fnamemodify(path, ":p")
  abs = abs:gsub("\\", "/")
  if not vim.startswith(abs, "/") then
    abs = "/" .. abs
  end
  return URI_PREFIX .. abs
end

---@param path? string
function M.open(path)
  local target = path
  if not target or target == "" then
    local current_name = vim.api.nvim_buf_get_name(0)
    if current_name == "" then
      vim.notify("開く collection.json のパスを指定してください", vim.log.levels.WARN)
      return
    end
    if vim.startswith(current_name, URI_PREFIX) then
      target = M.uri_to_path(current_name)
    elseif vim.endswith(current_name:lower(), ".json") then
      target = current_name
    else
      vim.notify("現在のバッファは JSON ファイルではありません。パスを指定してください", vim.log.levels.WARN)
      return
    end
  end

  local abs_path = vim.fn.fnamemodify(target, ":p")
  if not vim.uv.fs_stat(abs_path) then
    vim.notify("ファイルが見つかりません: " .. abs_path, vim.log.levels.ERROR)
    return
  end

  local uri = M.path_to_uri(abs_path)
  vim.cmd.edit(vim.fn.fnameescape(uri))
end

---@param bufnr integer
---@param uri string
function M.on_buf_read(bufnr, uri)
  if uri == "postoffice://response" then
    return
  end
  local path = M.uri_to_path(uri)
  local stdout, err = cli.run_sync({ "convert", "json-to-toml", "--source", path })
  if err or not stdout then
    vim.notify("collection.json の読み込みに失敗しました: " .. (err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  local lines = vim.split(stdout, "\n", { plain = true })
  if #lines > 1 and lines[#lines] == "" then
    table.remove(lines)
  end

  vim.bo[bufnr].modifiable = true
  vim.api.nvim_buf_set_lines(bufnr, 0, -1, false, lines)
  vim.bo[bufnr].buftype = "acwrite"
  vim.bo[bufnr].filetype = "toml"
  vim.bo[bufnr].swapfile = false
  vim.bo[bufnr].modified = false

  vim.b[bufnr].postoffice_source_json = path
  vim.b[bufnr].postoffice_base_dir = vim.fs.dirname(path)
  vim.bo[bufnr].omnifunc = "v:lua.require'postoffice.completion'.omnifunc"
  require("postoffice.diagnostics").attach(bufnr)
end

---@param path string
---@param content string
---@return boolean, string|nil
local function write_file_atomic(path, content)
  local tmp_path = string.format("%s.postoffice.tmp.%d", path, vim.fn.getpid())
  local mode = tonumber("644", 8)
  local fd, open_err = vim.uv.fs_open(tmp_path, "w", mode)
  if not fd then
    return false, open_err
  end
  local ok_write, write_err = vim.uv.fs_write(fd, content, 0)
  vim.uv.fs_close(fd)
  if not ok_write then
    pcall(vim.uv.fs_unlink, tmp_path)
    return false, write_err
  end
  local ok_rename, rename_err = vim.uv.fs_rename(tmp_path, path)
  if not ok_rename then
    pcall(vim.uv.fs_unlink, tmp_path)
    return false, rename_err
  end
  return true, nil
end

---@param bufnr integer
---@param uri string
function M.on_buf_write(bufnr, uri)
  if uri == "postoffice://response" then
    return
  end
  local path = vim.b[bufnr].postoffice_source_json or M.uri_to_path(uri)
  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local toml_text = table.concat(lines, "\n") .. "\n"

  local json_out, err = cli.run_sync({ "convert", "toml-to-json", "--source", path }, toml_text)
  if err or not json_out then
    vim.notify("collection.json への書き戻しに失敗しました: " .. (err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  local ok, write_err = write_file_atomic(path, json_out)
  if not ok then
    vim.notify("ファイルの保存に失敗しました: " .. (write_err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  vim.bo[bufnr].modified = false
  vim.notify("collection.json を保存しました: " .. vim.fn.fnamemodify(path, ":."), vim.log.levels.INFO)
end

return M
