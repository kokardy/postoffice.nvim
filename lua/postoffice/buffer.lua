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
  require("postoffice.lsp").attach(bufnr)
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

---@param fd integer
---@param content string
---@return boolean, string|nil
local function write_all_to_fd(fd, content)
  local total = #content
  local offset = 0
  while offset < total do
    local written, write_err = uv.fs_write(fd, content:sub(offset + 1), offset)
    if not written or written == 0 then
      return false, write_err or "Failed to write file"
    end
    offset = offset + written
  end
  return true, nil
end

---@param path string
---@param content string
---@param opts? { random_hex?: fun(): string, max_attempts?: integer, exclusive?: boolean }
---@return boolean, string|nil, string|nil
local function write_file_atomic(path, content, opts)
  opts = opts or {}
  local default_mode = tonumber("644", 8)

  if opts.exclusive then
    local max_attempts = opts.max_attempts or 16
    local rand_fn = opts.random_hex or generate_random_hex
    local is_win = vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1
    local dir = vim.fs.dirname(path)
    if not dir or dir == "" then
      dir = "."
    end
    local sep = (dir:sub(-1) == "/" or dir:sub(-1) == "\\") and "" or "/"

    local fd, tmp_path, last_err, last_err_name
    for _ = 1, max_attempts do
      local candidate = string.format("%s%s.postoffice.tmp.%d.%s", dir, sep, vim.fn.getpid(), rand_fn())
      local opened_fd, open_err, err_name = uv.fs_open(candidate, "wx", default_mode)
      if opened_fd then
        fd = opened_fd
        tmp_path = candidate
        break
      end
      last_err = open_err
      last_err_name = err_name
      if err_name ~= "EEXIST" and not tostring(open_err or ""):match("^EEXIST") then
        return false, open_err, err_name
      end
    end
    if not fd then
      return false, last_err or "Failed to create temporary file", last_err_name
    end

    local ok_write, write_err = write_all_to_fd(fd, content)
    if not ok_write then
      pcall(uv.fs_close, fd)
      pcall(uv.fs_unlink, tmp_path)
      return false, write_err, nil
    end
    local ok_close, close_err, close_err_name = uv.fs_close(fd)
    if not ok_close then
      pcall(uv.fs_unlink, tmp_path)
      return false, close_err, close_err_name
    end

    if not is_win and type(uv.fs_link) == "function" then
      local ok_link, link_err, link_err_name = uv.fs_link(tmp_path, path)
      pcall(uv.fs_unlink, tmp_path)
      if ok_link then
        return true, nil, nil
      end
      if
        link_err_name == "EEXIST"
        or tostring(link_err or ""):match("^EEXIST")
        or (link_err_name ~= "ENOSYS" and link_err_name ~= "EPERM" and link_err_name ~= "EXDEV")
      then
        return false, link_err, link_err_name
      end
    else
      pcall(uv.fs_unlink, tmp_path)
    end

    local direct_fd, direct_err, direct_err_name = uv.fs_open(path, "wx", default_mode)
    if not direct_fd then
      return false, direct_err, direct_err_name
    end
    local ok_dw, dw_err = write_all_to_fd(direct_fd, content)
    if not ok_dw then
      pcall(uv.fs_close, direct_fd)
      pcall(uv.fs_unlink, path)
      return false, dw_err, nil
    end
    local ok_dc, dc_err, dc_err_name = uv.fs_close(direct_fd)
    if not ok_dc then
      pcall(uv.fs_unlink, path)
      return false, dc_err, dc_err_name
    end
    return true, nil, nil
  end

  local max_attempts = opts.max_attempts or 16
  local rand_fn = opts.random_hex or generate_random_hex

  local target_path, target_mode, preserve_mode, target_err = resolve_write_target(path)
  if not target_path then
    return false, target_err, nil
  end

  local restricted_mode = tonumber("600", 8)
  local create_mode = preserve_mode and restricted_mode or target_mode

  local dir = vim.fs.dirname(target_path)
  if not dir or dir == "" then
    dir = "."
  end
  local sep = (dir:sub(-1) == "/" or dir:sub(-1) == "\\") and "" or "/"

  local fd, tmp_path, last_err, last_err_name
  for _ = 1, max_attempts do
    local candidate = string.format("%s%s.postoffice.tmp.%d.%s", dir, sep, vim.fn.getpid(), rand_fn())
    local opened_fd, open_err, err_name = uv.fs_open(candidate, "wx", create_mode)
    if opened_fd then
      fd = opened_fd
      tmp_path = candidate
      break
    end
    last_err = open_err
    last_err_name = err_name
    if err_name ~= "EEXIST" and not tostring(open_err or ""):match("^EEXIST") then
      return false, open_err, err_name
    end
  end
  if not fd then
    return false, last_err or "Failed to create temporary file", last_err_name
  end

  local ok_write, write_err = write_all_to_fd(fd, content)
  if not ok_write then
    pcall(uv.fs_close, fd)
    pcall(uv.fs_unlink, tmp_path)
    return false, write_err or "Failed to write temporary file", nil
  end

  local is_win = vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1
  if preserve_mode and not is_win then
    local ok_chmod, chmod_err, chmod_err_name = uv.fs_fchmod(fd, target_mode)
    if not ok_chmod then
      pcall(uv.fs_close, fd)
      pcall(uv.fs_unlink, tmp_path)
      return false, chmod_err, chmod_err_name
    end
  end

  local ok_close, close_err, close_err_name = uv.fs_close(fd)
  if not ok_close then
    pcall(uv.fs_unlink, tmp_path)
    return false, close_err, close_err_name
  end

  local ok_rename, rename_err, rename_err_name = uv.fs_rename(tmp_path, target_path)
  if not ok_rename then
    pcall(uv.fs_unlink, tmp_path)
    return false, rename_err, rename_err_name
  end
  return true, nil, nil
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

