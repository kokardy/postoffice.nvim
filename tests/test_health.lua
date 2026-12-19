local h = require("tests.helpers")
local assert = h.assert
local config = require("postoffice.config")
local health_mod = require("postoffice.health")

local function new_mock_health()
  local rec = {
    started = {},
    ok = {},
    warn = {},
    error = {},
    info = {},
  }
  local api = {
    start = function(name)
      table.insert(rec.started, name)
    end,
    ok = function(msg)
      table.insert(rec.ok, msg)
    end,
    warn = function(msg, advice)
      table.insert(rec.warn, { msg = msg, advice = advice })
    end,
    error = function(msg, advice)
      table.insert(rec.error, { msg = msg, advice = advice })
    end,
    info = function(msg)
      table.insert(rec.info, msg)
    end,
  }
  return rec, api
end

local function make_deps(overrides)
  local rec, api = new_mock_health()
  local base = {
    health = api,
    has = function(feat)
      if feat == "nvim-0.10" then
        return 1
      end
      return 0
    end,
    executable = function()
      return 1
    end,
    exepath = function(bin)
      return "/usr/local/bin/" .. bin
    end,
    version = function()
      return { major = 0, minor = 10, patch = 0 }
    end,
    resolve_binary = function()
      return "/plugin/bin/postoffice", nil
    end,
    run_probe = function()
      return true, "INVALID_ARGS"
    end,
    has_toml_parser = function()
      return true
    end,
    options = vim.deepcopy(config.defaults),
    is_win = false,
  }
  for k, v in pairs(overrides or {}) do
    base[k] = v
  end
  return rec, base
end

return h.suite("health", function(ctx)
  ctx.before_each(function()
    h.reset_postoffice_state()
  end)

  ctx.after_each(function()
    h.reset_postoffice_state()
  end)

  ctx.it("reports ok for Neovim, CLI binary, and Treesitter parser when healthy", function()
    local rec, deps = make_deps()
    health_mod.check(deps)

    assert.equals({ "postoffice.nvim" }, rec.started)
    assert.equals(0, #rec.error)
    assert.equals(0, #rec.warn)
    assert.is_true(#rec.ok >= 4)
    assert.contains("Neovim >= 0.10", rec.ok[1])
    assert.contains("/plugin/bin/postoffice", rec.ok[2])
    assert.contains("CLI binary is executable", rec.ok[3])
    assert.contains("Treesitter `toml` parser", rec.ok[4])
  end)

  ctx.it("reports error with advice when CLI binary cannot be resolved", function()
    local rec, deps = make_deps({
      resolve_binary = function()
        return nil, "postoffice CLI バイナリが見つかりません"
      end,
    })
    health_mod.check(deps)

    assert.equals(1, #rec.error)
    assert.contains("CLI バイナリが見つかりません", rec.error[1].msg)
    assert.is_not_nil(rec.error[1].advice)
    assert.contains("scripts/install.sh", rec.error[1].advice[1])
  end)

  ctx.it("reports error with advice when Treesitter toml parser is missing", function()
    local rec, deps = make_deps({
      has_toml_parser = function()
        return false
      end,
    })
    health_mod.check(deps)

    assert.equals(1, #rec.error)
    assert.contains("Treesitter `toml` parser not found", rec.error[1].msg)
    assert.is_not_nil(rec.error[1].advice)
    assert.contains(":TSInstall toml", rec.error[1].advice[1])
  end)

  ctx.it("reports warnings for invalid configuration values", function()
    local bad_opts = vim.deepcopy(config.defaults)
    bad_opts.split_direction = "float"
    bad_opts.scripts.enabled = "always"
    bad_opts.curl_shell = "cmd"
    bad_opts.timeout_ms = 0
    bad_opts.max_redirects = 99

    local rec, deps = make_deps({
      options = bad_opts,
    })
    health_mod.check(deps)

    assert.equals(0, #rec.error)
    assert.equals(5, #rec.warn)
    assert.contains("split_direction", rec.warn[1].msg)
    assert.contains("scripts.enabled", rec.warn[2].msg)
    assert.contains("curl_shell", rec.warn[3].msg)
    assert.contains("timeout_ms", rec.warn[4].msg)
    assert.contains("max_redirects", rec.warn[5].msg)
  end)

  ctx.it("reports security opt-ins and missing go as info without errors", function()
    local opts = vim.deepcopy(config.defaults)
    opts.insecure = true
    opts.allow_collection_insecure = true
    opts.allow_external_files = true

    local rec, deps = make_deps({
      options = opts,
      executable = function(bin)
        if bin == "go" then
          return 0
        end
        return 1
      end,
    })
    health_mod.check(deps)

    assert.equals(0, #rec.error)
    assert.equals(0, #rec.warn)
    local info_joined = table.concat(rec.info, "\n")
    assert.contains("`go` not found on PATH", info_joined)
    assert.contains("insecure=true", info_joined)
    assert.contains("allow_collection_insecure=true", info_joined)
    assert.contains("allow_external_files=true", info_joined)
  end)

  ctx.it("runs check() with real default dependencies without throwing", function()
    local rec, api = new_mock_health()
    health_mod.check({ health = api })

    assert.equals({ "postoffice.nvim" }, rec.started)
    assert.is_true(#rec.ok >= 1)
    assert.is_true(#rec.info >= 1)
  end)
end)
