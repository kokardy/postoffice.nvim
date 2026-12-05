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
end)
