local buffer = require("postoffice.buffer")
local cli = require("postoffice.cli")
local config = require("postoffice.config")
local curl = require("postoffice.curl")
local diagnostics = require("postoffice.diagnostics")
local env = require("postoffice.env")
local hover = require("postoffice.hover")
local picker = require("postoffice.picker")
local response = require("postoffice.response")
local saved_responses = require("postoffice.saved_responses")
local treesitter = require("postoffice.treesitter")

local M = {
  _run_seq = 0,
  _script_trust = {},
}

---@param toml_text string
---@return boolean
local function buffer_has_scripts(toml_text)
  for line in toml_text:gmatch("[^\r\n]+") do
    local trimmed = line:match("^%s*(.-)%s*$")
    if trimmed ~= "" and not vim.startswith(trimmed, "#") then
      if trimmed:match("^%[.*%.scripts%]$") or trimmed:match("^scripts%.[%w_]+%s*=") then
        return true
      end
    end
  end
  return false
end

---@param opts? table
function M.setup(opts)
  config.setup(opts)
end

---@param path? string
function M.open(path)
  buffer.open(path)
end

---@param on_done? fun(data: table|nil, err: string|nil)
function M.run(on_done)
  local bufnr = vim.api.nvim_get_current_buf()
  local req_idx, ts_err = treesitter.get_request_index(bufnr)
  if req_idx == nil then
    vim.notify(ts_err or "対象リクエストを特定できませんでした", vim.log.levels.WARN)
    if on_done then
      on_done(nil, ts_err)
    end
    return
  end

  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
  local toml_text = table.concat(lines, "\n") .. "\n"

  local args = {
    "run",
    "--index",
    tostring(req_idx),
    "--base-dir",
    env.get_base_dir(bufnr),
    "--state-dir",
    vim.fn.stdpath("state") .. "/postoffice",
    "--timeout",
    tostring(config.options.timeout_ms or 30000),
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

  local rb_cfg = type(config.options.response_body) == "table" and config.options.response_body or {}
  local max_inline = rb_cfg.max_inline_bytes
  if type(max_inline) == "number" then
    max_inline = math.floor(max_inline)
    if max_inline <= 0 then
      max_inline = 0
    end
  else
    max_inline = 262144
  end
  table.insert(args, "--max-inline-body-bytes")
  table.insert(args, tostring(max_inline))

  local max_response = rb_cfg.max_response_bytes
  if type(max_response) == "number" and max_response > 0 then
    max_response = math.floor(max_response)
  else
    max_response = 52428800
  end
  table.insert(args, "--max-response-bytes")
  table.insert(args, tostring(max_response))

  local output_dir = rb_cfg.output_dir
  local is_default_output_dir = false
  if type(output_dir) == "string" and vim.trim(output_dir) ~= "" then
    output_dir = vim.fn.fnamemodify(vim.fn.expand(vim.trim(output_dir)), ":p")
  else
    output_dir = vim.fs.joinpath(vim.fn.stdpath("cache"), "postoffice", "responses")
    is_default_output_dir = true
  end
  table.insert(args, "--response-body-dir")
  table.insert(args, output_dir)
  if is_default_output_dir then
    table.insert(args, "--response-body-cleanup")
  end

  local max_age_days = rb_cfg.max_age_days
  if type(max_age_days) == "number" then
    max_age_days = math.floor(max_age_days)
    if max_age_days <= 0 then
      max_age_days = 0
    end
  else
    max_age_days = 7
  end
  table.insert(args, "--response-body-max-age-days")
  table.insert(args, tostring(max_age_days))

  local max_files = rb_cfg.max_files
  if type(max_files) == "number" then
    max_files = math.floor(max_files)
    if max_files <= 0 then
      max_files = 0
    end
  else
    max_files = 100
  end
  table.insert(args, "--response-body-max-files")
  table.insert(args, tostring(max_files))

  if type(rb_cfg.extra_extensions) == "table" then
    local exts = {}
    for _, ext in ipairs(rb_cfg.extra_extensions) do
      if type(ext) == "string" and ext ~= "" then
        table.insert(exts, ext)
      end
    end
    if #exts > 0 then
      table.insert(args, "--response-body-extra-extensions")
      table.insert(args, table.concat(exts, ","))
    end
  end

  local collection_source_path = saved_responses.get_source_path(bufnr)
  local run_ctx = nil
  if collection_source_path and collection_source_path ~= "" then
    run_ctx = {
      source_path = collection_source_path,
      req_idx = req_idx,
      req_id = saved_responses.get_request_id(bufnr, req_idx),
    }
  end

  local function execute_run(disable_scripts)
    local run_args = vim.deepcopy(args)
    if disable_scripts then
      table.insert(run_args, "--disable-scripts")
    end

    M._run_seq = (M._run_seq or 0) + 1
    local seq = M._run_seq

    response.show_loading()

    cli.run_async(run_args, toml_text, function(stdout, err)
      if seq ~= M._run_seq then
        if on_done then
          on_done(nil, "後続のリクエストにより上書きされました")
        end
        return
      end

      if err or not stdout then
        local msg = "HTTP リクエストの実行に失敗しました: " .. (err or "unknown error")
        vim.notify(msg, vim.log.levels.ERROR)
        if on_done then
          on_done(nil, msg)
        end
        return
      end

      local ok, data = pcall(vim.json.decode, stdout)
      if not ok or type(data) ~= "table" then
        local msg = "CLI レスポンスの JSON パースに失敗しました"
        vim.notify(msg, vim.log.levels.ERROR)
        if on_done then
          on_done(nil, msg)
        end
        return
      end

      if type(data.warnings) == "table" and #data.warnings > 0 then
        vim.notify(table.concat(data.warnings, "\n"), vim.log.levels.WARN)
      end

      saved_responses.set_last_context(run_ctx)
      response.show(data)
      if on_done then
        on_done(data, nil)
      end
    end)
  end

  local scripts_cfg = type(config.options.scripts) == "table" and config.options.scripts or {}
  local mode = scripts_cfg.enabled
  if mode == nil then
    mode = "ask"
  end

  if mode == true then
    execute_run(false)
    return
  end
  if mode == false then
    execute_run(true)
    return
  end

  -- mode == "ask"
  if not buffer_has_scripts(toml_text) then
    execute_run(true)
    return
  end

  local trust_key = source_path or ("buf:" .. tostring(bufnr))
  local cached_trust = M._script_trust[trust_key]
  if cached_trust == true then
    execute_run(false)
    return
  end
  if cached_trust == false then
    execute_run(true)
    return
  end

  local choices = {
    { id = "allow_session", label = "スクリプト実行を許可（このセッション中は記憶）" },
    { id = "allow_once", label = "今回のみスクリプト実行を許可" },
    { id = "deny_once", label = "スクリプトを無効にして実行" },
    { id = "deny_session", label = "スクリプトを無効にして実行（このセッション中は記憶）" },
  }
  vim.ui.select(choices, {
    prompt = "このコレクションには prerequest/test スクリプトが含まれています。実行を許可しますか？",
    format_item = function(item)
      return item.label
    end,
  }, function(choice)
    if not choice then
      if on_done then
        on_done(nil, "キャンセルされました")
      end
      return
    end
    if choice.id == "allow_session" then
      M._script_trust[trust_key] = true
      execute_run(false)
    elseif choice.id == "allow_once" then
      execute_run(false)
    elseif choice.id == "deny_once" then
      execute_run(true)
    else
      M._script_trust[trust_key] = false
      execute_run(true)
    end
  end)
end

function M.select_env()
  local bufnr = vim.api.nvim_get_current_buf()
  env.select_env(bufnr)
end

---@param opts? { bang?: boolean, on_done?: fun(cmd: string|nil, err: string|nil) }
function M.copy_curl(opts)
  local bufnr = vim.api.nvim_get_current_buf()
  local mask_secrets = opts and opts.bang or false
  curl.copy(bufnr, mask_secrets, opts and opts.on_done or nil)
end

function M.toggle_response()
  response.toggle()
end

function M.hover()
  hover.show(vim.api.nvim_get_current_buf())
end

function M.pick_request()
  picker.open(vim.api.nvim_get_current_buf())
end

function M.refresh_diagnostics()
  diagnostics.refresh(vim.api.nvim_get_current_buf())
end

function M.saved_responses()
  local bufnr = vim.api.nvim_get_current_buf()
  saved_responses.browse(bufnr)
end

---@param name? string
function M.save_response(name)
  local bufnr = vim.api.nvim_get_current_buf()
  saved_responses.save_latest(bufnr, name)
end

return M
