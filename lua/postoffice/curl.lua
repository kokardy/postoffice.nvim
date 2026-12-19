local cli = require("postoffice.cli")
local config = require("postoffice.config")
local env = require("postoffice.env")
local treesitter = require("postoffice.treesitter")

local M = {}

---@param bufnr integer
---@param mask_secrets boolean
---@param on_done? fun(cmd: string|nil, err: string|nil)
function M.copy(bufnr, mask_secrets, on_done)
  local req_idx, ts_err = treesitter.get_request_index(bufnr)
  if req_idx == nil then
    vim.notify(ts_err or "Could not identify target request", vim.log.levels.WARN)
    if on_done then
      on_done(nil, ts_err)
    end
    return
  end

  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local toml_text = table.concat(lines, "\n") .. "\n"

  local args = {
    "curl",
    "--index",
    tostring(req_idx),
    "--base-dir",
    env.get_base_dir(bufnr),
    "--state-dir",
    vim.fn.stdpath("state") .. "/postoffice",
  }

  local source_path = env.get_source_path(bufnr)
  if source_path and source_path ~= "" then
    table.insert(args, "--source")
    table.insert(args, source_path)
  end

  local active_env = env.get_active_env(bufnr)
  if active_env and active_env ~= "" then
    table.insert(args, "--env")
    table.insert(args, active_env)
  end

  local globals_path = env.find_globals(bufnr)
  if globals_path and globals_path ~= "" then
    table.insert(args, "--globals")
    table.insert(args, globals_path)
  end

  if config.options.insecure then
    table.insert(args, "--insecure")
  end
  if config.options.allow_collection_insecure then
    table.insert(args, "--allow-collection-insecure")
  end
  if config.options.allow_external_files then
    table.insert(args, "--allow-external-files")
  end
  if type(config.options.curl_shell) == "string" and config.options.curl_shell ~= "" then
    table.insert(args, "--shell")
    table.insert(args, config.options.curl_shell)
  end
  if mask_secrets then
    table.insert(args, "--mask-secrets")
  end

  cli.run_async(args, toml_text, function(stdout, err)
    if err or not stdout then
      local msg = "Failed to generate curl command: " .. (err or "unknown error")
      vim.notify(msg, vim.log.levels.ERROR)
      if on_done then
        on_done(nil, msg)
      end
      return
    end

    pcall(vim.fn.setreg, "+", stdout)
    pcall(vim.fn.setreg, '"', stdout)

    if mask_secrets then
      vim.notify("Copied curl command (secrets masked) to clipboard", vim.log.levels.INFO)
    else
      vim.notify("Copied curl command to clipboard (use :PostofficeCopyCurl! to mask secrets)", vim.log.levels.INFO)
    end

    if on_done then
      on_done(stdout, nil)
    end
  end)
end

return M
