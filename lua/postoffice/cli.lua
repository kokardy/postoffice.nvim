local config = require("postoffice.config")

local M = {}

local function get_plugin_root()
  local source = debug.getinfo(1, "S").source
  if source:sub(1, 1) == "@" then
    source = source:sub(2)
  end
  -- lua/postoffice/cli.lua -> プラグインルート
  return vim.fn.fnamemodify(source, ":p:h:h:h")
end

---@param p string
---@return boolean
local function is_windows_abs_path(p)
  return p:match("^[a-zA-Z]:[/\\]") ~= nil or p:match("^[/\\][/\\]") ~= nil or p:sub(1, 1) == "/"
end

---@param p string
---@param base_dir? string
---@return string
local function normalize_win_path(p, base_dir)
  if type(p) ~= "string" or p == "" then
    return ""
  end
  local norm = p:gsub("\\", "/")
  if norm:match("^//%?/([uU][nN][cC])/") then
    norm = "//" .. norm:sub(9)
  else
    norm = norm:gsub("^//%?/([a-zA-Z]:/)", "%1")
    norm = norm:gsub("^//%./([a-zA-Z]:/)", "%1")
  end

  if not is_windows_abs_path(norm) and type(base_dir) == "string" and base_dir ~= "" then
    local norm_base = normalize_win_path(base_dir)
    if norm_base ~= "" then
      if norm_base:sub(-1) ~= "/" then
        norm_base = norm_base .. "/"
      end
      norm = norm_base .. norm
    end
  end

  local prefix = norm:match("^([a-zA-Z]:/)")
  if not prefix then
    if norm:sub(1, 2) == "//" then
      prefix = "//"
    elseif norm:sub(1, 1) == "/" then
      prefix = "/"
    else
      prefix = ""
    end
  end

  local rest = norm:sub(#prefix + 1)
  local parts = {}
  for seg in rest:gmatch("[^/]+") do
    if seg == "." then
      -- ignore current directory segment
    elseif seg == ".." then
      if #parts > 0 and (prefix ~= "" or parts[#parts] ~= "..") then
        table.remove(parts)
      elseif prefix == "" then
        table.insert(parts, seg)
      end
    else
      table.insert(parts, seg)
    end
  end

  local joined = prefix .. table.concat(parts, "/")
  if #joined > #prefix and joined:sub(-1) == "/" then
    joined = joined:sub(1, -2)
  end
  return joined:lower()
end

---@param file_path string
---@param dir_path string
---@param cwd? string
---@return boolean
local function is_same_or_under_win_dir(file_path, dir_path, cwd)
  local norm_file = normalize_win_path(file_path, cwd)
  local norm_dir = normalize_win_path(dir_path, cwd)
  if norm_file == "" or norm_dir == "" then
    return false
  end
  if norm_dir:sub(-1) == "/" then
    return norm_file:sub(1, #norm_dir) == norm_dir
  end
  return norm_file == norm_dir or norm_file:sub(1, #norm_dir + 1) == norm_dir .. "/"
end

---@param path string
---@return string[]
local function resolve_realpath_candidates(path)
  local candidates = { path }
  local uv = vim.uv or vim.loop
  if uv and type(uv.fs_realpath) == "function" then
    local ok, resolved = pcall(uv.fs_realpath, path)
    if ok and type(resolved) == "string" and resolved ~= "" and resolved ~= path then
      table.insert(candidates, resolved)
    end
  end
  return candidates
end

---@return string[]
local function collect_untrusted_windows_dirs()
  local dirs = {}
  local cwd = vim.fn.getcwd()
  if type(cwd) == "string" and cwd ~= "" then
    table.insert(dirs, cwd)
  end
  local buf_base = vim.b.postoffice_base_dir
  if type(buf_base) == "string" and buf_base ~= "" then
    table.insert(dirs, buf_base)
  end
  local bufname = vim.api.nvim_buf_get_name(0)
  if type(bufname) == "string" and bufname ~= "" and not bufname:match("^postoffice://") then
    local buf_dir = vim.fn.expand("%:p:h")
    if type(buf_dir) == "string" and buf_dir ~= "" then
      table.insert(dirs, buf_dir)
    end
  end
  return dirs
end

---@param bin_path string
---@param untrusted_dirs string[]
---@param cwd? string
---@return boolean
function M._is_untrusted_windows_binary(bin_path, untrusted_dirs, cwd)
  if type(bin_path) ~= "string" or bin_path == "" or type(untrusted_dirs) ~= "table" then
    return false
  end
  local bin_candidates = resolve_realpath_candidates(bin_path)
  for _, dir in ipairs(untrusted_dirs) do
    if type(dir) == "string" and dir ~= "" then
      local dir_candidates = resolve_realpath_candidates(dir)
      for _, b in ipairs(bin_candidates) do
        for _, d in ipairs(dir_candidates) do
          if is_same_or_under_win_dir(b, d, cwd) then
            return true
          end
        end
      end
    end
  end
  return false
end

---@return string|nil, string|nil
function M.resolve_binary()
  if config.options.cli_path and config.options.cli_path ~= "" then
    if vim.fn.executable(config.options.cli_path) == 1 then
      return config.options.cli_path, nil
    end
    return nil, string.format("指定された cli_path が実行可能ではありません: %s", config.options.cli_path)
  end

  local is_win = vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1
  local bin_name = is_win and "postoffice.exe" or "postoffice"
  local local_bin = get_plugin_root() .. "/bin/" .. bin_name
  if vim.fn.executable(local_bin) == 1 then
    return local_bin, nil
  end

  local path_bin = vim.fn.exepath(bin_name)
  if path_bin ~= "" and vim.fn.executable(path_bin) == 1 then
    if is_win then
      local cwd = vim.fn.getcwd()
      local untrusted_dirs = collect_untrusted_windows_dirs()
      if M._is_untrusted_windows_binary(path_bin, untrusted_dirs, cwd) then
        return nil,
          string.format(
            "セキュリティ上の理由により、作業ディレクトリまたはバッファのディレクトリ配下の %s (%s) の自動実行を拒否しました。プラグインディレクトリで `cd cli && go build -o ../bin/postoffice.exe ./cmd/postoffice` を実行するか、setup({ cli_path = ... }) でバイナリを明示指定してください。",
            bin_name,
            path_bin
          )
      end
    end
    return path_bin, nil
  end

  return nil,
    "postoffice CLI バイナリが見つかりません。プラグインディレクトリで `cd cli && go build -o ../bin/postoffice ./cmd/postoffice` を実行してください。"
end

---@param stderr string
---@param exit_code number
---@return string
local function format_cli_error(stderr, exit_code)
  local trimmed = vim.trim(stderr or "")
  if trimmed ~= "" then
    local ok, decoded = pcall(vim.json.decode, trimmed)
    if
      ok
      and type(decoded) == "table"
      and type(decoded.error) == "table"
      and type(decoded.error.message) == "string"
    then
      local msg = decoded.error.message
      local line = decoded.error.line
      if type(line) == "number" and line > 0 then
        local line_num = math.floor(line)
        if msg == "" then
          return string.format("line %d", line_num)
        end
        if not msg:lower():find("line%s+" .. tostring(line_num) .. "%f[%D]") then
          return string.format("line %d: %s", line_num, msg)
        end
      end
      return msg
    end
    return trimmed
  end
  return string.format("postoffice CLI が異常終了しました (code=%d)", exit_code or -1)
end

---@param args string[]
---@param stdin? string
---@return string|nil, string|nil
function M.run_sync(args, stdin)
  local bin, err = M.resolve_binary()
  if not bin then
    return nil, err
  end

  local cmd = vim.list_extend({ bin }, args)
  local res = vim.system(cmd, {
    stdin = stdin,
    text = true,
  }):wait()

  if res.code ~= 0 then
    return nil, format_cli_error(res.stderr, res.code)
  end
  return res.stdout or "", nil
end

---@param args string[]
---@param stdin? string
---@param on_done fun(stdout: string|nil, err: string|nil)
function M.run_async(args, stdin, on_done)
  local bin, err = M.resolve_binary()
  if not bin then
    vim.schedule(function()
      on_done(nil, err)
    end)
    return
  end

  local cmd = vim.list_extend({ bin }, args)
  vim.system(cmd, {
    stdin = stdin,
    text = true,
  }, function(res)
    vim.schedule(function()
      if res.code ~= 0 then
        on_done(nil, format_cli_error(res.stderr, res.code))
      else
        on_done(res.stdout or "", nil)
      end
    end)
  end)
end

return M