---@param bufnr integer
---@param buf_name string
---@param is_virtual boolean
---@return string
local function default_export_path(bufnr, buf_name, is_virtual)
  if is_virtual then
    return vim.b[bufnr].postoffice_source_json or M.uri_to_path(buf_name)
  end
  if buf_name ~= "" then
    local dir = vim.fn.fnamemodify(buf_name, ":p:h")
    local fname = vim.fn.fnamemodify(buf_name, ":t")
    local stem
    if vim.endswith(fname:lower(), ".toml") then
      stem = fname:sub(1, -#".toml" - 1)
    else
      stem = fname:gsub("%.[^%.]+$", "")
    end
    if stem == "" then
      stem = "collection"
    end
    return vim.fs.joinpath(dir, stem .. ".postman_collection.json")
  end
  return vim.fs.joinpath(vim.fn.getcwd(), "collection.postman_collection.json")
end

---@param filepath string
---@return string
local function stem_for_collection_name(filepath)
  local fname = vim.fn.fnamemodify(filepath, ":t")
  local lower = fname:lower()
  if vim.endswith(lower, ".postman_collection.json") then
    return fname:sub(1, -#".postman_collection.json" - 1)
  elseif vim.endswith(lower, ".json") then
    return fname:sub(1, -#".json" - 1)
  elseif vim.endswith(lower, ".toml") then
    return fname:sub(1, -#".toml" - 1)
  end
  return fname
end

---@param path? string
---@param opts? { bang?: boolean, bufnr?: integer, on_done?: fun(target_path: string|nil, err: string|nil) }
function M.export(path, opts)
  opts = opts or {}
  local bang = opts.bang == true
  local bufnr = opts.bufnr or vim.api.nvim_get_current_buf()
  local on_done = opts.on_done

  local function finish(target_path, err)
    if on_done then
      on_done(target_path, err)
    end
  end

  local function fail(msg)
    vim.notify(msg, vim.log.levels.ERROR)
    finish(nil, msg)
  end

  if not vim.api.nvim_buf_is_valid(bufnr) then
    fail("Invalid buffer")
    return
  end

  if vim.bo[bufnr].filetype ~= "toml" then
    fail("Current buffer is not a TOML buffer (filetype must be 'toml')")
    return
  end

  local buf_name = vim.api.nvim_buf_get_name(bufnr)
  if buf_name == "postoffice://response" then
    fail("Cannot export the postoffice://response buffer")
    return
  end
  local is_virtual = vim.startswith(buf_name, URI_PREFIX)

  if not is_virtual and not require("postoffice.vars").has_postoffice_sections(bufnr) then
    fail("Buffer does not contain any [collection], [[folder]], or [[request]] sections")
    return
  end

  local function do_export(raw_target_path)
    local trimmed = vim.trim(raw_target_path)
    if trimmed == "" then
      finish(nil, "Cancelled")
      return
    end
    if trimmed:find("[\r\n]") then
      fail("Invalid export path")
      return
    end
    local target_path = vim.fn.fnamemodify(trimmed, ":p")
    local existing = uv.fs_lstat(target_path)
    if existing ~= nil then
      if existing.type ~= "file" and existing.type ~= "link" then
        fail(string.format("Cannot export to non-regular target (%s): %s", tostring(existing.type), target_path))
        return
      end
      if not bang then
        fail("File already exists: " .. target_path .. " (use :PostofficeExport! to overwrite)")
        return
      end
    end

    local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
    local toml_text = table.concat(lines, "\n") .. "\n"

    local args = { "convert", "toml-to-json" }
    local source_json = is_virtual and (vim.b[bufnr].postoffice_source_json or M.uri_to_path(buf_name)) or nil
    if source_json and source_json ~= "" then
      table.insert(args, "--source")
      table.insert(args, source_json)
    else
      local name_source = (buf_name ~= "" and not is_virtual) and buf_name or target_path
      local fallback_name = stem_for_collection_name(name_source)
      if fallback_name ~= "" then
        table.insert(args, "--name")
        table.insert(args, fallback_name)
      end
    end

    local json_out, err = cli.run_sync(args, toml_text)
    if err or not json_out then
      fail("Failed to export Postman collection: " .. (err or "unknown error"))
      return
    end

    local ok, write_err, err_name = write_file_atomic(target_path, json_out, { exclusive = not bang })
    if not ok then
      if not bang and (err_name == "EEXIST" or tostring(write_err or ""):match("^EEXIST")) then
        fail("File already exists: " .. target_path .. " (use :PostofficeExport! to overwrite)")
      else
        fail("Failed to export file: " .. (write_err or "unknown error"))
      end
      return
    end

    vim.notify("Exported Postman collection: " .. vim.fn.fnamemodify(target_path, ":."), vim.log.levels.INFO)
    finish(target_path, nil)
  end

  if type(path) == "string" and vim.trim(path) ~= "" then
    do_export(path)
    return
  end

  vim.ui.input({
    prompt = "Export Postman Collection JSON to: ",
    default = default_export_path(bufnr, buf_name, is_virtual),
    completion = "file",
  }, function(input)
    if not input or vim.trim(input) == "" then
      finish(nil, "Cancelled")
      return
    end
    do_export(input)
  end)
end

return M
