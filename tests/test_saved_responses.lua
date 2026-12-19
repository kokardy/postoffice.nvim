local h = require("tests.helpers")
local assert = h.assert
local config = require("postoffice.config")
local response = require("postoffice.response")
local saved_responses = require("postoffice.saved_responses")
local treesitter = require("postoffice.treesitter")

return h.suite("saved_responses", function(ctx)
  local tmp_dir
  local created_bufs = {}
  local orig_ui_select = vim.ui.select
  local orig_ui_input = vim.ui.input
  local orig_get_request_index = treesitter.get_request_index

  local function make_buf(lines, source_json)
    local buf = vim.api.nvim_create_buf(false, true)
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
    vim.bo[buf].filetype = "toml"
    if source_json then
      vim.b[buf].postoffice_source_json = source_json
    end
    table.insert(created_bufs, buf)
    return buf
  end

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    created_bufs = {}
    orig_ui_select = vim.ui.select
    orig_ui_input = vim.ui.input
    orig_get_request_index = treesitter.get_request_index
  end)

  ctx.after_each(function()
    vim.ui.select = orig_ui_select
    vim.ui.input = orig_ui_input
    treesitter.get_request_index = orig_get_request_index
    for _, buf in ipairs(created_bufs) do
      h.delete_buf(buf)
    end
    created_bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ctx.it("get_request_id extracts id from target [[request]] block and ignores subtables/multiline", function()
    local buf = make_buf({
      "[collection]",
      'name = "Demo"',
      "",
      "[[request]]",
      'id = "req-zero"',
      'name = "First"',
      'method = "POST"',
      'url = "https://example.com/1"',
      "body = '''",
      'id = "inside-body-should-ignore"',
      "'''",
      "",
      "[request.headers]",
      'id = "header-id-should-ignore"',
      "",
      "[[request]]",
      "name = 'Second Without ID'",
      'method = "GET"',
      'url = "https://example.com/2"',
      "",
      "[[request]]",
      "id = 'req-two'",
      'method = "GET"',
      'url = "https://example.com/3"',
    })

    assert.equals("req-zero", saved_responses.get_request_id(buf, 0))
    assert.is_nil(saved_responses.get_request_id(buf, 1))
    assert.equals("req-two", saved_responses.get_request_id(buf, 2))
    assert.is_nil(saved_responses.get_request_id(buf, 9))
  end)

  ctx.it("browse lists saved responses via CLI and renders selected item in response.show", function()
    local col_path = tmp_dir .. "/demo.postman_collection.json"
    h.write_file(col_path, "{}\n")

    local args_log = tmp_dir .. "/list_args.txt"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-cli",
      string.format(
        [=[#!/usr/bin/env bash
set -euo pipefail
printf '%%s\n' "$*" > %q
cat <<'EOF'
[
  {
    "id": "resp-1",
    "name": "Success Sample",
    "status_code": 200,
    "status_text": "200 OK",
    "proto": "HTTP/1.1",
    "duration_ms": 42,
    "size_bytes": 15,
    "content_type": "application/json",
    "headers": [{"key": "Content-Type", "value": "application/json"}],
    "body": "{\n  \"saved\": true\n}",
    "is_binary": false,
    "request": {"method": "GET", "url": "https://example.com/1", "headers": []}
  }
]
EOF
]=],
        args_log
      )
    )
    config.setup({ cli_path = mock_cli })

    local buf = make_buf({
      "[[request]]",
      'id = "req-1"',
      'method = "GET"',
      'url = "https://example.com/1"',
    }, col_path)
    treesitter.get_request_index = function()
      return 0, nil
    end

    local selected_prompt
    local formatted_label
    vim.ui.select = function(items, opts, on_choice)
      selected_prompt = opts.prompt
      formatted_label = opts.format_item(items[1])
      on_choice(items[1])
    end

    saved_responses.browse(buf)

    local recorded_args = h.read_file(args_log)
    assert.contains("responses list --source " .. col_path, recorded_args)
    assert.contains("--index 0", recorded_args)
    assert.contains("--id req-1", recorded_args)
    assert.is_not_nil(selected_prompt)
    assert.contains("Success Sample", formatted_label)
    assert.contains("200 OK", formatted_label)
    assert.contains("42 ms", formatted_label)

    assert.is_not_nil(response._last_data)
    assert.equals("Success Sample", response._last_data.name)
    assert.is_not_nil(response._bufnr)
    assert.equals({ "{", '  "saved": true', "}" }, vim.api.nvim_buf_get_lines(response._bufnr, 0, -1, false))
  end)

  ctx.it("browse notifies cleanly when saved responses list is empty or buffer is non-collection", function()
    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- non-collection buffer
    local plain_buf = make_buf({
      "[[request]]",
      'method = "GET"',
      'url = "https://example.com"',
    }, nil)
    saved_responses.browse(plain_buf)
    assert.equals(1, #notifications)
    assert.contains("collection.json", notifications[1].msg)

    -- empty saved responses
    local col_path = tmp_dir .. "/empty.postman_collection.json"
    h.write_file(col_path, "{}\n")
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-empty-cli",
      "#!/usr/bin/env bash\nprintf '[]\\n'\n"
    )
    config.setup({ cli_path = mock_cli })
    treesitter.get_request_index = function()
      return 0, nil
    end

    local col_buf = make_buf({
      "[[request]]",
      'method = "GET"',
      'url = "https://example.com"',
    }, col_path)
    saved_responses.browse(col_buf)
    assert.equals(2, #notifications)
    assert.contains("No saved responses for this request", notifications[2].msg)
  end)

  ctx.it("save_latest handles missing data, non-collection buffer, and saves with vim.ui.input + keymap", function()
    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- no latest response
    local plain_buf = make_buf({ "[[request]]", 'url = "https://example.com"' }, nil)
    saved_responses.save_latest(plain_buf, "test")
    assert.equals(1, #notifications)
    assert.contains("No response available to save yet", notifications[1].msg)

    -- latest response exists, but non-collection buffer & no last context
    local resp_data = {
      status_code = 201,
      status_text = "201 Created",
      proto = "HTTP/1.1",
      duration_ms = 55,
      size_bytes = 9,
      content_type = "application/json",
      headers = { { key = "Content-Type", value = "application/json" } },
      body = '{"id":1}',
      is_binary = false,
      request = { method = "POST", url = "https://example.com/items", headers = {} },
    }
    response.show(resp_data)

    saved_responses.save_latest(plain_buf, "test")
    assert.equals(2, #notifications)
    assert.contains("collection.json", notifications[2].msg)

    -- verify response buffer has 's' keymap bound
    local keymaps = vim.api.nvim_buf_get_keymap(response._bufnr, "n")
    local found_save_km = false
    for _, km in ipairs(keymaps) do
      if km.lhs == "s" then
        found_save_km = true
        break
      end
    end
    assert.is_true(found_save_km, "expected 's' keymap in response buffer")

    -- save via CLI using _last_context (simulating pressing 's' from response buffer) and vim.ui.input
    local col_path = tmp_dir .. "/save.postman_collection.json"
    h.write_file(col_path, "{}\n")
    local args_log = tmp_dir .. "/save_args.txt"
    local stdin_log = tmp_dir .. "/save_stdin.json"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-save-cli",
      string.format(
        [=[#!/usr/bin/env bash
set -euo pipefail
printf '%%s\n' "$*" > %q
cat > %q
printf '{"id":"saved-1","name":"My Snapshot"}\n'
]=],
        args_log,
        stdin_log
      )
    )
    config.setup({ cli_path = mock_cli })

    saved_responses.set_last_context({
      source_path = col_path,
      req_idx = 2,
      req_id = "req-save-id",
    })
    vim.ui.input = function(opts, on_confirm)
      assert.equals("201 Created", opts.default)
      on_confirm("My Snapshot")
    end

    -- pass response._bufnr (not a collection buffer) so it uses _last_context
    saved_responses.save_latest(response._bufnr, nil)

    local recorded_args = h.read_file(args_log)
    assert.contains("responses save --source " .. col_path, recorded_args)
    assert.contains("--index 2", recorded_args)
    assert.contains("--name My Snapshot", recorded_args)
    assert.contains("--id req-save-id", recorded_args)

    local recorded_stdin = h.read_file(stdin_log)
    local decoded = vim.json.decode(recorded_stdin)
    assert.equals(201, decoded.status_code)
    assert.equals('{"id":1}', decoded.body)
    assert.contains("Saved response: My Snapshot", notifications[#notifications].msg)
  end)

  ctx.it("registers PostofficeSavedResponses and PostofficeSaveResponse user commands", function()
    local cmds = vim.api.nvim_get_commands({})
    assert.is_not_nil(cmds.PostofficeSavedResponses)
    assert.is_not_nil(cmds.PostofficeSaveResponse)
    assert.equals("?", cmds.PostofficeSaveResponse.nargs)
  end)

  ctx.it("get_request_id handles tricky single-line triple quotes, quoted headers, and unicode escapes without treesitter", function()
    local orig_get_parser = vim.treesitter.get_parser
    local buf = make_buf({
      "[collection]",
      'name = "Tricky"',
      "",
      "[[request]]",
      'query = "SELECT \'\'\'foo"',
      'tags = ["[[request]]"]',
      'id = "req-\\u0031"',
      "",
      '[["request"]]',
      "id = 'req-quoted-header'",
    })

    -- Both with active parser (if installed) and parserless CI fallback
    assert.equals("req-1", saved_responses.get_request_id(buf, 0))
    assert.equals("req-quoted-header", saved_responses.get_request_id(buf, 1))

    vim.treesitter.get_parser = function()
      error("no parser")
    end
    local ok, err = pcall(function()
      assert.equals("req-1", saved_responses.get_request_id(buf, 0))
      assert.equals("req-quoted-header", saved_responses.get_request_id(buf, 1))
    end)
    vim.treesitter.get_parser = orig_get_parser
    if not ok then
      error(err)
    end
  end)

  ctx.it("postoffice.run drops stale async response and preserves context cleanly on races", function()
    local cli = require("postoffice.cli")
    local postoffice = require("postoffice")
    local orig_run_async = cli.run_async
    local orig_get_buf = vim.api.nvim_get_current_buf

    local callbacks = {}
    cli.run_async = function(_, _, cb)
      table.insert(callbacks, cb)
    end
    treesitter.get_request_index = function()
      return 0, nil
    end

    local col1 = tmp_dir .. "/one.postman_collection.json"
    local col2 = tmp_dir .. "/two.postman_collection.json"
    h.write_file(col1, "{}\n")
    h.write_file(col2, "{}\n")

    local buf1 = make_buf({ "[[request]]", 'id = "r1"', 'url = "https://example.com/1"' }, col1)
    local buf2 = make_buf({ "[[request]]", 'id = "r2"', 'url = "https://example.com/2"' }, col2)

    local results = {}
    vim.api.nvim_get_current_buf = function()
      return buf1
    end
    postoffice.run(function(data, err)
      results[1] = { data = data, err = err }
    end)

    vim.api.nvim_get_current_buf = function()
      return buf2
    end
    postoffice.run(function(data, err)
      results[2] = { data = data, err = err }
    end)

    -- Finish req 2 first, then req 1 late
    callbacks[2]('{"status_code":200,"body":"second","headers":[],"request":{"headers":[]}}', nil)
    callbacks[1]('{"status_code":200,"body":"first","headers":[],"request":{"headers":[]}}', nil)

    vim.api.nvim_get_current_buf = orig_get_buf
    cli.run_async = orig_run_async

    assert.is_not_nil(results[2].data)
    assert.equals("second", response._last_data.body)
    assert.equals(col2, saved_responses._last_context.source_path)
    assert.equals("r2", saved_responses._last_context.req_id)
    assert.is_nil(results[1].data)
    assert.contains("Superseded", results[1].err)
  end)

  ctx.it("save_latest uses snapshotted _last_context and payload across buffer moves and vim.ui.input mutation", function()
    local cli = require("postoffice.cli")
    local orig_run_sync = cli.run_sync
    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    local col_path = tmp_dir .. "/snap.postman_collection.json"
    h.write_file(col_path, "{}\n")
    local other_col_buf = make_buf({
      "[[request]]",
      'id = "other-req"',
      'url = "https://example.com/other"',
    }, col_path)
    treesitter.get_request_index = function()
      return 0, nil
    end

    -- Standalone response (_last_context = nil) must fail even if current buffer is collection
    response.show({
      status_code = 200,
      status_text = "200 OK",
      body = "standalone",
      headers = {},
      request = { headers = {} },
    })
    saved_responses.set_last_context(nil)
    saved_responses.save_latest(other_col_buf, "ShouldFail")
    assert.contains("collection.json", notifications[#notifications].msg)

    -- Snapshot survives mutation during vim.ui.input and ignores current buffer cursor/request
    local recorded = {}
    cli.run_sync = function(args, stdin_text)
      recorded.args = table.concat(args, " ")
      recorded.stdin = stdin_text
      return '{"id":"ok"}', nil
    end

    response.show({
      status_code = 201,
      status_text = "201 Created",
      body = "orig-body",
      headers = {},
      request = { method = "POST", url = "https://example.com/orig", headers = {} },
    })
    saved_responses.set_last_context({
      source_path = col_path,
      req_idx = 3,
      req_id = "orig-req-id",
    })
    vim.ui.input = function(_, on_confirm)
      response._last_data = nil
      saved_responses.set_last_context(nil)
      on_confirm("Snap Name")
    end

    saved_responses.save_latest(other_col_buf, nil)
    cli.run_sync = orig_run_sync

    assert.contains("--index 3", recorded.args)
    assert.contains("--id orig-req-id", recorded.args)
    local decoded = vim.json.decode(recorded.stdin)
    assert.equals("orig-body", decoded.body)
  end)

  ctx.it("save_latest emits warning notification when CLI returns warnings", function()
    local cli = require("postoffice.cli")
    local orig_run_sync = cli.run_sync
    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    local col_path = tmp_dir .. "/warn.postman_collection.json"
    h.write_file(col_path, "{}\n")
    local buf = make_buf({
      "[[request]]",
      'id = "warn-req"',
      'url = "https://example.com/warn"',
    }, col_path)

    cli.run_sync = function()
      return '{"id":"saved-1","warnings":["Automatically masked sensitive headers (Authorization) before saving."]}', nil
    end

    response.show({
      status_code = 200,
      status_text = "200 OK",
      body = "ok",
      headers = {},
      request = { method = "GET", url = "https://example.com/warn", headers = {} },
    })
    saved_responses.set_last_context({
      source_path = col_path,
      req_idx = 0,
      req_id = "warn-req",
    })

    saved_responses.save_latest(buf, "WarnCase")
    cli.run_sync = orig_run_sync

    assert.is_true(#notifications >= 2)
    assert.contains("Saved response: WarnCase", notifications[1].msg)
    assert.equals(vim.log.levels.INFO, notifications[1].level)
    assert.contains("Authorization", notifications[2].msg)
    assert.equals(vim.log.levels.WARN, notifications[2].level)
  end)
end)
