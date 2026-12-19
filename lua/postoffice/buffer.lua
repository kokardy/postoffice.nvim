local cli = require("postoffice.cli")
local uv = vim.uv or vim.loop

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
      vim.notify("Please specify the path to collection.json to open", vim.log.levels.WARN)
      return
    end
    if vim.startswith(current_name, URI_PREFIX) then
      target = M.uri_to_path(current_name)
    elseif vim.endswith(current_name:lower(), ".json") then
      target = current_name
    else
      vim.notify("Current buffer is not a JSON file. Please specify a path", vim.log.levels.WARN)
      return
    end
  end

  local abs_path = vim.fn.fnamemodify(target, ":p")
  if not uv.fs_stat(abs_path) then
    vim.notify("File not found: " .. abs_path, vim.log.levels.ERROR)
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
    vim.notify("Failed to load collection.json: " .. (err or "unknown error"), vim.log.levels.ERROR)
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

---@return string
local function generate_random_hex()
  if type(uv.random) == "function" then
    local ok, rand_bytes = pcall(uv.random, 16)
    if ok and type(rand_bytes) == "string" and #rand_bytes > 0 then
      return (rand_bytes:gsub(".", function(c)
        return string.format("%02x", string.byte(c))
      end))
    end
  end
  local hr = type(uv.hrtime) == "function" and tonumber(uv.hrtime()) or os.time()
  return string.format("%x%08x", hr, math.random(0, 0x7fffffff))
end

---@param path string
---@return string|nil, integer|nil, boolean, string|nil
local function resolve_write_target(path)
  local default_mode = tonumber("644", 8)
  local lstat, lstat_err, lstat_err_name = uv.fs_lstat(path)
  if not lstat then
    if lstat_err_name == "ENOENT" or tostring(lstat_err or ""):match("^ENOENT") then
      return path, default_mode, false, nil
    end
    return nil, nil, false, "Failed to get file info: " .. tostring(lstat_err or path)
  end
  if lstat.type == "link" then
    local real, real_err = uv.fs_realpath(path)
    if not real or real == "" then
      return nil, nil, false, "Failed to resolve symlink target: " .. tostring(real_err or path)
    end
    local st, st_err = uv.fs_lstat(real)
    if not st then
      return nil, nil, false, "Failed to get symlink target info: " .. tostring(st_err or real)
    end
    if st.type ~= "file" then
      return nil,
        nil,
        false,
        string.format("Cannot save to non-regular symlink target (%s): %s", tostring(st.type), real)
    end
    local mode = type(st.mode) == "number" and (st.mode % 512) or default_mode
    return real, mode, true, nil
  end
  if lstat.type ~= "file" then
    return nil,
      nil,
      false,
      string.format("Cannot save to non-regular target (%s): %s", tostring(lstat.type), path)
  end
  local mode = type(lstat.mode) == "number" and (lstat.mode % 512) or default_mode
  return path, mode, true, nil
end

---@param path string
---@param content string
---@param opts? { random_hex?: fun(): string, max_attempts?: integer }
---@return boolean, string|nil
local function write_file_atomic(path, content, opts)
  opts = opts or {}
  local max_attempts = opts.max_attempts or 16
  local rand_fn = opts.random_hex or generate_random_hex

  local target_path, target_mode, preserve_mode, target_err = resolve_write_target(path)
  if not target_path then
    return false, target_err
  end

  local restricted_mode = tonumber("600", 8)
  local create_mode = preserve_mode and restricted_mode or target_mode

  local dir = vim.fs.dirname(target_path)
  if not dir or dir == "" then
    dir = "."
  end
  local sep = (dir:sub(-1) == "/" or dir:sub(-1) == "\\") and "" or "/"

  local fd, tmp_path, last_err
  for _ = 1, max_attempts do
    local candidate = string.format("%s%s.postoffice.tmp.%d.%s", dir, sep, vim.fn.getpid(), rand_fn())
    local opened_fd, open_err, err_name = uv.fs_open(candidate, "wx", create_mode)
    if opened_fd then
      fd = opened_fd
      tmp_path = candidate
      break
    end
    last_err = open_err
    if err_name ~= "EEXIST" and not tostring(open_err or ""):match("^EEXIST") then
      return false, open_err
    end
  end
  if not fd then
    return false, last_err or "Failed to create temporary file"
  end

  local total = #content
  local offset = 0
  while offset < total do
    local written, write_err = uv.fs_write(fd, content:sub(offset + 1), offset)
    if not written or written == 0 then
      pcall(uv.fs_close, fd)
      pcall(uv.fs_unlink, tmp_path)
      return false, write_err or "Failed to write temporary file"
    end
    offset = offset + written
  end

  local is_win = vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1
  if preserve_mode and not is_win then
    local ok_chmod, chmod_err = uv.fs_fchmod(fd, target_mode)
    if not ok_chmod then
      pcall(uv.fs_close, fd)
      pcall(uv.fs_unlink, tmp_path)
      return false, chmod_err
    end
  end

  local ok_close, close_err = uv.fs_close(fd)
  if not ok_close then
    pcall(uv.fs_unlink, tmp_path)
    return false, close_err
  end

  local ok_rename, rename_err = uv.fs_rename(tmp_path, target_path)
  if not ok_rename then
    pcall(uv.fs_unlink, tmp_path)
    return false, rename_err
  end
  return true, nil
end

M._write_file_atomic = write_file_atomic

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
    vim.notify("Failed to write back to collection.json: " .. (err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  local ok, write_err = write_file_atomic(path, json_out)
  if not ok then
    vim.notify("Failed to save file: " .. (write_err or "unknown error"), vim.log.levels.ERROR)
    return
  end

  vim.bo[bufnr].modified = false
  vim.notify("Saved collection.json: " .. vim.fn.fnamemodify(path, ":."), vim.log.levels.INFO)
end

return M
