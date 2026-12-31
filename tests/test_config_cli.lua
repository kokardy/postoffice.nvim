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
    assert.is_false(config.options.allow_external_files)
    assert.equals("auto", config.options.curl_shell)
    assert.equals(10, config.options.max_redirects)
    assert.is_nil(config.options.env_search_dirs)
    assert.equals({ enabled = true }, config.options.diagnostics)
    assert.equals({ enabled = true, hover = true }, config.options.lsp)
    assert.equals({ enabled = "ask" }, config.options.scripts)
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
      max_redirects = 5,
      insecure = true,
      allow_collection_insecure = true,
      allow_external_files = true,
      curl_shell = "powershell",
      env_search_dirs = { "/tmp/envs" },
      diagnostics = {
        enabled = false,
      },
      lsp = {
        hover = false,
      },
      scripts = {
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
    assert.equals(5, config.options.max_redirects)
    assert.is_true(config.options.insecure)
    assert.is_true(config.options.allow_collection_insecure)
    assert.is_true(config.options.allow_external_files)
    assert.equals("powershell", config.options.curl_shell)
    assert.equals({ "/tmp/envs" }, config.options.env_search_dirs)
    assert.equals({ enabled = false }, config.options.diagnostics)
    assert.equals({ enabled = true, hover = false }, config.options.lsp)
    assert.equals({ enabled = false }, config.options.scripts)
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
    assert.is_true(config.defaults.lsp.enabled)
    assert.is_true(config.defaults.lsp.hover)
    assert.is_false(config.defaults.allow_collection_insecure)
    assert.is_false(config.defaults.allow_external_files)
    assert.equals("auto", config.defaults.curl_shell)
    assert.equals("ask", config.defaults.scripts.enabled)
    assert.equals(262144, config.defaults.response_body.max_inline_bytes)
    assert.is_nil(config.defaults.response_body.output_dir)
    assert.equals(7, config.defaults.response_body.max_age_days)
    assert.equals(100, config.defaults.response_body.max_files)
    assert.equals({}, config.defaults.response_body.extra_extensions)
    config.setup({})
    assert.is_false(config.options.allow_collection_insecure)
    assert.is_false(config.options.allow_external_files)
    assert.equals("auto", config.options.curl_shell)
    assert.equals({ enabled = "ask" }, config.options.scripts)
    assert.equals("q", config.options.response_keymaps.close)
    assert.equals("vsplit", config.options.split_direction)
    assert.equals(30000, config.options.timeout_ms)
    assert.equals(10, config.options.max_redirects)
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
    assert.contains("Configured cli_path is not executable", err1)
    assert.contains(missing, err1)

    local non_exec = tmp_dir .. "/plain-file"
    h.write_file(non_exec, "#!/usr/bin/env bash\nexit 0\n")
    config.setup({ cli_path = non_exec })
    local bin2, err2 = cli.resolve_binary()
    assert.is_nil(bin2)
    assert.contains("Configured cli_path is not executable", err2)
  end)

  ctx.it("cli._is_untrusted_windows_binary detects cwd/buffer-dir hijack paths accurately", function()
    local cwd = [[C:\work\repo]]
    local dirs = { cwd }

    assert.is_true(cli._is_untrusted_windows_binary([[C:\work\repo\postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[c:/work/REPO/bin/postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[\\?\C:\work\repo\postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[\\.\C:\work\repo\postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[.\postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[..\repo\postoffice.exe]], dirs, cwd))
    -- ドライブ相対パス / ルート相対パス
    assert.is_true(cli._is_untrusted_windows_binary([[C:postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[C:../repo/postoffice.exe]], dirs, cwd))
    assert.is_true(cli._is_untrusted_windows_binary([[\work\repo\postoffice.exe]], dirs, cwd))
    assert.is_false(cli._is_untrusted_windows_binary([[D:postoffice.exe]], dirs, cwd))
    assert.is_false(cli._is_untrusted_windows_binary([[C:../other/postoffice.exe]], dirs, cwd))
    assert.is_false(cli._is_untrusted_windows_binary([[\other\postoffice.exe]], dirs, cwd))

    -- UNC パス・\\?\UNC\・共有ルート越えの .. 境界
    assert.is_true(
      cli._is_untrusted_windows_binary([[\\server\share\repo\postoffice.exe]], { [[\\server\share\repo]] }, cwd)
    )
    assert.is_true(
      cli._is_untrusted_windows_binary([[\\?\UNC\server\share\repo\postoffice.exe]], { [[\\server\share\repo]] }, cwd)
    )
    assert.is_false(
      cli._is_untrusted_windows_binary(
        [[\\server\share\repo\..\..\..\other\postoffice.exe]],
        { [[\\server\share\repo]] },
        cwd
      )
    )
    assert.is_true(
      cli._is_untrusted_windows_binary(
        [[\\server\share\repo\..\..\..\other\postoffice.exe]],
        { [[\\server\share]] },
        cwd
      )
    )
    assert.is_false(cli._is_untrusted_windows_binary([[\\server\share\repo\postoffice.exe]], { [[//]] }, cwd))

    -- uv.fs_realpath によるシンボリックリンク先および相対パス解決基準 (cwd) の検証
    local uv = vim.uv or vim.loop
    local orig_realpath = uv.fs_realpath
    local seen_realpath_targets = {}
    uv.fs_realpath = function(target)
      table.insert(seen_realpath_targets, target)
      if target == [[Z:\safe\postoffice.exe]] then
        return [[C:\work\repo\real-postoffice.exe]]
      end
      if target == [[C:\work\repo/link-bin.exe]] then
        return [[C:\work\repo\sub\target.exe]]
      end
      return orig_realpath(target)
    end
    local ok_rp, rp_err = pcall(function()
      assert.is_true(cli._is_untrusted_windows_binary([[Z:\safe\postoffice.exe]], dirs, cwd))
      assert.is_true(cli._is_untrusted_windows_binary([[link-bin.exe]], dirs, cwd))
      local found_cwd_joined = false
      for _, seen in ipairs(seen_realpath_targets) do
        if seen == [[C:\work\repo/link-bin.exe]] then
          found_cwd_joined = true
          break
        end
      end
      assert.is_true(found_cwd_joined, "relative binary path should be resolved against cwd for fs_realpath")
    end)
    uv.fs_realpath = orig_realpath
    if not ok_rp then
      error(rp_err, 0)
    end

    -- プレフィックス部分一致の別ディレクトリやシステム領域は誤検知しないこと
    assert.is_false(cli._is_untrusted_windows_binary([[C:\work\repo-tools\postoffice.exe]], dirs, cwd))
    assert.is_false(cli._is_untrusted_windows_binary([[C:\Program Files\postoffice\postoffice.exe]], dirs, cwd))
  end)

  ctx.it("cli.resolve_binary blocks untrusted Windows exepath fallback while allowing safe and explicit paths", function()
    local orig_has = vim.fn.has
    local orig_executable = vim.fn.executable
    local orig_exepath = vim.fn.exepath
    local orig_getcwd = vim.fn.getcwd
    local orig_fnamemodify = vim.fn.fnamemodify
    local orig_buf_name = vim.api.nvim_buf_get_name
    local orig_buf_base = vim.b.postoffice_base_dir

    local win_mode = true
    local mock_exepath = ""
    local mock_cwd = [[C:\work\repo]]
    local mock_bufname = ""
    local mock_buf_dir = ""
    local exec_map = {}

    vim.fn.has = function(feature)
      if feature == "win32" or feature == "win64" then
        return win_mode and 1 or 0
      end
      return orig_has(feature)
    end
    vim.fn.executable = function(p)
      if exec_map[p] ~= nil then
        return exec_map[p]
      end
      if type(p) == "string" and (p:match("postoffice%.exe$") or p:match("/bin/postoffice$")) then
        return 0
      end
      return orig_executable(p)
    end
    vim.fn.exepath = function(name)
      if name == "postoffice.exe" or name == "postoffice" then
        return mock_exepath
      end
      return orig_exepath(name)
    end
    vim.fn.getcwd = function()
      return mock_cwd
    end
    vim.fn.fnamemodify = function(p, mod)
      if p == mock_bufname and mod == ":p:h" and mock_buf_dir ~= "" then
        return mock_buf_dir
      end
      return orig_fnamemodify(p, mod)
    end
    vim.api.nvim_buf_get_name = function(bufnr)
      if bufnr == 0 then
        return mock_bufname
      end
      return orig_buf_name(bufnr)
    end

    local ok, run_err = pcall(function()
      -- 1. Windows で cwd 配下の postoffice.exe が exepath で返された場合は拒否
      mock_exepath = [[C:\work\repo\postoffice.exe]]
      exec_map[mock_exepath] = 1
      local b1, e1 = cli.resolve_binary()
      assert.is_nil(b1)
      assert.contains("security reasons", e1)
      assert.contains("postoffice.exe", e1)

      -- 2. postoffice_base_dir 配下の postoffice.exe も拒否
      vim.b.postoffice_base_dir = [[D:\untrusted\collection]]
      mock_exepath = [[D:\untrusted\collection\bin\postoffice.exe]]
      exec_map[mock_exepath] = 1
      local b2, e2 = cli.resolve_binary()
      assert.is_nil(b2)
      assert.contains("security reasons", e2)
      vim.b.postoffice_base_dir = nil

      -- 3. postoffice:// URI バッファで postoffice_base_dir 設定前でも URI 先のディレクトリ配下なら拒否
      mock_bufname = "postoffice:///F:/uri-opened/collection.json"
      mock_exepath = [[F:\uri-opened\postoffice.exe]]
      exec_map[mock_exepath] = 1
      local b_uri, e_uri = cli.resolve_binary()
      assert.is_nil(b_uri)
      assert.contains("security reasons", e_uri)
      mock_bufname = ""

      -- 4. 通常バッファのディレクトリ配下の postoffice.exe も拒否
      mock_bufname = [[E:\opened\project\req.toml]]
      mock_buf_dir = [[E:\opened\project]]
      mock_exepath = [[E:\opened\project\postoffice.exe]]
      exec_map[mock_exepath] = 1
      local b3, e3 = cli.resolve_binary()
      assert.is_nil(b3)
      assert.contains("security reasons", e3)
      mock_bufname = ""
      mock_buf_dir = ""

      -- 5. 外部の安全なパス（Program Files / プレフィックス隣接別ディレクトリ）は許可
      for _, safe_bin in ipairs({
        [[C:\Program Files\postoffice\postoffice.exe]],
        [[C:\work\repo-tools\postoffice.exe]],
      }) do
        mock_exepath = safe_bin
        exec_map[safe_bin] = 1
        local b_safe, e_safe = cli.resolve_binary()
        assert.equals(safe_bin, b_safe)
        assert.is_nil(e_safe)
      end

      -- 6. 明示的な cli_path 指定は cwd 配下でも許可
      local explicit_bin = [[C:\work\repo\postoffice.exe]]
      exec_map[explicit_bin] = 1
      config.setup({ cli_path = explicit_bin })
      local b_exp, e_exp = cli.resolve_binary()
      assert.equals(explicit_bin, b_exp)
      assert.is_nil(e_exp)
      config.setup({})

      -- 7. 非 Windows 環境では exepath フォールバックがブロックされないこと
      win_mode = false
      mock_cwd = tmp_dir
      mock_exepath = tmp_dir .. "/postoffice"
      exec_map[mock_exepath] = 1
      local b_unix, e_unix = cli.resolve_binary()
      assert.equals(mock_exepath, b_unix)
      assert.is_nil(e_unix)
    end)

    vim.fn.has = orig_has
    vim.fn.executable = orig_executable
    vim.fn.exepath = orig_exepath
    vim.fn.getcwd = orig_getcwd
    vim.fn.fnamemodify = orig_fnamemodify
    vim.api.nvim_buf_get_name = orig_buf_name
    vim.b.postoffice_base_dir = orig_buf_base

    if not ok then
      error(run_err, 0)
    end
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
    assert.equals("postoffice CLI exited abnormally (code=3)", err3)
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
    assert.contains("Configured cli_path is not executable", err3)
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
      assert.contains("--max-redirects\n10", args_default)
      assert.is_nil(args_default:find("--response-body-extra-extensions", 1, true))

      -- Custom output_dir + extra_extensions: no --response-body-cleanup
      h.write_file(captured_file, "")
      local custom_dir = tmp_dir .. "/custom-cache"
      config.setup({
        cli_path = mock_cli,
        max_redirects = 0,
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
      assert.contains("--max-redirects\n0", args_custom)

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

      -- Negative and non-numeric max_redirects clamp/fallback safely
      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        max_redirects = -5,
      })
      local done4, err4 = false, nil
      postoffice.run(function(_, err)
        err4 = err
        done4 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done4
      end, 10))
      assert.is_nil(err4)
      assert.contains("--max-redirects\n0", h.read_file(captured_file))

      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        max_redirects = "invalid",
      })
      local done5, err5 = false, nil
      postoffice.run(function(_, err)
        err5 = err
        done5 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done5
      end, 10))
      assert.is_nil(err5)
      assert.contains("--max-redirects\n10", h.read_file(captured_file))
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

  ctx.it("postoffice.run and copy_curl handle scripts.enabled ask/true/false and allow_external_files", function()
    vim.notify = function() end
    local postoffice = require("postoffice")
    local curl = require("postoffice.curl")
    local treesitter = require("postoffice.treesitter")

    local captured_file = tmp_dir .. "/captured-sec-args.txt"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "capture-sec-cli",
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

    local plain_toml = tmp_dir .. "/plain.toml"
    local scripted_toml = tmp_dir .. "/scripted.toml"
    h.write_file(plain_toml, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n')
    h.write_file(
      scripted_toml,
      '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n\n[request.scripts]\nprerequest = "pm.variables.set(\\"x\\", \\"1\\");"\n'
    )

    local orig_get_request_index = treesitter.get_request_index
    local orig_ui_select = vim.ui.select
    treesitter.get_request_index = function()
      return 0, nil
    end

    local created_bufs = {}
    local ok_exec, exec_err = pcall(function()
      -- 1. scripts.enabled = "ask" on plain buffer: no prompt, passes --disable-scripts
      vim.cmd.edit(vim.fn.fnameescape(plain_toml))
      local plain_buf = vim.api.nvim_get_current_buf()
      table.insert(created_bufs, plain_buf)

      local select_calls = 0
      vim.ui.select = function(_, _, _)
        select_calls = select_calls + 1
      end
      config.setup({ cli_path = mock_cli })
      local done1, err1 = false, nil
      postoffice.run(function(_, err)
        err1 = err
        done1 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done1
      end, 10))
      assert.is_nil(err1)
      assert.equals(0, select_calls)
      local plain_args = h.read_file(captured_file)
      assert.contains("--disable-scripts", plain_args)
      assert.is_nil(plain_args:find("--allow-external-files", 1, true))

      -- 2. scripts.enabled = "ask" on scripted buffer: cancel aborts execution
      vim.cmd.edit(vim.fn.fnameescape(scripted_toml))
      local scripted_buf = vim.api.nvim_get_current_buf()
      table.insert(created_bufs, scripted_buf)

      h.write_file(captured_file, "")
      vim.ui.select = function(_, _, on_choice)
        select_calls = select_calls + 1
        on_choice(nil)
      end
      local done_cancel, err_cancel = false, nil
      postoffice.run(function(_, err)
        err_cancel = err
        done_cancel = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done_cancel
      end, 10))
      assert.equals("Cancelled", err_cancel)
      assert.equals(1, select_calls)
      assert.equals("", h.read_file(captured_file))

      -- 3. "ask" allow_session remembers trust for subsequent runs
      vim.ui.select = function(choices, _, on_choice)
        select_calls = select_calls + 1
        on_choice(choices[1]) -- allow_session
      end
      local done2, err2 = false, nil
      postoffice.run(function(_, err)
        err2 = err
        done2 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done2
      end, 10))
      assert.is_nil(err2)
      assert.equals(2, select_calls)
      assert.is_nil(h.read_file(captured_file):find("--disable-scripts", 1, true))

      -- 2nd run uses cached trust without prompting again
      h.write_file(captured_file, "")
      local done3, err3 = false, nil
      postoffice.run(function(_, err)
        err3 = err
        done3 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done3
      end, 10))
      assert.is_nil(err3)
      assert.equals(2, select_calls)
      assert.is_nil(h.read_file(captured_file):find("--disable-scripts", 1, true))

      -- 4. Reset trust and test deny_session
      h.reset_postoffice_state()
      config.setup({ cli_path = mock_cli })
      h.write_file(captured_file, "")
      vim.ui.select = function(choices, _, on_choice)
        select_calls = select_calls + 1
        on_choice(choices[4]) -- deny_session
      end
      local done4, err4 = false, nil
      postoffice.run(function(_, err)
        err4 = err
        done4 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done4
      end, 10))
      assert.is_nil(err4)
      assert.equals(3, select_calls)
      assert.contains("--disable-scripts", h.read_file(captured_file))

      -- 2nd run uses cached deny without prompting
      h.write_file(captured_file, "")
      local done5, err5 = false, nil
      postoffice.run(function(_, err)
        err5 = err
        done5 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done5
      end, 10))
      assert.is_nil(err5)
      assert.equals(3, select_calls)
      assert.contains("--disable-scripts", h.read_file(captured_file))

      -- 4b. allow_once / deny_once / unknown choice do not cache session trust
      h.reset_postoffice_state()
      config.setup({ cli_path = mock_cli })
      h.write_file(captured_file, "")
      local calls_once = 0
      vim.ui.select = function(choices, _, on_choice)
        calls_once = calls_once + 1
        if calls_once == 1 then
          on_choice(choices[2]) -- allow_once
        elseif calls_once == 2 then
          on_choice(choices[3]) -- deny_once
        else
          on_choice({ id = "unexpected", label = "unknown" })
        end
      end
      local d_ao, e_ao = false, nil
      postoffice.run(function(_, err)
        e_ao = err
        d_ao = true
      end)
      assert.is_true(vim.wait(3000, function()
        return d_ao
      end, 10))
      assert.is_nil(e_ao)
      assert.is_nil(h.read_file(captured_file):find("--disable-scripts", 1, true))

      h.write_file(captured_file, "")
      local d_do, e_do = false, nil
      postoffice.run(function(_, err)
        e_do = err
        d_do = true
      end)
      assert.is_true(vim.wait(3000, function()
        return d_do
      end, 10))
      assert.is_nil(e_do)
      assert.contains("--disable-scripts", h.read_file(captured_file))

      h.write_file(captured_file, "")
      local d_uk, e_uk = false, nil
      postoffice.run(function(_, err)
        e_uk = err
        d_uk = true
      end)
      assert.is_true(vim.wait(3000, function()
        return d_uk
      end, 10))
      assert.equals("Cancelled", e_uk)
      assert.equals("", h.read_file(captured_file))
      assert.equals(3, calls_once)

      -- 4c. Inline table / commented header trigger prompt; multiline string body does not
      local inline_toml = tmp_dir .. "/inline_scripts.toml"
      local commented_toml = tmp_dir .. "/commented_scripts.toml"
      local multiline_body_toml = tmp_dir .. "/multiline_body.toml"
      h.write_file(inline_toml, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\nscripts = { prerequest = "pm.variables.set(\\"x\\", \\"1\\")" }\n')
      h.write_file(commented_toml, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n[request.scripts] # inline comment\nprerequest = "pm.variables.set(\\"x\\", \\"1\\")"\n')
      h.write_file(multiline_body_toml, "[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\nbody = '''\n[request.scripts]\nprerequest = \"noop\"\n'''\n")

      for _, fpath in ipairs({ inline_toml, commented_toml }) do
        h.reset_postoffice_state()
        config.setup({ cli_path = mock_cli })
        vim.cmd.edit(vim.fn.fnameescape(fpath))
        local sb = vim.api.nvim_get_current_buf()
        table.insert(created_bufs, sb)
        local prompted = false
        vim.ui.select = function(choices, _, on_choice)
          prompted = true
          on_choice(choices[2])
        end
        local d_sp = false
        postoffice.run(function()
          d_sp = true
        end)
        assert.is_true(vim.wait(3000, function()
          return d_sp
        end, 10))
        assert.is_true(prompted, "expected script prompt for " .. fpath)
      end

      h.reset_postoffice_state()
      config.setup({ cli_path = mock_cli })
      vim.cmd.edit(vim.fn.fnameescape(multiline_body_toml))
      local mb = vim.api.nvim_get_current_buf()
      table.insert(created_bufs, mb)
      local mb_prompted = false
      vim.ui.select = function(_, _, _)
        mb_prompted = true
      end
      h.write_file(captured_file, "")
      local d_mb = false
      postoffice.run(function()
        d_mb = true
      end)
      assert.is_true(vim.wait(3000, function()
        return d_mb
      end, 10))
      assert.is_false(mb_prompted)
      assert.contains("--disable-scripts", h.read_file(captured_file))

      -- 5. scripts.enabled = false / true and allow_external_files = true across run and copy_curl
      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        allow_external_files = true,
        scripts = { enabled = false },
      })
      local done6, err6 = false, nil
      postoffice.run(function(_, err)
        err6 = err
        done6 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done6
      end, 10))
      assert.is_nil(err6)
      local args6 = h.read_file(captured_file)
      assert.contains("--disable-scripts", args6)
      assert.contains("--allow-external-files", args6)

      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        allow_external_files = true,
        scripts = { enabled = true },
      })
      local done7, err7 = false, nil
      postoffice.run(function(_, err)
        err7 = err
        done7 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done7
      end, 10))
      assert.is_nil(err7)
      local done8, err8 = false, nil
      curl.copy(scripted_buf, false, function(_, err)
        err8 = err
        done8 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done8
      end, 10))
      assert.is_nil(err8)
      local args78 = h.read_file(captured_file)
      assert.is_nil(args78:find("--disable-scripts", 1, true))
      local _, ext_count = args78:gsub("%-%-allow%-external%-files", "")
      assert.equals(2, ext_count)
      assert.contains("--shell\nauto", args78)

      h.write_file(captured_file, "")
      config.setup({
        cli_path = mock_cli,
        curl_shell = "powershell",
      })
      local done9, err9 = false, nil
      curl.copy(scripted_buf, false, function(_, err)
        err9 = err
        done9 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done9
      end, 10))
      assert.is_nil(err9)
      assert.contains("--shell\npowershell", h.read_file(captured_file))

      -- Invalid shell error from CLI propagates to curl.copy callback
      local err_shell_cli = h.write_mock_script(
        tmp_dir,
        "err-shell-cli",
        [[#!/usr/bin/env bash
printf '{"error":{"code":"CURL_ERROR","message":"unsupported shell"}}\n' >&2
exit 2
]]
      )
      config.setup({
        cli_path = err_shell_cli,
        curl_shell = "cmd",
      })
      local done10, out10, err10 = false, nil, nil
      curl.copy(scripted_buf, false, function(cmd_out, err)
        out10 = cmd_out
        err10 = err
        done10 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done10
      end, 10))
      assert.is_nil(out10)
      assert.contains("unsupported shell", err10)
    end)

    vim.ui.select = orig_ui_select
    treesitter.get_request_index = orig_get_request_index
    for _, b in ipairs(created_bufs) do
      h.delete_buf(b)
    end
    assert.is_true(ok_exec, exec_err)
  end)

  ctx.it("curl.copy preserves + and \" registers and notifies :PostofficeCopyCurl! hint when unmasked", function()
    local curl = require("postoffice.curl")
    local treesitter = require("postoffice.treesitter")
    local orig_get_request_index = treesitter.get_request_index
    local orig_setreg = vim.fn.setreg

    local mock_cli = h.write_mock_script(
      tmp_dir,
      "curl-notify-cli",
      [[#!/usr/bin/env bash
for a in "$@"; do
  if [ "$a" = "--mask-secrets" ]; then
    printf "curl -g -H 'Authorization: Bearer ********' 'https://example.com'\n"
    exit 0
  fi
done
printf "curl -g -H 'Authorization: Bearer raw-tok' 'https://example.com'\n"
]]
    )
    config.setup({ cli_path = mock_cli })

    local toml_file = tmp_dir .. "/curl-copy-msg.toml"
    h.write_file(toml_file, '[[request]]\nmethod = "GET"\nurl = "https://example.com"\n')
    vim.cmd.edit(vim.fn.fnameescape(toml_file))
    local bufnr = vim.api.nvim_get_current_buf()

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end
    local reg_writes = {}
    vim.fn.setreg = function(reg, val)
      table.insert(reg_writes, { reg = reg, val = val })
    end
    treesitter.get_request_index = function()
      return 0, nil
    end

    local ok, test_err = pcall(function()
      -- 非マスク (:PostofficeCopyCurl): + と " 両方へ書き込み、:PostofficeCopyCurl! を案内
      local done1, out1, err1 = false, nil, nil
      curl.copy(bufnr, false, function(cmd, err)
        out1 = cmd
        err1 = err
        done1 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done1
      end, 10))
      assert.is_nil(err1)
      assert.contains("Bearer raw-tok", out1)
      assert.equals(2, #reg_writes)
      assert.equals("+", reg_writes[1].reg)
      assert.equals('"', reg_writes[2].reg)
      assert.contains(":PostofficeCopyCurl!", notifications[1].msg)

      -- マスク済み (:PostofficeCopyCurl!): secret マスク済み通知
      reg_writes = {}
      notifications = {}
      local done2, out2, err2 = false, nil, nil
      curl.copy(bufnr, true, function(cmd, err)
        out2 = cmd
        err2 = err
        done2 = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done2
      end, 10))
      assert.is_nil(err2)
      assert.contains("********", out2)
      assert.equals(2, #reg_writes)
      assert.contains("secrets masked", notifications[1].msg)
    end)

    vim.fn.setreg = orig_setreg
    treesitter.get_request_index = orig_get_request_index
    h.delete_buf(bufnr)
    if not ok then
      error(test_err, 0)
    end
  end)
end)
