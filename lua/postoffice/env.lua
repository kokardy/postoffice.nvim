local config = require("postoffice.config")

local M = {}

---@type table<integer, string|nil>
M._buf_envs = {}
---@type table<string, string|nil>
M._scope_default_envs = {}

---@param bufnr integer
---@return string
function M.get_base_dir(bufnr)
  local b_dir = vim.b[bufnr] and vim.b[bufnr].postoffice_base_dir
  if type(b_dir) == "string" and b_dir ~= "" then
    return b_dir
  end
  local name = vim.api.nvim_buf_get_name(bufnr)
  if name ~= "" and not vim.startswith(name, "postoffice://") then
    return vim.fs.dirname(vim.fn.fnamemodify(name, ":p"))
  end
  return vim.fn.getcwd()
end

---@param bufnr integer
---@return string|nil
function M.get_source_path(bufnr)
  local source_json = vim.b[bufnr] and vim.b[bufnr].postoffice_source_json
  if type(source_json) == "string" and source_json ~= "" then
    return source_json
  end
  local name = vim.api.nvim_buf_get_name(bufnr)
  if name ~= "" and not vim.startswith(name, "postoffice://") then
    return vim.fn.fnamemodify(name, ":p")
  end
  return nil
end

---@param start_dir string
---@return string
local function find_search_root(start_dir)
  local git_dir = vim.fs.find(".git", { path = start_dir, upward = true })[1]
  if git_dir then
    return vim.fs.dirname(git_dir)
  end
  return start_dir
end

---@param bufnr integer
---@return string
function M.get_scope_root(bufnr)
  local base_dir = M.get_base_dir(bufnr)
  return find_search_root(base_dir)
end

---@param dir string
---@param suffix string
---@param exclude_suffix? string
---@param out string[]
---@param seen table<string, boolean>
local function scan_files(dir, suffix, exclude_suffix, out, seen)
  local found = vim.fs.find(function(name, _)
    if not vim.endswith(name, suffix) then
      return false
    end
    if exclude_suffix and vim.endswith(name, exclude_suffix) then
      return false
    end
    return true
  end, {
    path = dir,
    type = "file",
    limit = 50,
  })
  for _, f in ipairs(found) do
    local abs = vim.fn.fnamemodify(f, ":p")
    if not seen[abs] then
      seen[abs] = true
      table.insert(out, abs)
    end
  end
end

---@param bufnr integer
---@return { path: string, label: string }[]
function M.discover_envs(bufnr)
  local dirs = {}
  if type(config.options.env_search_dirs) == "table" and #config.options.env_search_dirs > 0 then
    dirs = config.options.env_search_dirs
  else
    local base_dir = M.get_base_dir(bufnr)
    local root = find_search_root(base_dir)
    dirs = { base_dir }
    if root ~= base_dir then
      table.insert(dirs, root)
    end
    local cwd = vim.fn.getcwd()
    if cwd ~= base_dir and cwd ~= root then
      table.insert(dirs, cwd)
    end
  end

  local paths = {}
  local seen = {}
  for _, d in ipairs(dirs) do
    if vim.fn.isdirectory(d) == 1 then
      scan_files(d, ".postman_environment.json", ".postman_environment.local.json", paths, seen)
    end
  end

  table.sort(paths)
  local items = {}
  for _, p in ipairs(paths) do
    local label = vim.fn.fnamemodify(p, ":t")
    local ok_read, lines = pcall(vim.fn.readfile, p)
    if ok_read then
      local ok_json, parsed = pcall(vim.json.decode, table.concat(lines, "\n"))
      if ok_json and type(parsed) == "table" then
        local env_name = parsed.name or (type(parsed.environment) == "table" and parsed.environment.name)
        if type(env_name) == "string" and env_name ~= "" then
          label = string.format("%s (%s)", env_name, vim.fn.fnamemodify(p, ":."))
        end
      end
    end
    table.insert(items, { path = p, label = label })
  end
  return items
end

---@param bufnr integer
---@return string|nil
function M.find_globals(bufnr)
  local base_dir = M.get_base_dir(bufnr)
  local root = find_search_root(base_dir)
  local dirs = { base_dir }
  if root ~= base_dir then
    table.insert(dirs, root)
  end

  local paths = {}
  local seen = {}
  for _, d in ipairs(dirs) do
    if vim.fn.isdirectory(d) == 1 then
      scan_files(d, ".postman_globals.json", nil, paths, seen)
    end
  end
  table.sort(paths)
  return paths[1]
end

---@param bufnr integer
---@return string|nil
function M.get_active_env(bufnr)
  local val = M._buf_envs[bufnr]
  if val == "" then
    return nil
  end
  if val ~= nil then
    return val
  end
  return M._scope_default_envs[M.get_scope_root(bufnr)]
end

---@param bufnr integer
---@param env_path string|nil
function M.set_active_env(bufnr, env_path)
  local scope = M.get_scope_root(bufnr)
  if env_path == nil then
    M._buf_envs[bufnr] = ""
    M._scope_default_envs[scope] = nil
  else
    M._buf_envs[bufnr] = env_path
    M._scope_default_envs[scope] = env_path
  end
  pcall(function()
    require("postoffice.diagnostics").refresh_all()
  end)
end

---@param bufnr integer
function M.select_env(bufnr)
  local envs = M.discover_envs(bufnr)
  local current = M.get_active_env(bufnr)

  local choices = {
    { path = nil, label = "(No environment)" },
  }
  for _, item in ipairs(envs) do
    local prefix = (current == item.path) and "* " or "  "
    table.insert(choices, {
      path = item.path,
      label = prefix .. item.label,
    })
  end

  vim.ui.select(choices, {
    prompt = "Select Postoffice environment:",
    format_item = function(item)
      return item.label
    end,
  }, function(choice)
    if not choice then
      return
    end
    M.set_active_env(bufnr, choice.path)
    if choice.path then
      vim.notify("Switched Postoffice environment: " .. choice.label:gsub("^%*%s+", ""), vim.log.levels.INFO)
    else
      vim.notify("Cleared Postoffice environment", vim.log.levels.INFO)
    end
  end)
end

return M
