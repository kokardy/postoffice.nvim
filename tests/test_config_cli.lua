local h = require("tests.helpers")
local assert = h.assert
local config = require("postoffice.config")
local cli = require("postoffice.cli")

return h.suite("config & cli", function(ctx)
  local tmp_dir

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
  end)

  ctx.after_each(function()
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ctx.it("config.setup uses expected default values", function()
    config.setup()
    assert.is_nil(config.options.cli_path)
    assert.equals("vsplit", config.options.split_direction)
    assert.equals(30000, config.options.timeout_ms)
    assert.is_false(config.options.insecure)
    assert.is_false(config.options.allow_collection_insecure)
    assert.is_nil(config.options.env_search_dirs)
    assert.equals({ enabled = true }, config.options.diagnostics)
    assert.equals({
      max_inline_bytes = 262144,
      max_response_bytes = 52428800,
      output_dir = nil,
      max_age_days = 7,
      max_files = 100,
      extra_extensions = {},
    }, config.options.response_body)
    assert.equals({
      body = "1",
      headers = "2",
      request = "3",
      verbose = "4",
      tests = "5",
      next_view = "<Tab>",
      prev_view = "<S-Tab>",
      save = "s",
      close = "q",
    }, config.options.response_keymaps)
  end)

  ctx.it("config.setup deep-merges nested options without mutating defaults", function()
    config.setup({
      split_direction = "split",
      timeout_ms = 5000,
      insecure = true,
      allow_collection_insecure = true,
      env_search_dirs = { "/tmp/envs" },
      diagnostics = {
        enabled = false,
      },
      response_body = {
        max_inline_bytes = 65536,
        max_response_bytes = 10485760,
        output_dir = "/tmp/custom-bodies",
        max_age_days = 14,
        max_files = 50,
        extra_extensions = { ".html" },
      },
      response_keymaps = {
        close = "Q",
        next_view = "L",
      },
    })

    assert.equals("split", config.options.split_direction)
    assert.equals(5000, config.options.timeout_ms)
    assert.is_true(config.options.insecure)
    assert.is_true(config.options.allow_collection_insecure)
    assert.equals({ "/tmp/envs" }, config.options.env_search_dirs)
    assert.equals({ enabled = false }, config.options.diagnostics)
    assert.equals({
      max_inline_bytes = 65536,
      max_response_bytes = 10485760,
      output_dir = "/tmp/custom-bodies",
      max_age_days = 14,
      max_files = 50,
      extra_extensions = { ".html" },
    }, config.options.response_body)
    assert.equals("Q", config.options.response_keymaps.close)
    assert.equals("L", config.options.response_keymaps.next_view)
    assert.equals("1", config.options.response_keymaps.body)
    assert.equals("2", config.options.response_keymaps.headers)
    assert.equals("<S-Tab>", config.options.response_keymaps.prev_view)

    -- defaults must remain untouched and subsequent setup({}) resets options
    assert.equals("q", config.defaults.response_keymaps.close)
    assert.equals("vsplit", config.defaults.split_direction)
    assert.is_true(config.defaults.diagnostics.enabled)
    assert.is_false(config.defaults.allow_collection_insecure)
    assert.equals(262144, config.defaults.response_body.max_inline_bytes)
    assert.is_nil(config.defaults.response_body.output_dir)
    assert.equals(7, config.defaults.response_body.max_age_days)
    assert.equals(100, config.defaults.response_body.max_files)
    assert.equals({}, config.defaults.response_body.extra_extensions)
    config.setup({})
    assert.is_false(config.options.allow_collection_insecure)
    assert.equals("q", config.options.response_keymaps.close)
    assert.equals("vsplit", config.options.split_direction)
    assert.equals(30000, config.options.timeout_ms)
    assert.equals({ enabled = true }, config.options.diagnostics)
    assert.equals({
      max_inline_bytes = 262144,
      max_response_bytes = 52428800,
      output_dir = nil,
      max_age_days = 7,
      max_files = 100,
      extra_extensions = {},
    }, config.options.response_body)
  end)

  ctx.it("cli.resolve_binary returns configured executable cli_path", function()
    local script = h.write_mock_script(tmp_dir, "fake-cli", "#!/usr/bin/env bash\nexit 0\n")
    config.setup({ cli_path = script })

    local bin, err = cli.resolve_binary()
    assert.equals(script, bin)
    assert.is_nil(err)
  end)

  ctx.it("cli.resolve_binary returns error for missing or non-executable cli_path", function()
    local missing = tmp_dir .. "/does-not-exist"
    config.setup({ cli_path = missing })
    local bin1, err1 = cli.resolve_binary()
    assert.is_nil(bin1)
    assert.contains("指定された cli_path が実行可能ではありません", err1)
    assert.contains(missing, err1)

    local non_exec = tmp_dir .. "/plain-file"
    h.write_file(non_exec, "#!/usr/bin/env bash\nexit 0\n")
    config.setup({ cli_path = non_exec })
    local bin2, err2 = cli.resolve_binary()
    assert.is_nil(bin2)
    assert.contains("指定された cli_path が実行可能ではありません", err2)
  end)

  ctx.it("cli.run_sync handles stdout and stdin on success", function()
    local script = h.write_mock_script(
      tmp_dir,
      "echo-cli",
      [[#!/usr/bin/env bash
set -euo pipefail
body="$(cat)"
printf 'args=%s|stdin=%s\n' "$*" "$body"
]]
    )
    config.setup({ cli_path = script })

    local stdout, err = cli.run_sync({ "run", "--index", "2" }, "hello-toml")
    assert.is_nil(err)
    assert.equals("args=run --index 2|stdin=hello-toml\n", stdout)
  end)

  ctx.it("cli.run_sync parses JSON error.message and plain/empty stderr", function()
    local script = h.write_mock_script(
      tmp_dir,
      "err-cli",
      [[#!/usr/bin/env bash
case "${1:-}" in
  json)
    printf '{"error":{"code":"ERR_PARSE","message":"invalid request index"}}\n' >&2
    exit 1
    ;;
  plain)
    printf 'plain stderr failure\n' >&2
    exit 2
    ;;
  empty)
    exit 3
    ;;
esac
]]
    )
    config.setup({ cli_path = script })

    local out1, err1 = cli.run_sync({ "json" })
    assert.is_nil(out1)
    assert.equals("invalid request index", err1)

    local out2, err2 = cli.run_sync({ "plain" })
    assert.is_nil(out2)
    assert.equals("plain stderr failure", err2)

    local out3, err3 = cli.run_sync({ "empty" })
    assert.is_nil(out3)
    assert.equals("postoffice CLI が異常終了しました (code=3)", err3)
  end)

  ctx.it("cli.run_async delivers stdout and JSON error.message asynchronously", function()
    local script = h.write_mock_script(
      tmp_dir,
      "async-cli",
      [[#!/usr/bin/env bash
if [ "${1:-}" = "ok" ]; then
  body="$(cat)"
  printf '{"ok":true,"echo":%q}\n' "$body"
  exit 0
fi
printf '{"error":{"message":"async json error"}}\n' >&2
exit 1
]]
    )
    config.setup({ cli_path = script })

    local done1 = false
    local out1, err1
    cli.run_async({ "ok" }, "payload", function(stdout, err)
      out1 = stdout
      err1 = err
      done1 = true
    end)
    assert.is_true(vim.wait(3000, function()
      return done1
    end, 10), "run_async success timed out")
    assert.is_nil(err1)
    assert.contains('"ok":true', out1)
    assert.contains("payload", out1)

    local done2 = false
    local out2, err2
    cli.run_async({ "fail" }, nil, function(stdout, err)
      out2 = stdout
      err2 = err
      done2 = true
    end)
    assert.is_true(vim.wait(3000, function()
      return done2
    end, 10), "run_async error timed out")
    assert.is_nil(out2)
    assert.equals("async json error", err2)

    -- Invalid cli_path still invokes callback asynchronously with error
    config.setup({ cli_path = tmp_dir .. "/missing" })
    local done3 = false
    local out3, err3
    cli.run_async({ "ok" }, nil, function(stdout, err)
      out3 = stdout
      err3 = err
      done3 = true
    end)
    assert.is_true(vim.wait(3000, function()
      return done3
    end, 10), "run_async missing cli_path timed out")
    assert.is_nil(out3)
    assert.contains("指定された cli_path が実行可能ではありません", err3)
  end)

  ctx.it("postoffice.run forwards cache response-body-dir, cleanup, retention, and extra_extensions flags", function()
    vim.notify = function() end
    local postoffice = require("postoffice")
    local treesitter = require("postoffice.treesitter")

    local captured_file = tmp_dir .. "/captured-args-cache.txt"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "capture-cli-cache",
      string.format(
        [[#!/usr/bin/env bash
printf '%%s\n' "$@" >> %q
printf '%%s\n' '---' >> %q
printf '{"status_code":200,"status_text":"200 OK","headers":[],"body":"ok","request":{"method":"GET","url":"https://example.com","headers":[]},"warnings":[]}\n'
]],
        captured_file,
        captured_file
      )
    )

    local toml_file = tmp_dir .. "/req-cache.toml"
    h.write_file(toml_file, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n')
    vim.cmd.edit(vim.fn.fnameescape(toml_file))
    local bufnr = vim.api.nvim_get_current_buf()

    local orig_get_request_index = treesitter.get_request_index
    treesitter.get_request_index = function()
      return 0, nil
    end

    local ok_exec, exec_err = pcall(function()
      -- Default: stdpath("cache")/postoffice/responses + --response-body-cleanup + 7 days / 100 files
      config.setup({ cli_path = mock_cli })
      local done1, err1 = false, nil
      postoffice.run(function(_, err)
        err1 = err
        done1 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done1
      end, 10), "run with default response_body timed out")
      assert.is_nil(err1)

      local args_default = h.read_file(captured_file)
      local expected_cache_dir = vim.fs.joinpath(vim.fn.stdpath("cache"), "postoffice", "responses")
      assert.contains("--response-body-dir\n" .. expected_cache_dir, args_default)
      assert.contains("--response-body-cleanup", args_default)
      assert.contains("--response-body-max-age-days\n7", args_default)
      assert.contains("--response-body-max-files\n100", args_default)
      assert.contains("--max-response-bytes\n52428800", args_default)
      assert.is_nil(args_default:find("--response-body-extra-extensions", 1, true))

      -- Custom output_dir + extra_extensions: no --response-body-cleanup
      h.write_file(captured_file, "")
      local custom_dir = tmp_dir .. "/custom-cache"
      config.setup({
        cli_path = mock_cli,
        response_body = {
          max_response_bytes = 1048576,
          output_dir = custom_dir,
          max_age_days = 3,
          max_files = 25,
          extra_extensions = { ".html", "svg" },
        },
      })
      local done2, err2 = false, nil
      postoffice.run(function(_, err)
        err2 = err
        done2 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done2
      end, 10), "run with custom response_body timed out")
      assert.is_nil(err2)

      local args_custom = h.read_file(captured_file)
      assert.contains("--response-body-dir\n" .. vim.fn.fnamemodify(custom_dir, ":p"), args_custom)
      assert.is_nil(args_custom:find("--response-body-cleanup", 1, true))
      assert.contains("--max-response-bytes\n1048576", args_custom)
      assert.contains("--response-body-max-age-days\n3", args_custom)
      assert.contains("--response-body-max-files\n25", args_custom)
      assert.contains("--response-body-extra-extensions\n.html,svg", args_custom)

      -- Whitespace-only output_dir falls back to default cache dir + cleanup
      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        response_body = {
          output_dir = "   ",
        },
      })
      local done3, err3 = false, nil
      postoffice.run(function(_, err)
        err3 = err
        done3 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done3
      end, 10), "run with whitespace output_dir timed out")
      assert.is_nil(err3)

      local args_ws = h.read_file(captured_file)
      assert.contains("--response-body-dir\n" .. expected_cache_dir, args_ws)
      assert.contains("--response-body-cleanup", args_ws)
    end)

    treesitter.get_request_index = orig_get_request_index
    h.delete_buf(bufnr)
    assert.is_true(ok_exec, exec_err)
  end)

  ctx.it("postoffice.run and copy_curl forward --allow-collection-insecure only when enabled", function()
    vim.notify = function() end
    local postoffice = require("postoffice")
    local curl = require("postoffice.curl")
    local treesitter = require("postoffice.treesitter")

    local captured_file = tmp_dir .. "/captured-args.txt"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "capture-cli",
      string.format(
        [[#!/usr/bin/env bash
printf '%%s\n' "$@" >> %q
printf '%%s\n' '---' >> %q
printf '{"status_code":200,"status_text":"200 OK","headers":[],"body":"ok","request":{"method":"GET","url":"https://example.com","headers":[]},"warnings":[]}\n'
]],
        captured_file,
        captured_file
      )
    )

    local toml_file = tmp_dir .. "/req.toml"
    h.write_file(toml_file, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n')
    vim.cmd.edit(vim.fn.fnameescape(toml_file))
    local bufnr = vim.api.nvim_get_current_buf()

    local orig_get_request_index = treesitter.get_request_index
    treesitter.get_request_index = function()
      return 0, nil
    end

    local ok_exec, exec_err = pcall(function()
      -- Default: allow_collection_insecure = false
      config.setup({ cli_path = mock_cli })
      local done1, err1 = false, nil
      postoffice.run(function(_, err)
        err1 = err
        done1 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done1
      end, 10), "run with default config timed out")
      assert.is_nil(err1)

      local done2, err2 = false, nil
      curl.copy(bufnr, false, function(_, err)
        err2 = err
        done2 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done2
      end, 10), "curl.copy with default config timed out")
      assert.is_nil(err2)

      local args_default = h.read_file(captured_file)
      local _, default_runs = args_default:gsub("\n%-%-%-\n", "")
      assert.equals(2, default_runs)
      assert.is_nil(args_default:find("--allow-collection-insecure", 1, true))

      -- Opt-in: allow_collection_insecure = true
      h.write_file(captured_file, "")
      config.setup({ cli_path = mock_cli, allow_collection_insecure = true })
      local done3, err3 = false, nil
      postoffice.run(function(_, err)
        err3 = err
        done3 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done3
      end, 10), "run with allow_collection_insecure=true timed out")
      assert.is_nil(err3)

      local done4, err4 = false, nil
      curl.copy(bufnr, false, function(_, err)
        err4 = err
        done4 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done4
      end, 10), "curl.copy with allow_collection_insecure=true timed out")
      assert.is_nil(err4)

      local args_optin = h.read_file(captured_file)
      local _, count = args_optin:gsub("%-%-allow%-collection%-insecure", "")
      assert.equals(2, count)
    end)

    treesitter.get_request_index = orig_get_request_index
    h.delete_buf(bufnr)
    assert.is_true(ok_exec, exec_err)
  end)
end)
