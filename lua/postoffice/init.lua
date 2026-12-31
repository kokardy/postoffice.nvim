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

---@param line string
---@param ml_delim "'''"|'"""'|nil
---@return string active_code, "'''"|'"""'|nil next_ml_delim
local function extract_toml_code_for_line(line, ml_delim)
  local i = 1
  local n = #line
  local in_single = nil ---@type "'"|'"'|nil
  local parts = {}

  while i <= n do
    local ch = line:sub(i, i)
    if ml_delim == "'''" then
      if line:sub(i, i + 2) == "'''" then
        local j = i + 3
        while j <= n and line:sub(j, j) == "'" do
          j = j + 1
        end
        i = (j - i <= 5) and j or (i + 3)
        ml_delim = nil
      else
        i = i + 1
      end
    elseif ml_delim == '"""' then
      if ch == "\\" then
        i = (i < n) and (i + 2) or (i + 1)
      elseif line:sub(i, i + 2) == '"""' then
        local j = i + 3
        while j <= n and line:sub(j, j) == '"' do
          j = j + 1
        end
        i = (j - i <= 5) and j or (i + 3)
        ml_delim = nil
      else
        i = i + 1
      end
    elseif in_single == '"' then
      if ch == "\\" then
        i = (i < n) and (i + 2) or (i + 1)
      elseif ch == '"' then
        in_single = nil
        i = i + 1
      else
        i = i + 1
      end
    elseif in_single == "'" then
      if ch == "'" then
        in_single = nil
      end
      i = i + 1
    else
      if line:sub(i, i + 2) == '"""' then
        ml_delim = '"""'
        i = i + 3
      elseif line:sub(i, i + 2) == "'''" then
        ml_delim = "'''"
        i = i + 3
      elseif ch == '"' then
        in_single = '"'
        i = i + 1
      elseif ch == "'" then
        in_single = "'"
        i = i + 1
      elseif ch == "#" then
        break
      else
        table.insert(parts, ch)
        i = i + 1
      end
    end
  end

  return table.concat(parts), ml_delim
end

---@param key_part string
---@return string
local function unquote_toml_key(key_part)
  local trimmed = key_part:match("^%s*(.-)%s*$")
  if (#trimmed >= 2 and vim.startswith(trimmed, '"') and vim.endswith(trimmed, '"'))
    or (#trimmed >= 2 and vim.startswith(trimmed, "'") and vim.endswith(trimmed, "'"))
  then
    return trimmed:sub(2, -2)
  end
  return trimmed
end

---@param toml_text string
---@return boolean
local function buffer_has_scripts(toml_text)
  local ml_delim = nil
  for line in (toml_text .. "\n"):gmatch("(.-)\r?\n") do
    local code
    code, ml_delim = extract_toml_code_for_line(line, ml_delim)
    local trimmed = code:match("^%s*(.-)%s*$")
    if trimmed ~= "" then
      local table_inner = trimmed:match("^%[(.-)%]$")
      if table_inner then
        local last_seg = table_inner:match("([^.]+)$") or ""
        if unquote_toml_key(last_seg) == "scripts" then
          return true
        end
      elseif trimmed:match("^scripts%s*%.%s*[^=]+=")
        or trimmed:match('^"scripts"%s*%.%s*[^=]+=')
        or trimmed:match("^'scripts'%s*%.%s*[^=]+=")
        or trimmed:match("^scripts%s*=%s*{")
        or trimmed:match('^"scripts"%s*=%s*{')
        or trimmed:match("^'scripts'%s*=%s*{")
      then
        return true
      end
    end
  end
  return false
end

---@param opts? table
function M.setup(opts)
  config.setup(opts)
  require("postoffice.lsp").refresh_attachments()
end

---@param path? string
function M.open(path)
  buffer.open(path)
end

---@param path? string
---@param opts? { bang?: boolean, bufnr?: integer, on_done?: fun(target_path: string|nil, err: string|nil) }
function M.export(path, opts)
  buffer.export(path, opts)
end

---@param on_done? fun(data: table|nil, err: string|nil)
function M.run(on_done)
  local bufnr = vim.api.nvim_get_current_buf()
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

  local max_redirects = config.options.max_redirects
  if type(max_redirects) == "number" then
    max_redirects = math.max(0, math.floor(max_redirects))
  else
    max_redirects = 10
  end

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
    "--max-redirects",
    tostring(max_redirects),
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
          on_done(nil, "Superseded by a newer request")
        end
        return
      end

      if err or not stdout then
        local msg = "Failed to execute HTTP request: " .. (err or "unknown error")
        vim.notify(msg, vim.log.levels.ERROR)
        if on_done then
          on_done(nil, msg)
        end
        return
      end

      local ok, data = pcall(vim.json.decode, stdout)
      if not ok or type(data) ~= "table" then
        local msg = "Failed to parse CLI response JSON"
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
    { id = "allow_session", label = "Allow scripts (remember for this session)" },
    { id = "allow_once", label = "Allow scripts once" },
    { id = "deny_once", label = "Run with scripts disabled" },
    { id = "deny_session", label = "Run with scripts disabled (remember for this session)" },
  }
  vim.ui.select(choices, {
    prompt = "This collection contains prerequest/test scripts. Allow execution?",
    format_item = function(item)
      return item.label
    end,
  }, function(choice)
    if not choice then
      if on_done then
        on_done(nil, "Cancelled")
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
    elseif choice.id == "deny_session" then
      M._script_trust[trust_key] = false
      execute_run(true)
    else
      if on_done then
        on_done(nil, "Cancelled")
      end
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
