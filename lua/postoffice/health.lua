local cli = require("postoffice.cli")
local config = require("postoffice.config")

local M = {}

---@param v any
---@return string
local function format_nvim_version(v)
  if type(v) == "table" and v.major ~= nil and v.minor ~= nil and v.patch ~= nil then
    return string.format("%d.%d.%d", v.major, v.minor, v.patch)
  end
  return "unknown"
end

---@return boolean
local function default_has_toml_parser()
  local ok_add, added = pcall(vim.treesitter.language.add, "toml")
  if ok_add and added ~= false then
    return true
  end
  local ok_inspect = pcall(vim.treesitter.language.inspect, "toml")
  return ok_inspect
end

---@param bin string
---@return boolean, string
local function default_run_probe(bin)
  local ok, res = pcall(function()
    return vim.system({ bin }, { text = true, stdin = "", timeout = 5000 }):wait()
  end)
  if not ok or type(res) ~= "table" then
    return false, "failed to spawn process"
  end
  if res.code == 0 then
    return true, "ok"
  end
  local stderr = vim.trim(res.stderr or "")
  if stderr ~= "" then
    local ok_dec, decoded = pcall(vim.json.decode, stderr)
    if ok_dec and type(decoded) == "table" and type(decoded.error) == "table" then
      return true, tostring(decoded.error.code or "ok")
    end
  end
  local stdout = vim.trim(res.stdout or "")
  local detail = stderr ~= "" and stderr or stdout
  if detail ~= "" then
    return false, string.format("unexpected exit code %d: %s", tonumber(res.code) or -1, detail)
  end
  return false, string.format("unexpected exit code %d", tonumber(res.code) or -1)
end

---@param opts table
---@param health table
local function validate_config(opts, health)
  local split_dir = opts.split_direction
  if split_dir ~= "vsplit" and split_dir ~= "split" then
    health.warn(string.format('Invalid `split_direction` (%s); expected "vsplit" or "split"', tostring(split_dir)))
  end

  local scripts_enabled = nil
  if type(opts.scripts) == "table" then
    scripts_enabled = opts.scripts.enabled
  end
  if scripts_enabled ~= "ask" and type(scripts_enabled) ~= "boolean" then
    health.warn(
      string.format('Invalid `scripts.enabled` (%s); expected "ask", true, or false', tostring(scripts_enabled))
    )
  end

  local curl_shell = opts.curl_shell
  if curl_shell ~= "auto" and curl_shell ~= "posix" and curl_shell ~= "powershell" then
    health.warn(
      string.format('Invalid `curl_shell` (%s); expected "auto", "posix", or "powershell"', tostring(curl_shell))
    )
  end

  local timeout_ms = opts.timeout_ms
  if type(timeout_ms) ~= "number" or timeout_ms ~= timeout_ms or timeout_ms <= 0 or timeout_ms == math.huge then
    health.warn(string.format("Invalid `timeout_ms` (%s); expected a finite positive number", tostring(timeout_ms)))
  end

  local max_redirects = opts.max_redirects
  if
    type(max_redirects) ~= "number"
    or max_redirects ~= max_redirects
    or max_redirects < 0
    or max_redirects > 50
    or math.floor(max_redirects) ~= max_redirects
  then
    health.warn(
      string.format("Invalid `max_redirects` (%s); expected an integer between 0 and 50", tostring(max_redirects))
    )
  end

  local diag_enabled = nil
  if type(opts.diagnostics) == "table" then
    diag_enabled = opts.diagnostics.enabled
  end
  if type(diag_enabled) ~= "boolean" then
    health.warn(string.format("Invalid `diagnostics.enabled` (%s); expected a boolean", tostring(diag_enabled)))
  end

  local lsp_enabled = nil
  local lsp_hover = nil
  if type(opts.lsp) == "table" then
    lsp_enabled = opts.lsp.enabled
    lsp_hover = opts.lsp.hover
  end
  if type(lsp_enabled) ~= "boolean" then
    health.warn(string.format("Invalid `lsp.enabled` (%s); expected a boolean", tostring(lsp_enabled)))
  end
  if type(lsp_hover) ~= "boolean" then
    health.warn(string.format("Invalid `lsp.hover` (%s); expected a boolean", tostring(lsp_hover)))
  end

  health.info(
    string.format(
      "Config: split_direction=%s, timeout_ms=%s, max_redirects=%s, scripts.enabled=%s, diagnostics.enabled=%s, lsp.enabled=%s, lsp.hover=%s, curl_shell=%s",
      tostring(split_dir),
      tostring(timeout_ms),
      tostring(max_redirects),
      tostring(scripts_enabled),
      tostring(diag_enabled),
      tostring(lsp_enabled),
      tostring(lsp_hover),
      tostring(curl_shell)
    )
  )

  local sec_flags = {}
  if opts.insecure then
    table.insert(sec_flags, "insecure=true")
  end
  if opts.allow_collection_insecure then
    table.insert(sec_flags, "allow_collection_insecure=true")
  end
  if opts.allow_external_files then
    table.insert(sec_flags, "allow_external_files=true")
  end
  if #sec_flags > 0 then
    health.info("Security opt-ins enabled: " .. table.concat(sec_flags, ", "))
  end
