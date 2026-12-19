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
---@return string|nil, string
local function split_win_root(p)
  local drv_abs = p:match("^([a-zA-Z]:)/")
  if drv_abs then
    return drv_abs:lower() .. "/", p:sub(4)
  end
  local unc_srv, unc_share = p:match("^//([^/]+)/([^/]+)")
  if unc_srv and unc_share then
    local root = "//" .. unc_srv .. "/" .. unc_share
    local rest = p:sub(#root + 1)
    if rest:sub(1, 1) == "/" then
      rest = rest:sub(2)
    end
    return root:lower(), rest
  end
  if p:sub(1, 2) == "//" then
    return nil, ""
  end
  if p:sub(1, 1) == "/" then
    return "/", p:sub(2)
  end
  local drv_rel, tail = p:match("^([a-zA-Z]:)(.*)$")
  if drv_rel then
    return drv_rel:lower(), tail
  end
  return "", p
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

  local norm_base = ""
  if type(base_dir) == "string" and base_dir ~= "" then
    norm_base = normalize_win_path(base_dir)
  end

  if norm_base ~= "" then
    local base_root = select(1, split_win_root(norm_base))
    local drv_rel, drv_tail = norm:match("^([a-zA-Z]:)(.*)$")
    if drv_rel and drv_tail:sub(1, 1) ~= "/" then
      -- ドライブ相対パス (C:foo 等) は同一ドライブなら base_dir 基準で解決する
      if base_root and base_root:sub(1, 2) == drv_rel:lower() then
        local sep = norm_base:sub(-1) == "/" and "" or "/"
        norm = norm_base .. sep .. drv_tail
      end
    elseif norm:sub(1, 1) == "/" and norm:sub(1, 2) ~= "//" then
      -- ルート相対パス (\work\repo\... 等) は base_dir のドライブまたは UNC ルートを補完する
      if base_root and base_root:match("^[a-zA-Z]:/$") then
        norm = base_root:sub(1, 2) .. norm
      elseif base_root and base_root:match("^//[^/]+/[^/]+$") then
        norm = base_root .. norm
      end
    elseif not is_windows_abs_path(norm) then
      local sep = norm_base:sub(-1) == "/" and "" or "/"
      norm = norm_base .. sep .. norm
    end
  end

  local prefix, rest = split_win_root(norm)
  if not prefix then
    return ""
  end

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

  local joined
  if prefix:match("^//[^/]+/[^/]+$") or prefix:match("^[a-zA-Z]:$") then
    if #parts > 0 then
      joined = prefix .. (prefix:sub(-1) == ":" and "" or "/") .. table.concat(parts, "/")
    else
      joined = prefix
    end
  else
    joined = prefix .. table.concat(parts, "/")
  end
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
  if norm_file == "" or norm_dir == "" or norm_dir == "//" then
    return false
  end
  if norm_dir:sub(-1) == "/" then
    return norm_file:sub(1, #norm_dir) == norm_dir
  end
  return norm_file == norm_dir or norm_file:sub(1, #norm_dir + 1) == norm_dir .. "/"
end

---@param path string
---@param cwd? string
---@return string[]
local function resolve_realpath_candidates(path, cwd)
  local candidates = { path }
  local uv = vim.uv or vim.loop
  if uv and type(uv.fs_realpath) == "function" then
    local target = path
    local fwd = path:gsub("\\", "/")
    local is_drive_rel = fwd:match("^[a-zA-Z]:[^/]") ~= nil or fwd:match("^[a-zA-Z]:$") ~= nil
    if not is_windows_abs_path(fwd) and not is_drive_rel and type(cwd) == "string" and cwd ~= "" then
      local cwd_clean = cwd:gsub("[/\\]+$", "")
      target = cwd_clean .. "/" .. path
    end
    local ok, resolved = pcall(uv.fs_realpath, target)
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
  if type(bufname) == "string" and bufname ~= "" then
    if bufname:match("^postoffice://") then
      if bufname ~= "postoffice://response" then
        local src = bufname:gsub("^postoffice://", "")
        if src:match("^/[A-Za-z]:/") then
          src = src:sub(2)
        end
        local src_fwd = src:gsub("\\", "/")
        local src_dir
        if src_fwd:match("^[a-zA-Z]:/") or src_fwd:match("^//") or src_fwd:sub(1, 1) == "/" then
          src_dir = vim.fs.dirname(src_fwd)
        else
          src_dir = vim.fn.fnamemodify(src, ":p:h")
        end
        if type(src_dir) == "string" and src_dir ~= "" then
          table.insert(dirs, src_dir)
        end
      end
    else
      local buf_dir = vim.fn.fnamemodify(bufname, ":p:h")
      if type(buf_dir) == "string" and buf_dir ~= "" then
        table.insert(dirs, buf_dir)
      end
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
  local bin_candidates = resolve_realpath_candidates(bin_path, cwd)
  for _, dir in ipairs(untrusted_dirs) do
    if type(dir) == "string" and dir ~= "" then
      local dir_candidates = resolve_realpath_candidates(dir, cwd)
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
    return nil, string.format("Configured cli_path is not executable: %s", config.options.cli_path)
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
            "Refused to auto-execute %s (%s) inside the working directory or buffer directory for security reasons. Run `cd cli && go build -o ../bin/postoffice.exe ./cmd/postoffice` in the plugin directory, or set `cli_path` explicitly in `setup({ cli_path = ... })`.",
            bin_name,
            path_bin
          )
      end
    end
    return path_bin, nil
  end

  return nil,
    "postoffice CLI binary not found. Run `./scripts/install.sh` (or `cd cli && go build -o ../bin/postoffice ./cmd/postoffice`) in the plugin directory."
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
  return string.format("postoffice CLI exited abnormally (code=%d)", exit_code or -1)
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
