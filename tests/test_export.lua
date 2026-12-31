local h = require("tests.helpers")
local assert = h.assert
local buffer = require("postoffice.buffer")
local config = require("postoffice.config")
local postoffice = require("postoffice")
local vars = require("postoffice.vars")

return h.suite("export", function(ctx)
  local tmp_dir
  local opened_bufs = {}
  local orig_ui_input

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    opened_bufs = {}
    orig_ui_input = vim.ui.input
  end)

  ctx.after_each(function()
    vim.ui.input = orig_ui_input
    for _, buf in ipairs(opened_bufs) do
      h.delete_buf(buf)
    end
    opened_bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  local function setup_mock_cli(args_file, stdin_file, response_json)
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-postoffice-export",
      string.format(
        [=[#!/usr/bin/env bash
set -euo pipefail
sub="${1:-}"
conv="${2:-}"
if [ "$sub" = "convert" ] && [ "$conv" = "json-to-toml" ]; then
  cat <<'EOF'
[collection]
name = "Original"

[[request]]
name = "Ping"
method = "GET"
url = "https://example.com/ping"
EOF
  exit 0
elif [ "$sub" = "convert" ] && [ "$conv" = "toml-to-json" ]; then
  printf '%%s\n' "$*" > %q
  cat > %q
  printf '%%s\n' %q
  exit 0
fi
printf '{"error":{"message":"unexpected args"}}\n' >&2
exit 1
]=],
        args_file,
        stdin_file,
        (response_json or '{"info":{"name":"Exported"}}'):gsub("\n$", "")
      )
    )
    config.setup({ cli_path = mock_cli })
    return mock_cli
  end

  local function open_scratch_toml(filepath, lines)
    local buf = vim.api.nvim_create_buf(true, false)
    table.insert(opened_bufs, buf)
    vim.api.nvim_set_current_buf(buf)
    if filepath and filepath ~= "" then
      vim.api.nvim_buf_set_name(buf, filepath)
    end
    vim.bo[buf].filetype = "toml"
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
    return buf
  end

  ctx.it("exports standalone .toml with explicit path using unsaved buffer contents and --name", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"my-api"}}\n')

    local src_toml = tmp_dir .. "/my-api.TOML"
    local out_json = tmp_dir .. "/out.postman_collection.json"
    local bufnr = open_scratch_toml(src_toml, {
      "[[request]]",
      'name = "Unsaved Ping"',
      'method = "GET"',
      'url = "https://example.com/unsaved"',
    })
    assert.is_true(vim.bo[bufnr].modified)

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    local done_path, done_err
    postoffice.export(out_json, {
      on_done = function(p, e)
        done_path = p
        done_err = e
      end,
    })

    assert.is_nil(done_err)
    assert.equals(out_json, done_path)
    assert.equals(bufnr, vim.api.nvim_get_current_buf())
    assert.equals('{"info":{"name":"my-api"}}\n', h.read_file(out_json))

    local args = h.read_file(args_file)
    assert.contains("convert toml-to-json", args)
    assert.contains("--name my-api", args)
    assert.is_nil(args:find("--source", 1, true), "standalone export should not pass --source")

    local stdin = h.read_file(stdin_file)
    assert.contains('name = "Unsaved Ping"', stdin)
    assert.contains('url = "https://example.com/unsaved"', stdin)

    assert.equals(1, #notifications)
    assert.equals(vim.log.levels.INFO, notifications[1].level)
    assert.contains("Exported Postman collection:", notifications[1].msg)
  end)

  ctx.it("prompts via vim.ui.input with default paths when [path] is omitted and handles cancel", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"prompted"}}\n')

    local src_toml = tmp_dir .. "/service.toml"
    local expected_default = tmp_dir .. "/service.postman_collection.json"
    open_scratch_toml(src_toml, {
      "[[request]]",
      'url = "https://example.com"',
    })

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- 1. Cancel with nil -> does not call CLI
    local captured_opts
    vim.ui.input = function(opts, cb)
      captured_opts = opts
      cb(nil)
    end
    local cancel_path, cancel_err
    postoffice.export(nil, {
      on_done = function(p, e)
        cancel_path = p
        cancel_err = e
      end,
    })
    assert.equals(expected_default, captured_opts.default)
    assert.equals("file", captured_opts.completion)
    assert.is_nil(cancel_path)
    assert.equals("Cancelled", cancel_err)
    assert.is_nil((vim.uv or vim.loop).fs_lstat(args_file))

    -- 2. Cancel with empty string -> does not call CLI and invokes on_done(nil, "Cancelled")
    vim.ui.input = function(_, cb)
      cb("   ")
    end
    local ws_path, ws_err
    postoffice.export(nil, {
      on_done = function(p, e)
        ws_path = p
        ws_err = e
      end,
    })
    assert.is_nil(ws_path)
    assert.equals("Cancelled", ws_err)
    assert.is_nil((vim.uv or vim.loop).fs_lstat(args_file))

    -- 3. Confirm default path -> writes file
    vim.ui.input = function(opts, cb)
      cb(opts.default)
    end
    local ok_path, ok_err
    postoffice.export(nil, {
      on_done = function(p, e)
        ok_path = p
        ok_err = e
      end,
    })
    assert.is_nil(ok_err)
    assert.equals(expected_default, ok_path)
    assert.equals('{"info":{"name":"prompted"}}\n', h.read_file(expected_default))

    -- 4. Unnamed buffer defaults to <cwd>/collection.postman_collection.json
    local unnamed_buf = open_scratch_toml("", {
      "[[request]]",
      'url = "https://example.com/unnamed"',
    })
    assert.equals("", vim.api.nvim_buf_get_name(unnamed_buf))
    local unnamed_opts
    vim.ui.input = function(opts, cb)
      unnamed_opts = opts
      cb(nil)
    end
    postoffice.export(nil)
    assert.equals(
      vim.fs.joinpath(vim.fn.getcwd(), "collection.postman_collection.json"),
      unnamed_opts.default
    )
  end)

  ctx.it("rejects existing target file without ! and overwrites with :PostofficeExport!", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"overwritten"}}\n')

    local out_json = tmp_dir .. "/existing.postman_collection.json"
    h.write_file(out_json, '{"info":{"name":"KEEP"}}\n')

    open_scratch_toml(tmp_dir .. "/demo.toml", {
      "[[request]]",
      'url = "https://example.com"',
    })

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- Without bang: rejected and original file untouched
    local rejected_path, rejected_err
    postoffice.export(out_json, {
      on_done = function(p, e)
        rejected_path = p
        rejected_err = e
      end,
    })
    assert.is_nil(rejected_path)
    assert.contains(":PostofficeExport!", rejected_err)
    assert.equals(vim.log.levels.ERROR, notifications[#notifications].level)
    assert.contains(":PostofficeExport!", notifications[#notifications].msg)
    assert.equals('{"info":{"name":"KEEP"}}\n', h.read_file(out_json))
    assert.is_nil((vim.uv or vim.loop).fs_lstat(args_file))

    -- Exclusive write_file_atomic also fails safely on EEXIST race
    local ok_excl, _, excl_err_name = buffer._write_file_atomic(out_json, '{"race":true}\n', { exclusive = true })
    assert.is_false(ok_excl)
    assert.equals("EEXIST", excl_err_name)
    assert.equals('{"info":{"name":"KEEP"}}\n', h.read_file(out_json))

    -- With :PostofficeExport! command: overwrites existing file
    vim.cmd("PostofficeExport! " .. vim.fn.fnameescape(out_json))
    assert.equals('{"info":{"name":"overwritten"}}\n', h.read_file(out_json))
    assert.equals(vim.log.levels.INFO, notifications[#notifications].level)
  end)

  ctx.it("passes --source for postoffice:// Save As without modifying original JSON", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"Copy"}}\n')

    local orig_json = tmp_dir .. "/orig.postman_collection.json"
    local orig_content = '{"info":{"name":"Original"}}\n'
    h.write_file(orig_json, orig_content)
    local copy_json = tmp_dir .. "/copy.postman_collection.json"

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    buffer.open(orig_json)
    local bufnr = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, bufnr)

    -- Default prompt path for virtual buffer is original JSON path
    local prompt_opts
    vim.ui.input = function(opts, cb)
      prompt_opts = opts
      cb(nil)
    end
    postoffice.export(nil)
    assert.equals(orig_json, prompt_opts.default)

    -- Save As to copy_json passes --source orig_json and leaves orig_json untouched
    local done_path, done_err
    postoffice.export(copy_json, {
      on_done = function(p, e)
        done_path = p
        done_err = e
      end,
    })
    assert.is_nil(done_err)
    assert.equals(copy_json, done_path)
    assert.equals(orig_content, h.read_file(orig_json))
    assert.equals('{"info":{"name":"Copy"}}\n', h.read_file(copy_json))

    local args = h.read_file(args_file)
    assert.contains("convert toml-to-json --source " .. orig_json, args)
    assert.is_nil(args:find("--name", 1, true), "Save As with --source should not pass --name")
    assert.equals(bufnr, vim.api.nvim_get_current_buf())
  end)

  ctx.it("rejects non-toml filetype and unrelated TOML files including [collections]", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file)

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    local out_json = tmp_dir .. "/never.postman_collection.json"

    -- 1. Non-toml filetype
    local non_toml = vim.api.nvim_create_buf(true, false)
    table.insert(opened_bufs, non_toml)
    vim.api.nvim_set_current_buf(non_toml)
    vim.bo[non_toml].filetype = "lua"
    vim.api.nvim_buf_set_lines(non_toml, 0, -1, false, { "return {}" })

    local p1, e1
    postoffice.export(out_json, {
      on_done = function(p, e)
        p1, e1 = p, e
      end,
    })
    assert.is_nil(p1)
    assert.contains("filetype must be 'toml'", e1)

    -- 2. Cargo.toml-like unrelated TOML
    local cargo_buf = open_scratch_toml(tmp_dir .. "/Cargo.toml", {
      "[package]",
      'name = "demo"',
      "[dependencies]",
      'serde = "1.0"',
    })
    assert.is_false(vars.has_postoffice_sections(cargo_buf))
    local p2, e2
    postoffice.export(out_json, {
      on_done = function(p, e)
        p2, e2 = p, e
      end,
    })
    assert.is_nil(p2)
    assert.contains("[collection], [[folder]], or [[request]]", e2)

    -- 3. [collections] must NOT falsely match [collection]
    local collections_buf = open_scratch_toml(tmp_dir .. "/other.toml", {
      "[collections]",
      'foo = "bar"',
    })
    assert.is_false(vars.has_postoffice_sections(collections_buf))
    local p3, e3
    postoffice.export(out_json, {
      on_done = function(p, e)
        p3, e3 = p, e
      end,
    })
    assert.is_nil(p3)
    assert.contains("[collection], [[folder]], or [[request]]", e3)

    assert.is_nil((vim.uv or vim.loop).fs_lstat(args_file))
    assert.is_nil((vim.uv or vim.loop).fs_lstat(out_json))
  end)

  ctx.it("allows [collection]-only buffers and empty postoffice:// buffers", function()
    local args_file = tmp_dir .. "/args.txt"
    local stdin_file = tmp_dir .. "/stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"Empty"}}\n')

    vim.notify = function() end

    -- 1. [collection]-only buffer
    local col_only = open_scratch_toml(tmp_dir .. "/empty.toml", {
      "[collection]",
      'name = "Empty Collection"',
    })
    assert.is_true(vars.has_postoffice_sections(col_only))
    local out1 = tmp_dir .. "/empty1.postman_collection.json"
    local p1, e1
    postoffice.export(out1, {
      on_done = function(p, e)
        p1, e1 = p, e
      end,
    })
    assert.is_nil(e1)
    assert.equals(out1, p1)

    -- 2. [collection.variables]-only buffer
    local col_vars_only = open_scratch_toml(tmp_dir .. "/vars.toml", {
      "[collection.variables]",
      'base_url = "https://example.com"',
    })
    assert.is_true(vars.has_postoffice_sections(col_vars_only))

    -- 3. Empty postoffice:// buffer
    local orig_json = tmp_dir .. "/empty-src.postman_collection.json"
    h.write_file(orig_json, '{"info":{"name":"EmptySrc"}}\n')
    buffer.open(orig_json)
    local vbuf = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, vbuf)
    vim.api.nvim_buf_set_lines(vbuf, 0, -1, false, {})
    assert.is_false(vars.has_postoffice_sections(vbuf))

    local out2 = tmp_dir .. "/empty2.postman_collection.json"
    local p2, e2
    postoffice.export(out2, {
      on_done = function(p, e)
        p2, e2 = p, e
      end,
    })
    assert.is_nil(e2)
    assert.equals(out2, p2)
    assert.equals('{"info":{"name":"Empty"}}\n', h.read_file(out2))
  end)

  ctx.it("leaves target untouched and reports error when CLI fails during export", function()
    local fail_cli = h.write_mock_script(
      tmp_dir,
      "mock-fail-export",
      [[#!/usr/bin/env bash
printf '{"error":{"message":"invalid TOML syntax"}}\n' >&2
exit 1
]]
    )
    config.setup({ cli_path = fail_cli })

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    open_scratch_toml(tmp_dir .. "/bad.toml", {
      "[[request]]",
      'url = "https://example.com"',
    })
    local out_json = tmp_dir .. "/should-not-exist.postman_collection.json"
    local p, e
    postoffice.export(out_json, {
      on_done = function(tp, err)
        p, e = tp, err
      end,
    })
    assert.is_nil(p)
    assert.contains("invalid TOML syntax", e)
    assert.equals(vim.log.levels.ERROR, notifications[#notifications].level)
    assert.is_nil((vim.uv or vim.loop).fs_lstat(out_json))
  end)

  ctx.it("handles review regression edge cases (special paths, non-regular targets, response buf, quoted headers, multiline)", function()
    local uv = vim.uv or vim.loop
    local args_file = tmp_dir .. "/edge-args.txt"
    local stdin_file = tmp_dir .. "/edge-stdin.toml"
    setup_mock_cli(args_file, stdin_file, '{"info":{"name":"Edge"}}\n')

    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- 1. Reject postoffice://response even if filetype=toml
    local resp_buf = vim.api.nvim_create_buf(false, true)
    table.insert(opened_bufs, resp_buf)
    vim.api.nvim_buf_set_name(resp_buf, "postoffice://response")
    vim.bo[resp_buf].filetype = "toml"
    local rp, re
    postoffice.export(tmp_dir .. "/from-resp.json", {
      bufnr = resp_buf,
      on_done = function(p, err)
        rp, re = p, err
      end,
    })
    assert.is_nil(rp)
    assert.contains("postoffice://response", re)

    -- 2. Invalid bufnr
    local ip, ie
    postoffice.export(tmp_dir .. "/badbuf.json", {
      bufnr = 999999,
      on_done = function(p, err)
        ip, ie = p, err
      end,
    })
    assert.is_nil(ip)
    assert.contains("Invalid buffer", ie)

    -- 3. Quoted / spaced [ "collection" ] and [collection . "variables"] headers accepted
    local quoted_buf = open_scratch_toml(tmp_dir .. "/quoted.toml", {
      '[ "collection" ]',
      'name = "Quoted"',
      '[collection . "variables"]',
      'a = "1"',
    })
    assert.is_true(vars.has_postoffice_sections(quoted_buf))

    -- 4. Multiline string containing fake [collection] / [[request]] rejected
    local fake_buf = open_scratch_toml(tmp_dir .. "/fake.toml", {
      "[package]",
      'description = """',
      "[collection]",
      "[[request]]",
      'url = "https://example.com"',
      '"""',
    })
    assert.is_false(vars.has_postoffice_sections(fake_buf))

    -- 5. Special path char (#1.json) is NOT expanded by vim.fn.expand
    local src_buf = open_scratch_toml(tmp_dir .. "/valid.toml", {
      "[[request]]",
      'url = "https://example.com"',
    })
    local hash_out = tmp_dir .. "/#1.json"
    local hp, he
    postoffice.export(hash_out, {
      bufnr = src_buf,
      on_done = function(p, err)
        hp, he = p, err
      end,
    })
    assert.is_nil(he)
    assert.equals(hash_out, hp)
    assert.equals('{"info":{"name":"Edge"}}\n', h.read_file(hash_out))

    -- 6. Unnamed buffer with explicit path derives --name from target_path stem
    local unnamed_buf = open_scratch_toml("", {
      "[[request]]",
      'url = "https://example.com/u"',
    })
    local u_out = tmp_dir .. "/my-unnamed.postman_collection.json"
    local up, ue
    postoffice.export(u_out, {
      bufnr = unnamed_buf,
      on_done = function(p, err)
        up, ue = p, err
      end,
    })
    assert.is_nil(ue)
    assert.equals(u_out, up)
    assert.contains("--name my-unnamed", h.read_file(args_file))

    -- 7. Directory target rejected without suggesting :PostofficeExport!
    local dir_target = tmp_dir .. "/target-dir"
    vim.fn.mkdir(dir_target, "p")
    local dp, de
    postoffice.export(dir_target, {
      bufnr = src_buf,
      on_done = function(p, err)
        dp, de = p, err
      end,
    })
    assert.is_nil(dp)
    assert.contains("non-regular target", de)
    assert.is_false(de:find(":PostofficeExport!", 1, true) ~= nil)

    -- 8. Dangling symlink rejected without ! (does not follow link)
    local dangling = tmp_dir .. "/dangling.json"
    local dangling_target = tmp_dir .. "/never-created.json"
    if uv.fs_symlink(dangling_target, dangling) then
      local sp, se
      postoffice.export(dangling, {
        bufnr = src_buf,
        on_done = function(p, err)
          sp, se = p, err
        end,
      })
      assert.is_nil(sp)
      assert.contains(":PostofficeExport!", se)
      assert.is_nil(uv.fs_lstat(dangling_target))
    end

    -- 9. postoffice:// non-bang collision (and default prompt = orig_json)
    local orig_json = tmp_dir .. "/existing-src.postman_collection.json"
    h.write_file(orig_json, '{"info":{"name":"Orig"}}\n')
    buffer.open(orig_json)
    local vbuf = vim.api.nvim_get_current_buf()
    table.insert(opened_bufs, vbuf)
    local v_prompt
    vim.ui.input = function(opts, cb)
      v_prompt = opts.default
      cb(opts.default)
    end
    local vp, ve
    postoffice.export(nil, {
      bufnr = vbuf,
      on_done = function(p, err)
        vp, ve = p, err
      end,
    })
    assert.equals(orig_json, v_prompt)
    assert.is_nil(vp)
    assert.contains(":PostofficeExport!", ve)
    assert.equals('{"info":{"name":"Orig"}}\n', h.read_file(orig_json))
  end)
end)