end

---@param deps? table
function M.check(deps)
  deps = deps or {}
  local health = deps.health or vim.health
  local has_fn = deps.has or vim.fn.has
  local executable_fn = deps.executable or vim.fn.executable
  local exepath_fn = deps.exepath or vim.fn.exepath
  local version_fn = deps.version or vim.version
  local resolve_binary = deps.resolve_binary or cli.resolve_binary
  local run_probe = deps.run_probe or default_run_probe
  local has_toml_parser = deps.has_toml_parser or default_has_toml_parser
  local opts = deps.options or config.options
  local is_win = deps.is_win
  if is_win == nil then
    is_win = has_fn("win32") == 1 or has_fn("win64") == 1
  end

  health.start("postoffice.nvim")

  local ver_str = format_nvim_version(version_fn())
  if has_fn("nvim-0.10") == 1 then
    health.ok("Neovim >= 0.10 (" .. ver_str .. ")")
  else
    health.error("Neovim >= 0.10 is required (current: " .. ver_str .. ")")
  end

  local bin, bin_err = resolve_binary()
  if bin then
    health.ok("CLI binary found: " .. bin)
    local probe_ok, probe_msg = run_probe(bin)
    if probe_ok then
      health.ok("CLI binary is executable")
    else
      health.warn("CLI binary failed health probe: " .. tostring(probe_msg))
    end
  else
    health.error(bin_err or "postoffice CLI binary not found", {
      "Run `./scripts/install.sh` (or `scripts/install.ps1` on Windows) in the plugin directory, or configure `cli_path` in `require('postoffice').setup()`.",
    })
  end

  if has_toml_parser() then
    health.ok("Treesitter `toml` parser is installed")
  else
    health.error("Treesitter `toml` parser not found", {
      "Install it with `:TSInstall toml` (nvim-treesitter) or ensure a `toml` parser is on `runtimepath`.",
    })
  end

  if executable_fn("go") == 1 then
    local go_path = exepath_fn("go")
    health.ok("go found: " .. (go_path ~= "" and go_path or "go"))
  else
    health.info("`go` not found on PATH (only required when building CLI from source)")
  end

  if not is_win then
    local missing_dl = {}
    if executable_fn("curl") ~= 1 then
      table.insert(missing_dl, "curl")
    end
    if executable_fn("tar") ~= 1 then
      table.insert(missing_dl, "tar")
    end
    if executable_fn("sha256sum") ~= 1 and executable_fn("shasum") ~= 1 then
      table.insert(missing_dl, "sha256sum/shasum")
    end
    if #missing_dl > 0 then
      health.info(
        "Optional tools for prebuilt binary installation (`./scripts/install.sh`) missing: "
          .. table.concat(missing_dl, ", ")
      )
    end
  end

  validate_config(opts, health)
end

return M
