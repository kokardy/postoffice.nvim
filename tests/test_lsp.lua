local h = require("tests.helpers")
local assert = h.assert
local buffer = require("postoffice.buffer")
local config = require("postoffice.config")
local env = require("postoffice.env")
local lsp = require("postoffice.lsp")
local postoffice = require("postoffice")

return h.suite("lsp", function(ctx)
  local tmp_dir
  local created_bufs = {}

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    created_bufs = {}
  end)

  ctx.after_each(function()
    for _, buf in ipairs(created_bufs) do
      h.delete_buf(buf)
    end
    created_bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ---@param filepath string
  ---@param lines string[]
  ---@return integer
  local function open_toml_buf(filepath, lines)
    if filepath ~= "" then
      h.write_file(filepath, table.concat(lines, "\n") .. "\n")
      vim.cmd.edit(vim.fn.fnameescape(filepath))
    else
      local buf = vim.api.nvim_create_buf(true, false)
      vim.api.nvim_set_current_buf(buf)
      vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
    end
    local buf = vim.api.nvim_get_current_buf()
    vim.bo[buf].filetype = "toml"
    table.insert(created_bufs, buf)
    return buf
  end

  ---@param client vim.lsp.Client
  ---@param bufnr integer
  ---@param row integer 0-based
  ---@param col integer 0-based in client.offset_encoding
  ---@return table|nil, table|nil
  local function request_hover(client, bufnr, row, col)
    local done = false
    local got_err, got_res
    local uri = vim.api.nvim_buf_get_name(bufnr)
    if not vim.startswith(uri, "postoffice://") then
      uri = uri ~= "" and vim.uri_from_fname(uri) or ""
    end
    local ok = client:request("textDocument/hover", {
      textDocument = { uri = uri },
      position = { line = row, character = col },
    }, function(err, res)
      got_err = err
      got_res = res
      done = true
    end, bufnr)
    assert.is_true(ok, "client:request returned false")
    local waited = vim.wait(1000, function()
      return done
    end, 10)
    assert.is_true(waited, "timed out waiting for textDocument/hover")
    return got_res, got_err
  end

  ctx.it("returns markdown and range for defined, secret, dynamic, disabled, undefined, and commented vars", function()
    local env_path = tmp_dir .. "/lsp.postman_environment.json"
    h.write_file(
      env_path,
      vim.json.encode({
        name = "LspEnv",
        values = {
          { key = "api_token", value = "super-secret-value", type = "secret", enabled = true },
          { key = "disabled_env", value = "off", enabled = false },
        },
      })
    )

    local buf = open_toml_buf(tmp_dir .. "/api.toml", {
      "[collection.variables]",
      'base_url = "https://lsp.example.com"',
      "",
      "[[request]]",
      'url = "{{base_url}}/{{missing}}/{{$guid}}"',
      "# X-Debug = \"{{disabled_env}}\"",
      "# Authorization = \"Bearer {{api_token}}\"",
    })
    env.set_active_env(buf, env_path)

    local cid = lsp.attach(buf)
    assert.is_not_nil(cid)
    local ready = vim.wait(1000, function()
      local c = vim.lsp.get_client_by_id(cid)
      return c ~= nil and c.initialized
    end, 10)
    assert.is_true(ready, "postoffice LSP failed to initialize")
    local client = vim.lsp.get_client_by_id(cid)
    assert.is_not_nil(client)
    assert.is_true(client.server_capabilities.hoverProvider)
    local sync = client.server_capabilities.textDocumentSync
    assert.equals(0, type(sync) == "table" and sync.change or sync)

    -- defined var on row 4
    local res, err = request_hover(client, buf, 4, 10)
    assert.is_nil(err)
    assert.is_not_nil(res)
    assert.equals("markdown", res.contents.kind)
    assert.contains("`{{base_url}}`", res.contents.value)
    assert.contains("https://lsp.example.com", res.contents.value)
    assert.equals({
      start = { line = 4, character = 7 },
      ["end"] = { line = 4, character = 19 },
    }, res.range)

    -- undefined var on row 4
    local res_undef = request_hover(client, buf, 4, 22)
    assert.is_not_nil(res_undef)
    assert.contains("undefined", res_undef.contents.value)

    -- dynamic var on row 4
    local res_dyn = request_hover(client, buf, 4, 34)
    assert.is_not_nil(res_dyn)
    assert.contains("dynamic", res_dyn.contents.value)

    -- disabled var inside comment line (row 5)
    local res_disabled = request_hover(client, buf, 5, 16)
    assert.is_not_nil(res_disabled)
    assert.contains("disabled", res_disabled.contents.value)

    -- secret var inside comment line (row 6) is masked
    local res_secret = request_hover(client, buf, 6, 30)
    assert.is_not_nil(res_secret)
    assert.contains("********", res_secret.contents.value)
    assert.is_nil(res_secret.contents.value:find("super-secret-value", 1, true))

    -- outside {{var}} returns nil (defers to other LSPs like taplo)
    local res_nil, err_nil = request_hover(client, buf, 4, 1)
    assert.is_nil(err_nil)
    assert.is_nil(res_nil)
  end)

  ctx.it("handles multibyte characters for both utf-8 and utf-16 encodings", function()
    local line = 'label = "あいう{{base_url}}"'
    local buf = open_toml_buf(tmp_dir .. "/mb.toml", {
      "[collection.variables]",
      'base_url = "https://mb.example.com"',
      "",
      "[[request]]",
      'url = "https://mb.example.com"',
      line,
    })

    local uri = vim.uri_from_fname(tmp_dir .. "/mb.toml")
    -- "あいう" is 9 bytes in UTF-8, 3 code units in UTF-16
    local start_byte = line:find("{{", 1, true) - 1
    local end_byte = start_byte + #"{{base_url}}"
    local start_u16 = lsp._byte_to_utf_col(line, start_byte, "utf-16")
    local end_u16 = lsp._byte_to_utf_col(line, end_byte, "utf-16")
    assert.equals(start_byte - 6, start_u16)
    assert.equals(end_byte - 6, end_u16)

    local res_u8 = lsp._handle_hover({
      textDocument = { uri = uri },
      position = { line = 5, character = start_byte + 3 },
    }, "utf-8")
    assert.is_not_nil(res_u8)
    assert.equals(start_byte, res_u8.range.start.character)
    assert.equals(end_byte, res_u8.range["end"].character)

    local res_u16 = lsp._handle_hover({
      textDocument = { uri = uri },
      position = { line = 5, character = start_u16 + 3 },
    }, "utf-16")
    assert.is_not_nil(res_u16)
    assert.equals(start_u16, res_u16.range.start.character)
    assert.equals(end_u16, res_u16.range["end"].character)
  end)

  ctx.it("auto-attaches to postoffice:// buffers, reuses one client, and skips postoffice://response", function()
    local col_path = tmp_dir .. "/demo.postman_collection.json"
    h.write_file(col_path, '{"info":{"name":"Demo"}}\n')
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-po-lsp",
      [=[#!/usr/bin/env bash
cat <<'EOF'
[collection.variables]
endpoint = "https://virtual.example.com"

[[request]]
name = "Ping"
method = "GET"
url = "{{endpoint}}/ping"
EOF
]=]
    )
    config.setup({ cli_path = mock_cli })

    buffer.open(col_path)
    local vbuf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, vbuf)

    local standalone = open_toml_buf(tmp_dir .. "/second.toml", {
      "[collection]",
      'name = "Second"',
    })

    local v_clients = vim.lsp.get_clients({ bufnr = vbuf, name = lsp.CLIENT_NAME })
    local s_clients = vim.lsp.get_clients({ bufnr = standalone, name = lsp.CLIENT_NAME })
    assert.equals(1, #v_clients)
    assert.equals(1, #s_clients)
    assert.equals(v_clients[1].id, s_clients[1].id, "expected single reused client across buffers")

    local ready = vim.wait(1000, function()
      return v_clients[1].initialized
    end, 10)
    assert.is_true(ready)

    local res = request_hover(v_clients[1], vbuf, 6, 9)
    assert.is_not_nil(res)
    assert.contains("https://virtual.example.com", res.contents.value)

    -- postoffice://response must never attach
    local resp_buf = vim.api.nvim_create_buf(false, true)
    table.insert(created_bufs, resp_buf)
    vim.api.nvim_buf_set_name(resp_buf, "postoffice://response")
    vim.bo[resp_buf].filetype = "toml"
    assert.is_false(lsp.is_eligible_buffer(resp_buf))
    assert.is_nil(lsp.attach(resp_buf))
  end)

  ctx.it("watches standalone TOML buffers and attaches LSP when [collection] is added without diagnostics", function()
    vim.cmd("filetype on")
    local plain_path = tmp_dir .. "/Cargo.toml"
    local buf = open_toml_buf(plain_path, {
      "[package]",
      'name = "demo"',
    })
    assert.equals(0, #vim.lsp.get_clients({ bufnr = buf, name = lsp.CLIENT_NAME }))
    assert.is_nil(vim.b[buf].postoffice_diagnostics_attached)

    -- Adding [collection] attaches LSP but does NOT attach diagnostics/omnifunc (requires [[request]])
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, {
      "[collection]",
      'name = "Now a collection"',
    })
    vim.api.nvim_exec_autocmds("InsertLeave", { buffer = buf })
    assert.equals(1, #vim.lsp.get_clients({ bufnr = buf, name = lsp.CLIENT_NAME }))
    assert.is_nil(vim.b[buf].postoffice_diagnostics_attached)
  end)

  ctx.it("stops active client when disabled via setup() and re-attaches when re-enabled", function()
    local buf = open_toml_buf(tmp_dir .. "/toggle.toml", {
      "[collection]",
      'name = "Toggle"',
    })
    assert.equals(1, #vim.lsp.get_clients({ bufnr = buf, name = lsp.CLIENT_NAME }))

    postoffice.setup({ lsp = { hover = false } })
    local stopped = vim.wait(500, function()
      return #vim.lsp.get_clients({ name = lsp.CLIENT_NAME }) == 0
    end, 10)
    assert.is_true(stopped, "expected client stopped when lsp.hover=false")
    assert.is_nil(lsp.attach(buf))

    postoffice.setup({ lsp = { enabled = false } })
    assert.is_nil(lsp.attach(buf))

    postoffice.setup({ lsp = { enabled = true, hover = true } })
    assert.equals(1, #vim.lsp.get_clients({ bufnr = buf, name = lsp.CLIENT_NAME }))

    -- Also test disabling via lsp.enabled = false while client is active
    postoffice.setup({ lsp = { enabled = false, hover = true } })
    local stopped2 = vim.wait(500, function()
      return #vim.lsp.get_clients({ name = lsp.CLIENT_NAME }) == 0
    end, 10)
    assert.is_true(stopped2, "expected client stopped when lsp.enabled=false")
  end)

  ctx.it("handles edge cases: out-of-range utf-16, surrogate pair, unnamed buf, percent-encoded URI, close_once, and -32601", function()
    -- 1. Surrogate pair ("😀" = 4 UTF-8 bytes, 2 UTF-16 code units) and out-of-range UTF-16 column
    local s_path = tmp_dir .. "/my space.toml"
    local s_line = 'url = "😀{{tok}}"'
    open_toml_buf(s_path, {
      "[collection.variables]",
      'tok = "val"',
      "",
      "[[request]]",
      s_line,
    })
    local s_uri = vim.uri_from_fname(s_path)
    assert.contains("%20", s_uri)
    local start_b = s_line:find("{{", 1, true) - 1
    local start_u16 = lsp._byte_to_utf_col(s_line, start_b, "utf-16")
    assert.equals(9, start_u16) -- 'url = "' (7) + "😀" (2) = 9 UTF-16 code units

    local res_sp = lsp._handle_hover({
      textDocument = { uri = s_uri },
      position = { line = 4, character = start_u16 + 2 },
    }, "utf-16")
    assert.is_not_nil(res_sp)
    assert.equals(start_u16, res_sp.range.start.character)

    -- Out-of-range UTF-16 column must clamp to EOL and return nil (never falsely match {{tok}})
    local res_oor = lsp._handle_hover({
      textDocument = { uri = s_uri },
      position = { line = 4, character = 100 },
    }, "utf-16")
    assert.is_nil(res_oor)

    -- NaN / math.huge position returns nil cleanly
    assert.is_nil(lsp._handle_hover({
      textDocument = { uri = s_uri },
      position = { line = 0 / 0, character = 0 },
    }, "utf-8"))
    assert.is_nil(lsp._handle_hover({
      textDocument = { uri = s_uri },
      position = { line = 4, character = math.huge },
    }, "utf-8"))

    -- 2. Unnamed buffer with uri == "" / "file://"
    open_toml_buf("", {
      "[collection.variables]",
      'u = "unnamed-val"',
      "",
      "[[request]]",
      'url = "{{u}}"',
    })
    local res_unnamed = lsp._handle_hover({
      textDocument = { uri = "" },
      position = { line = 4, character = 8 },
    }, "utf-8")
    assert.is_not_nil(res_unnamed)
    assert.contains("unnamed-val", res_unnamed.contents.value)

    -- 3. Unimplemented method returns -32601 and exit/terminate call on_exit only once
    local exit_count = 0
    local srv = lsp._create_server_cmd({
      on_exit = function()
        exit_count = exit_count + 1
      end,
    })
    local method_err
    srv.request("textDocument/definition", {}, function(e)
      method_err = e
    end)
    assert.is_not_nil(method_err)
    assert.equals(-32601, method_err.code)

    srv.notify("exit")
    srv.notify("exit")
    srv.terminate()
    assert.equals(1, exit_count)
    assert.is_true(srv.is_closing())
  end)
end)
