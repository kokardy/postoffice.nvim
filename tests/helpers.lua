local uv = vim.uv or vim.loop

local M = {}

local SKIP_PREFIX = "__POSTOFFICE_TEST_SKIP__:"

---@param reason string
function M.skip(reason)
  error(SKIP_PREFIX .. reason, 0)
end

---@param val any
---@return string
local function fmt(val)
  if type(val) == "string" then
    return string.format("%q", val)
  end
  return vim.inspect(val)
end

M.assert = {}

---@param val any
---@param msg? string
function M.assert.is_true(val, msg)
  if val ~= true then
    error(string.format("%s: expected true, got %s", msg or "assertion failed", fmt(val)), 2)
  end
end

---@param val any
---@param msg? string
function M.assert.is_false(val, msg)
  if val ~= false then
    error(string.format("%s: expected false, got %s", msg or "assertion failed", fmt(val)), 2)
  end
end

---@param val any
---@param msg? string
function M.assert.is_nil(val, msg)
  if val ~= nil then
    error(string.format("%s: expected nil, got %s", msg or "assertion failed", fmt(val)), 2)
  end
end

---@param val any
---@param msg? string
function M.assert.is_not_nil(val, msg)
  if val == nil then
    error(string.format("%s: expected non-nil value, got nil", msg or "assertion failed"), 2)
  end
end

---@param expected any
---@param actual any
---@param msg? string
function M.assert.equals(expected, actual, msg)
  local equal
  if type(expected) == "table" and type(actual) == "table" then
    equal = vim.deep_equal(expected, actual)
  else
    equal = expected == actual
  end
  if not equal then
    error(
      string.format("%s: expected %s, got %s", msg or "values are not equal", fmt(expected), fmt(actual)),
      2
    )
  end
end

---@param pattern string
---@param str any
---@param msg? string
function M.assert.matches(pattern, str, msg)
  if type(str) ~= "string" then
    error(string.format("%s: expected string, got %s", msg or "pattern match failed", type(str)), 2)
  end
  if not str:match(pattern) then
    error(
      string.format("%s: string %s does not match pattern %s", msg or "pattern match failed", fmt(str), fmt(pattern)),
      2
    )
  end
end

---@param substr string
---@param str any
---@param msg? string
function M.assert.contains(substr, str, msg)
  if type(str) ~= "string" then
    error(string.format("%s: expected string, got %s", msg or "substring check failed", type(str)), 2)
  end
  if not str:find(substr, 1, true) then
    error(
      string.format("%s: string %s does not contain %s", msg or "substring check failed", fmt(str), fmt(substr)),
      2
    )
  end
end

---@return string
function M.make_temp_dir()
  local dir = vim.fn.tempname()
  local ok = vim.fn.mkdir(dir, "p")
  if ok ~= 1 then
    error("failed to create temp dir: " .. dir)
  end
  return vim.fn.fnamemodify(dir, ":p"):gsub("/$", "")
end

---@param path string
function M.rm_rf(path)
  if path and path ~= "" and path ~= "/" then
    vim.fn.delete(path, "rf")
  end
end

---@param path string
---@param content string
function M.write_file(path, content)
  local parent = vim.fs.dirname(path)
  if parent and parent ~= "" and vim.fn.isdirectory(parent) == 0 then
    vim.fn.mkdir(parent, "p")
  end
  local fd, open_err = uv.fs_open(path, "w", tonumber("644", 8))
  if not fd then
    error("failed to open file for write: " .. path .. ": " .. tostring(open_err))
  end
  local ok_write, write_err = uv.fs_write(fd, content, 0)
  uv.fs_close(fd)
  if not ok_write then
    error("failed to write file: " .. path .. ": " .. tostring(write_err))
  end
end

---@param path string
---@return string
function M.read_file(path)
  local fd, open_err = uv.fs_open(path, "r", tonumber("644", 8))
  if not fd then
    error("failed to open file for read: " .. path .. ": " .. tostring(open_err))
  end
  local stat, stat_err = uv.fs_fstat(fd)
  if not stat then
    uv.fs_close(fd)
    error("failed to stat file: " .. path .. ": " .. tostring(stat_err))
  end
  local data, read_err = uv.fs_read(fd, stat.size, 0)
  uv.fs_close(fd)
  if data == nil then
    error("failed to read file: " .. path .. ": " .. tostring(read_err))
  end
  return data
end

