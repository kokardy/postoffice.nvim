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
  local tmp_dir

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
  end)

  ctx.after_each(function()
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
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
        return nil, "postoffice CLI binary not found"
      end,
    })
    health_mod.check(deps)

    assert.equals(1, #rec.error)
    assert.contains("CLI binary not found", rec.error[1].msg)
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
    bad_opts.diagnostics.enabled = "yes"
    bad_opts.lsp.enabled = "yes"
    bad_opts.lsp.hover = 123

    local rec, deps = make_deps({
      options = bad_opts,
    })
    health_mod.check(deps)

    assert.equals(0, #rec.error)
    assert.equals(8, #rec.warn)
    assert.contains("split_direction", rec.warn[1].msg)
    assert.contains("scripts.enabled", rec.warn[2].msg)
    assert.contains("curl_shell", rec.warn[3].msg)
    assert.contains("timeout_ms", rec.warn[4].msg)
    assert.contains("max_redirects", rec.warn[5].msg)
    assert.contains("diagnostics.enabled", rec.warn[6].msg)
    assert.contains("lsp.enabled", rec.warn[7].msg)
    assert.contains("lsp.hover", rec.warn[8].msg)
  end)

  ctx.it("accepts valid boundary values including false booleans and 0/50 redirects", function()
    local opts_false = vim.deepcopy(config.defaults)
    opts_false.scripts.enabled = false
    opts_false.diagnostics.enabled = false
    opts_false.lsp.enabled = false
    opts_false.lsp.hover = false
    opts_false.max_redirects = 0

    local rec_false, deps_false = make_deps({ options = opts_false })
    health_mod.check(deps_false)
    assert.equals(0, #rec_false.error)
    assert.equals(0, #rec_false.warn)
    local info_false = table.concat(rec_false.info, "\n")
    assert.contains("scripts.enabled=false", info_false)
    assert.contains("diagnostics.enabled=false", info_false)
    assert.contains("lsp.enabled=false", info_false)
    assert.contains("lsp.hover=false", info_false)
    assert.contains("max_redirects=0", info_false)

    local opts_true = vim.deepcopy(config.defaults)
    opts_true.scripts.enabled = true
    opts_true.max_redirects = 50

    local rec_true, deps_true = make_deps({ options = opts_true })
    health_mod.check(deps_true)
    assert.equals(0, #rec_true.error)
    assert.equals(0, #rec_true.warn)
    local info_true = table.concat(rec_true.info, "\n")
    assert.contains("scripts.enabled=true", info_true)
    assert.contains("max_redirects=50", info_true)
  end)

  ctx.it("warns on non-integer max_redirects, NaN, and infinite timeout_ms", function()
    local opts1 = vim.deepcopy(config.defaults)
    opts1.timeout_ms = math.huge
    opts1.max_redirects = 1.5
    local rec1, deps1 = make_deps({ options = opts1 })
    health_mod.check(deps1)
    assert.equals(2, #rec1.warn)
    assert.contains("timeout_ms", rec1.warn[1].msg)
    assert.contains("max_redirects", rec1.warn[2].msg)

    local opts2 = vim.deepcopy(config.defaults)
    opts2.timeout_ms = 0 / 0
    opts2.max_redirects = 0 / 0
    local rec2, deps2 = make_deps({ options = opts2 })
    health_mod.check(deps2)
    assert.equals(2, #rec2.warn)
    assert.contains("timeout_ms", rec2.warn[1].msg)
    assert.contains("max_redirects", rec2.warn[2].msg)
  end)

  ctx.it("reports error on old Neovim version and warn on CLI probe failure", function()
    local rec, deps = make_deps({
      has = function()
        return 0
      end,
      version = function()
        return { major = 0, minor = 9, patch = 5 }
      end,
      run_probe = function()
        return false, "unexpected exit code 2"
      end,
    })
    health_mod.check(deps)

    assert.equals(1, #rec.error)
    assert.contains("Neovim >= 0.10 is required", rec.error[1].msg)
    assert.equals(1, #rec.warn)
    assert.contains("CLI binary failed health probe", rec.warn[1].msg)
  end)

  ctx.it("reports missing prebuilt installer tools on Unix and skips on Windows", function()
    local rec_unix, deps_unix = make_deps({
      is_win = false,
      executable = function()
        return 0
      end,
    })
    health_mod.check(deps_unix)
    local info_unix = table.concat(rec_unix.info, "\n")
    assert.contains("curl, tar, sha256sum/shasum", info_unix)

    local rec_win, deps_win = make_deps({
      is_win = true,
      executable = function()
        return 0
      end,
    })
    health_mod.check(deps_win)
    local info_win = table.concat(rec_win.info, "\n")
    assert.is_nil(info_win:find("Optional tools for prebuilt binary installation", 1, true))
  end)

  ctx.it("exercises default_run_probe across exit 0, CLI JSON stderr, non-JSON failure, and spawn failure", function()
    local ok_bin = h.write_mock_script(tmp_dir, "ok.sh", "#!/bin/sh\nexit 0\n")
    local rec_ok, deps_ok = make_deps({
      resolve_binary = function()
        return ok_bin, nil
      end,
    })
    deps_ok.run_probe = nil
    health_mod.check(deps_ok)
    assert.equals(0, #rec_ok.warn)
    assert.contains("CLI binary is executable", table.concat(rec_ok.ok, "\n"))

    local json_bin = h.write_mock_script(
      tmp_dir,
      "json_err.sh",
      '#!/bin/sh\nprintf \'{"error":{"code":"INVALID_ARGS","message":"missing"}}\\n\' >&2\nexit 1\n'
    )
    local rec_json, deps_json = make_deps({
      resolve_binary = function()
        return json_bin, nil
      end,
    })
    deps_json.run_probe = nil
    health_mod.check(deps_json)
    assert.equals(0, #rec_json.warn)
    assert.contains("CLI binary is executable", table.concat(rec_json.ok, "\n"))

    local fail_bin = h.write_mock_script(tmp_dir, "fail.sh", "#!/bin/sh\nprintf 'boom\\n' >&2\nexit 2\n")
    local rec_fail, deps_fail = make_deps({
      resolve_binary = function()
        return fail_bin, nil
      end,
    })
    deps_fail.run_probe = nil
    health_mod.check(deps_fail)
    assert.equals(1, #rec_fail.warn)
    assert.contains("unexpected exit code 2: boom", rec_fail.warn[1].msg)

    local rec_spawn, deps_spawn = make_deps({
      resolve_binary = function()
        return tmp_dir .. "/does-not-exist", nil
      end,
    })
    deps_spawn.run_probe = nil
    health_mod.check(deps_spawn)
    assert.equals(1, #rec_spawn.warn)
    assert.contains("failed to spawn process", rec_spawn.warn[1].msg)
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
