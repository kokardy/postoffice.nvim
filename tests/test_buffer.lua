local h = require("tests.helpers")
local assert = h.assert
local buffer = require("postoffice.buffer")
local config = require("postoffice.config")

return h.suite("buffer", function(ctx)
  local tmp_dir
  local opened_bufs = {}

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    opened_bufs = {}
  end)

  ctx.after_each(function()
    for _, buf in ipairs(opened_bufs) do
      h.delete_buf(buf)
    end
    opened_bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ctx.it("converts between POSIX paths and postoffice:// URIs", function()
    local path = tmp_dir .. "/sample.postman_collection.json"
    local uri = buffer.path_to_uri(path)
    assert.equals("postoffice://" .. path, uri)
    assert.equals(path, buffer.uri_to_path(uri))
  end)

  ctx.it("normalizes Windows-style /C:/... URIs and backslash paths", function()
    local win_upper = buffer.uri_to_path("postoffice:///C:/Users/alice/col.json")
    assert.is_false(vim.startswith(win_upper, "/C:/"))
    assert.equals(vim.fn.fnamemodify("C:/Users/alice/col.json", ":p"), win_upper)

    local win_lower = buffer.uri_to_path("postoffice:///d:/work/col.json")
    assert.is_false(vim.startswith(win_lower, "/d:/"))
    assert.equals(vim.fn.fnamemodify("d:/work/col.json", ":p"), win_lower)

    local orig_fnamemodify = vim.fn.fnamemodify
    vim.fn.fnamemodify = function(p, mod)
      if p == "win_mock" and mod == ":p" then
        return "C:\\Users\\alice\\col.json"
      end
      return orig_fnamemodify(p, mod)
    end
    local ok, uri_or_err = pcall(buffer.path_to_uri, "win_mock")
    vim.fn.fnamemodify = orig_fnamemodify
    assert.is_true(ok, tostring(uri_or_err))
    assert.equals("postoffice:///C:/Users/alice/col.json", uri_or_err)
  end)

  ctx.it("transparently reads and writes postoffice:// buffers via mock CLI", function()
    local col_path = tmp_dir .. "/demo.postman_collection.json"
    h.write_file(col_path, '{"info":{"name":"Initial"}}\n')

    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-postoffice",
      string.format(
        [=[#!/usr/bin/env bash
set -euo pipefail
sub="${1:-}"
conv="${2:-}"
if [ "$sub" = "convert" ] && [ "$conv" = "json-to-toml" ]; then
  printf '%%s\n' "$*" > %q
  cat <<'EOF'
[collection]
name = "Initial"

[[request]]
name = "Ping"
method = "GET"
url = "https://example.com/ping"
EOF
  exit 0
elif [ "$sub" = "convert" ] && [ "$conv" = "toml-to-json" ]; then
  printf '%%s\n' "$*" > %q
  cat > %q
  printf '{"info":{"name":"UpdatedFromToml"}}\n'
  exit 0
fi
printf '{"error":{"message":"unexpected args"}}\n' >&2
exit 1
]=],
        tmp_dir .. "/read_args.txt",
        tmp_dir .. "/write_args.txt",
        tmp_dir .. "/write_stdin.toml"
      )
    )

    config.setup({ cli_path = mock_cli })

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    buffer.open(col_path)
    local bufnr = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, bufnr)

    assert.equals(buffer.path_to_uri(col_path), vim.api.nvim_buf_get_name(bufnr))
    assert.equals("acwrite", vim.bo[bufnr].buftype)
    assert.equals("toml", vim.bo[bufnr].filetype)
    assert.is_false(vim.bo[bufnr].swapfile)
    assert.is_false(vim.bo[bufnr].modified)
    assert.equals(col_path, vim.b[bufnr].postoffice_source_json)
    assert.equals(tmp_dir, vim.b[bufnr].postoffice_base_dir)

    local read_args = h.read_file(tmp_dir .. "/read_args.txt")
    assert.contains("convert json-to-toml --source " .. col_path, read_args)

    local initial_lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
    assert.equals('[collection]', initial_lines[1])
    assert.equals('name = "Initial"', initial_lines[2])

    -- Modify buffer and trigger BufWriteCmd via :write
    vim.api.nvim_buf_set_lines(bufnr, 1, 2, false, { 'name = "Updated"' })
    assert.is_true(vim.bo[bufnr].modified)

    vim.cmd.write()

    assert.is_false(vim.bo[bufnr].modified)
    local saved_json = h.read_file(col_path)
    assert.equals('{"info":{"name":"UpdatedFromToml"}}\n', saved_json)

    local write_args = h.read_file(tmp_dir .. "/write_args.txt")
    assert.contains("convert toml-to-json --source " .. col_path, write_args)

    local stdin_toml = h.read_file(tmp_dir .. "/write_stdin.toml")
    assert.contains('name = "Updated"', stdin_toml)
  end)

  ctx.it("preserves original file on disk when CLI fails during write", function()
    local col_path = tmp_dir .. "/fail.postman_collection.json"
    local original_json = '{"info":{"name":"KeepMe"}}\n'
    h.write_file(col_path, original_json)

    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-fail-write",
      [[#!/usr/bin/env bash
if [ "${1:-}" = "convert" ] && [ "${2:-}" = "json-to-toml" ]; then
  printf '[collection]\nname = "KeepMe"\n'
  exit 0
fi
printf '{"error":{"message":"invalid TOML syntax"}}\n' >&2
exit 1
]]
    )

    config.setup({ cli_path = mock_cli })

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    buffer.open(col_path)
    local bufnr = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, bufnr)

    vim.api.nvim_buf_set_lines(bufnr, 1, 2, false, { 'name = "Broken"' })
    vim.cmd.write()

    assert.is_true(vim.bo[bufnr].modified)
    assert.equals(original_json, h.read_file(col_path))
    assert.is_true(#notifications > 0)
    assert.contains("invalid TOML syntax", notifications[#notifications].msg)
  end)

  ctx.it("skips postoffice://response in on_buf_read and on_buf_write", function()
    local buf = vim.api.nvim_create_buf(false, true)
    table.insert(opened_bufs, buf)
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, { "untouched" })

    -- Even with invalid cli_path, postoffice://response should be ignored without error
    config.setup({ cli_path = tmp_dir .. "/nonexistent" })
    buffer.on_buf_read(buf, "postoffice://response")
    buffer.on_buf_write(buf, "postoffice://response")

    assert.equals({ "untouched" }, vim.api.nvim_buf_get_lines(buf, 0, -1, false))
  end)

  ctx.it("preserves original file permissions (0600, 0640) on save and uses 0644 default for new files", function()
    if vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1 then
      h.skip("POSIX permissions are not enforced on Windows")
    end
    local uv = vim.uv or vim.loop
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-perm-cli",
      [[#!/usr/bin/env bash
if [ "${1:-}" = "convert" ] && [ "${2:-}" = "json-to-toml" ]; then
  printf '[collection]\nname = "Secret"\n'
  exit 0
fi
printf '{"info":{"name":"UpdatedSecret"}}\n'
exit 0
]]
    )
    config.setup({ cli_path = mock_cli })
    vim.notify = function() end

    -- 1. 0600 ファイルを開いて :write しても 0600 のまま維持されること
    local secret_col = tmp_dir .. "/secret.postman_collection.json"
    h.write_file(secret_col, '{"info":{"name":"Secret"}}\n')
    assert.is_true(uv.fs_chmod(secret_col, tonumber("600", 8)))

    buffer.open(secret_col)
    local bufnr = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, bufnr)
    vim.api.nvim_buf_set_lines(bufnr, 1, 2, false, { 'name = "Changed"' })
    vim.cmd.write()

    assert.equals('{"info":{"name":"UpdatedSecret"}}\n', h.read_file(secret_col))
    local st_600 = uv.fs_stat(secret_col)
    assert.is_not_nil(st_600)
    assert.equals(tonumber("600", 8), st_600.mode % 512)

    -- 2. 0640 ファイルもそのまま 0640 を維持すること
    local group_file = tmp_dir .. "/group.postman_collection.json"
    h.write_file(group_file, "initial\n")
    assert.is_true(uv.fs_chmod(group_file, tonumber("640", 8)))
    local ok_grp, grp_err = buffer._write_file_atomic(group_file, "updated\n")
    assert.is_true(ok_grp, tostring(grp_err))
    local st_640 = uv.fs_stat(group_file)
    assert.is_not_nil(st_640)
    assert.equals(tonumber("640", 8), st_640.mode % 512)

    -- 3. 新規ファイルは 0644 デフォルト（umask 適用範囲内の 0600〜0644、実行ビットなし）で作成されること
    local new_file = tmp_dir .. "/brand-new.json"
    local ok_new, new_err = buffer._write_file_atomic(new_file, '{"ok":true}\n')
    assert.is_true(ok_new, tostring(new_err))
    local st_new = uv.fs_stat(new_file)
    assert.is_not_nil(st_new)
    local mode_new = st_new.mode % 512
    assert.is_true(mode_new >= tonumber("600", 8) and mode_new <= tonumber("644", 8))
    assert.equals(0, mode_new % 2)

    -- 4. 230 バイト超の長いファイル名でも一時ファイル名が NAME_MAX を超えず保存できること
    local long_name = string.rep("a", 230) .. ".json"
    local long_file = tmp_dir .. "/" .. long_name
    local ok_long, long_err = buffer._write_file_atomic(long_file, '{"long":true}\n')
    assert.is_true(ok_long, tostring(long_err))
    assert.equals('{"long":true}\n', h.read_file(long_file))
  end)

  ctx.it("creates temp files with O_EXCL (wx) and never overwrites pre-planted temp symlinks", function()
    if vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1 then
      h.skip("symlink test requires POSIX environment")
    end
    local uv = vim.uv or vim.loop
    local target = tmp_dir .. "/target.json"
    local victim = tmp_dir .. "/victim.txt"
    h.write_file(target, '{"orig":1}\n')
    h.write_file(victim, "KEEP_VICTIM")

    local planted_tmp = string.format("%s/.postoffice.tmp.%d.fixedtoken", tmp_dir, vim.fn.getpid())
    local ok_sym, sym_err = uv.fs_symlink(victim, planted_tmp)
    assert.is_true(ok_sym, tostring(sym_err))

    -- 全試行が衝突する設定ではエラー終了し、victim も target も変更されないこと
    local ok_fail, err_fail = buffer._write_file_atomic(target, '{"new":2}\n', {
      random_hex = function()
        return "fixedtoken"
      end,
      max_attempts = 2,
    })
    assert.is_false(ok_fail)
    assert.is_not_nil(err_fail)
    assert.equals("KEEP_VICTIM", h.read_file(victim))
    assert.equals('{"orig":1}\n', h.read_file(target))

    -- 1 回目が EEXIST で衝突しても 2 回目のランダム名で成功し、victim は無傷なこと
    local calls = 0
    local ok_retry, err_retry = buffer._write_file_atomic(target, '{"new":2}\n', {
      random_hex = function()
        calls = calls + 1
        return calls == 1 and "fixedtoken" or "fresh999"
      end,
      max_attempts = 3,
    })
    assert.is_true(ok_retry, tostring(err_retry))
    assert.equals(2, calls)
    assert.equals("KEEP_VICTIM", h.read_file(victim))
    assert.equals('{"new":2}\n', h.read_file(target))

    -- EEXIST 以外の失敗（存在しない親ディレクトリ等）ではリトライせず即座に終了すること
    local non_eexist_calls = 0
    local ok_missing_dir, err_missing_dir = buffer._write_file_atomic(tmp_dir .. "/no-such-dir/col.json", "x", {
      random_hex = function()
        non_eexist_calls = non_eexist_calls + 1
        return "once"
      end,
      max_attempts = 5,
    })
    assert.is_false(ok_missing_dir)
    assert.is_not_nil(err_missing_dir)
    assert.equals(1, non_eexist_calls)
  end)

  ctx.it("preserves multi-hop/relative symlinks and rejects dangling links or directories", function()
    if vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1 then
      h.skip("symlink test requires POSIX environment")
    end
    local uv = vim.uv or vim.loop
    local sub_dir = tmp_dir .. "/linked"
    local other_dir = tmp_dir .. "/other"
    assert.equals(1, vim.fn.mkdir(sub_dir, "p"))
    assert.equals(1, vim.fn.mkdir(other_dir, "p"))

    -- 相対パス・多段シンボリックリンク（link2 -> link1 -> ../linked/real.json）
    local real_path = sub_dir .. "/real.postman_collection.json"
    local link1_path = other_dir .. "/link1.postman_collection.json"
    local link2_path = tmp_dir .. "/link2.postman_collection.json"
    h.write_file(real_path, '{"v":1}\n')
    assert.is_true(uv.fs_chmod(real_path, tonumber("600", 8)))
    assert.is_true(uv.fs_symlink("../linked/real.postman_collection.json", link1_path))
    assert.is_true(uv.fs_symlink(link1_path, link2_path))

    local ok_save, save_err = buffer._write_file_atomic(link2_path, '{"v":2}\n')
    assert.is_true(ok_save, tostring(save_err))

    local lstat_link2 = uv.fs_lstat(link2_path)
    assert.is_not_nil(lstat_link2)
    assert.equals("link", lstat_link2.type)
    assert.equals('{"v":2}\n', h.read_file(real_path))
    assert.equals(tonumber("600", 8), uv.fs_stat(real_path).mode % 512)

    -- 直接指定のディレクトリおよびディレクトリへのシンボリックリンクを拒否すること
    local ok_dir, err_dir = buffer._write_file_atomic(sub_dir, "nope")
    assert.is_false(ok_dir)
    assert.is_not_nil(err_dir)

    local dir_link = tmp_dir .. "/dir-link"
    assert.is_true(uv.fs_symlink(sub_dir, dir_link))
    local ok_dir_link, err_dir_link = buffer._write_file_atomic(dir_link, "nope")
    assert.is_false(ok_dir_link)
    assert.is_not_nil(err_dir_link)
    assert.equals("link", uv.fs_lstat(dir_link).type)

    -- 壊れたシンボリックリンクは拒否し、リンク先を新規作成しないこと
    local missing_target = tmp_dir .. "/never-created.json"
    local dangling_link = tmp_dir .. "/dangling.json"
    local ok_dangling_sym, dangling_sym_err = uv.fs_symlink(missing_target, dangling_link)
    assert.is_true(ok_dangling_sym, tostring(dangling_sym_err))

    local ok_dangling, err_dangling = buffer._write_file_atomic(dangling_link, '{"evil":true}\n')
    assert.is_false(ok_dangling)
    assert.is_not_nil(err_dangling)
    assert.is_nil(uv.fs_lstat(missing_target))
  end)

  ctx.it("handles short writes and cleans up temp files and descriptors on write/fchmod errors", function()
    local uv = vim.uv or vim.loop
    local target = tmp_dir .. "/short-write.json"
    h.write_file(target, '{"orig":true}\n')

    -- 1. short write ループの検証（1 回あたり最大 4 バイトしか書けない状況をシミュレート）
    local orig_fs_write = uv.fs_write
    local write_calls = 0
    uv.fs_write = function(fd, data, offset)
      write_calls = write_calls + 1
      return orig_fs_write(fd, data:sub(1, 4), offset)
    end
    local ok_short, err_short = buffer._write_file_atomic(target, '{"short":"ok"}\n')
    uv.fs_write = orig_fs_write
    assert.is_true(ok_short, tostring(err_short))
    assert.is_true(write_calls >= 4)
    assert.equals('{"short":"ok"}\n', h.read_file(target))

    -- 2. written == 0 / fs_fchmod エラー時に fd が閉じられ一時ファイルが残存しないこと
    local close_calls = 0
    local orig_fs_close = uv.fs_close
    uv.fs_close = function(fd)
      close_calls = close_calls + 1
      return orig_fs_close(fd)
    end

    uv.fs_write = function()
      return 0, nil
    end
    local ok_zero, _ = buffer._write_file_atomic(target, "abc", {
      random_hex = function()
        return "zerotok"
      end,
    })
    uv.fs_write = orig_fs_write
    assert.is_false(ok_zero)
    assert.is_nil(uv.fs_lstat(string.format("%s/.postoffice.tmp.%d.zerotok", tmp_dir, vim.fn.getpid())))

    local orig_fchmod = uv.fs_fchmod
    uv.fs_fchmod = function()
      return nil, "EPERM: mock chmod error"
    end
    local ok_chmod_err, err_chmod = buffer._write_file_atomic(target, "abc", {
      random_hex = function()
        return "chmodtok"
      end,
    })
    uv.fs_fchmod = orig_fchmod
    uv.fs_close = orig_fs_close

    if vim.fn.has("win32") == 0 and vim.fn.has("win64") == 0 then
      assert.is_false(ok_chmod_err)
      assert.contains("mock chmod error", err_chmod)
      assert.equals(2, close_calls)
    else
      assert.equals(1, close_calls)
    end
    assert.is_nil(uv.fs_lstat(string.format("%s/.postoffice.tmp.%d.chmodtok", tmp_dir, vim.fn.getpid())))
    assert.equals('{"short":"ok"}\n', h.read_file(target))
  end)
end)
