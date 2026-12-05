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