---@param dir string
---@param name string
---@param body string
---@return string
function M.write_mock_script(dir, name, body)
  local path = dir .. "/" .. name
  M.write_file(path, body)
  local ok_chmod, chmod_err = uv.fs_chmod(path, tonumber("755", 8))
  if not ok_chmod then
    error("failed to chmod mock script: " .. path .. ": " .. tostring(chmod_err))
  end
  return path
end

---@param bufnr integer|nil
function M.delete_buf(bufnr)
  if bufnr and vim.api.nvim_buf_is_valid(bufnr) then
    pcall(vim.api.nvim_buf_delete, bufnr, { force = true })
  end
end

function M.reset_postoffice_state()
  local config = require("postoffice.config")
  local env = require("postoffice.env")
  local response = require("postoffice.response")
  local saved_responses = require("postoffice.saved_responses")

  config.setup({})
  if package.loaded["postoffice.lsp"] then
    local lsp_clients = vim.lsp.get_clients({ name = "postoffice" })
    if #lsp_clients > 0 then
      package.loaded["postoffice.lsp"].stop()
      vim.wait(200, function()
        return #vim.lsp.get_clients({ name = "postoffice" }) == 0
      end, 5)
    end
  end
  env._buf_envs = {}
  env._scope_default_envs = {}
  saved_responses._last_context = nil
  if package.loaded["postoffice"] then
    package.loaded["postoffice"]._run_seq = 0
    package.loaded["postoffice"]._script_trust = {}
  end

  response.close()
  if response._bufnr and vim.api.nvim_buf_is_valid(response._bufnr) then
    pcall(vim.api.nvim_buf_delete, response._bufnr, { force = true })
  end
  response._bufnr = nil
  response._last_data = nil
  response._current_view = "body"
end

---@class PostofficeTestSuite
---@field name string
---@field cases { name: string, fn: fun() }[]
---@field before_each_fn? fun()
---@field after_each_fn? fun()

---@param name string
---@param builder fun(ctx: { it: fun(case_name: string, fn: fun()), before_each: fun(fn: fun()), after_each: fun(fn: fun()) })
---@return PostofficeTestSuite
function M.suite(name, builder)
  local s = {
    name = name,
    cases = {},
    before_each_fn = nil,
    after_each_fn = nil,
  }
  builder({
    it = function(case_name, fn)
      table.insert(s.cases, { name = case_name, fn = fn })
    end,
    before_each = function(fn)
      s.before_each_fn = fn
    end,
    after_each = function(fn)
      s.after_each_fn = fn
    end,
  })
  return s
end

---@param suites PostofficeTestSuite[]
---@return { passed: integer, failed: integer, skipped: integer }
function M.run_suites(suites)
  local passed = 0
  local failed = 0
  local skipped = 0

  for _, s in ipairs(suites) do
    io.write(string.format("\n== %s ==\n", s.name))
    for _, c in ipairs(s.cases) do
      local orig_notify = vim.notify
      local ok_before = true
      local before_err = nil
      if s.before_each_fn then
        ok_before, before_err = pcall(s.before_each_fn)
      end

      local ok, err
      if ok_before then
        ok, err = xpcall(c.fn, debug.traceback)
      else
        ok, err = false, before_err
      end

      local is_skip = (not ok) and type(err) == "string" and vim.startswith(err, SKIP_PREFIX)

      if s.after_each_fn then
        local ok_after, after_err = pcall(s.after_each_fn)
        if not ok_after then
          if ok or is_skip then
            ok = false
            is_skip = false
            err = "after_each failed: " .. tostring(after_err)
          else
            err = tostring(err) .. "\nafter_each also failed: " .. tostring(after_err)
          end
        end
      end
      vim.notify = orig_notify

      if ok then
        passed = passed + 1
        io.write(string.format("  [PASS] %s\n", c.name))
      elseif is_skip then
        skipped = skipped + 1
        local reason = err:sub(#SKIP_PREFIX + 1)
        io.write(string.format("  [SKIP] %s (%s)\n", c.name, reason))
      else
        failed = failed + 1
        io.write(string.format("  [FAIL] %s\n%s\n", c.name, tostring(err)))
      end
    end
  end

  io.write(string.format("\nSummary: %d passed, %d failed, %d skipped\n", passed, failed, skipped))
  io.flush()
  return { passed = passed, failed = failed, skipped = skipped }
end

return M
