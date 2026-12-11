local M = {}

local MOD32 = 4294967296

---@param seed? integer
---@return table
function M.new_rng(seed)
  local s = math.floor(tonumber(seed) or 1) % MOD32
  if s < 0 then
    s = s + MOD32
  end

  local rng = {}

  ---@return integer
  function rng:next_u32()
    s = (s * 1664525 + 1013904223) % MOD32
    return s
  end

  ---@param min_val integer
  ---@param max_val integer
  ---@return integer
  function rng:int(min_val, max_val)
    if max_val <= min_val then
      return min_val
    end
    local span = max_val - min_val + 1
    local v = min_val + math.floor((self:next_u32() / MOD32) * span)
    if v < min_val then
      return min_val
    end
    if v > max_val then
      return max_val
    end
    return v
  end

  ---@return boolean
  function rng:bool()
    return self:next_u32() >= (MOD32 / 2)
  end

  ---@generic T
  ---@param list T[]
  ---@return T
  function rng:choice(list)
    local n = #list
    if n == 0 then
      error("rng:choice called on empty list", 2)
    end
    return list[self:int(1, n)]
  end

  return rng
end

---@param err any
---@return string
local function format_error(err)
  if type(err) == "string" then
    return err
  end
  return vim.inspect(err)
end

---@param opts { name?: string, trials?: integer, max_steps?: integer, base_seed?: integer, init: (fun(rng: table): table), actions: { name: string, run: fun(state: table, rng: table): string|nil }[], check: fun(state: table), cleanup?: fun(state: table) }
function M.run(opts)
  local name = opts.name or "mbt"
  local trials = opts.trials or 30
  local max_steps = opts.max_steps or 25
  local base_seed = opts.base_seed or 20261211

  local env_trials = tonumber(vim.env.POSTOFFICE_MBT_TRIALS)
  if env_trials and env_trials >= 1 then
    trials = math.floor(env_trials)
  end

  local seeds = {}
  local env_seed = tonumber(vim.env.POSTOFFICE_MBT_SEED)
  if env_seed then
    seeds = { math.floor(env_seed) }
  else
    for i = 1, trials do
      table.insert(seeds, base_seed + (i - 1) * 7919)
    end
  end

  for _, seed in ipairs(seeds) do
    local rng = M.new_rng(seed)
    local history = {}
    local state = nil
    local fail_step = 0

    local ok, err = xpcall(function()
      state = opts.init(rng)
      opts.check(state)

      local num_steps = rng:int(1, max_steps)
      for step = 1, num_steps do
        fail_step = step
        local action = rng:choice(opts.actions)
        local detail = action.run(state, rng)
        if detail and detail ~= "" then
          table.insert(history, string.format("%d: %s (%s)", step, action.name, detail))
        else
          table.insert(history, string.format("%d: %s", step, action.name))
        end
        opts.check(state)
      end
    end, debug.traceback)

    if opts.cleanup and state ~= nil then
      pcall(opts.cleanup, state)
    end

    if not ok then
      local lines = {
        string.format("[MBT:%s] failed at step %d (seed=%d)", name, fail_step, seed),
        string.format("Reproduce: POSTOFFICE_MBT_SEED=%d ./tests/run.sh", seed),
        "History:",
      }
      if #history == 0 then
        table.insert(lines, "  (init)")
      else
        for _, hline in ipairs(history) do
          table.insert(lines, "  " .. hline)
        end
      end
      table.insert(lines, "Error:")
      table.insert(lines, format_error(err))
      error(table.concat(lines, "\n"), 0)
    end
  end
end

return M
