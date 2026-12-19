local h = require("tests.helpers")
local assert = h.assert
local buffer = require("postoffice.buffer")
local completion = require("postoffice.completion")
local config = require("postoffice.config")
local diagnostics = require("postoffice.diagnostics")
local env = require("postoffice.env")
local hover = require("postoffice.hover")
local picker = require("postoffice.picker")
local vars = require("postoffice.vars")

return h.suite("editor_ux", function(ctx)
  local tmp_dir
  local orig_buf
  local created_bufs = {}

  ---@param lines string[]
  ---@param base_dir? string
  ---@return integer
  local function make_toml_buf(lines, base_dir)
    local buf = vim.api.nvim_create_buf(false, true)
    table.insert(created_bufs, buf)
    vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
    vim.bo[buf].filetype = "toml"
    if base_dir then
      vim.b[buf].postoffice_base_dir = base_dir
    end
    return buf
  end

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    orig_buf = vim.api.nvim_get_current_buf()
    created_bufs = {}
  end)

  ctx.after_each(function()
    if orig_buf and vim.api.nvim_buf_is_valid(orig_buf) then
      pcall(vim.api.nvim_win_set_buf, 0, orig_buf)
    end
    for _, b in ipairs(created_bufs) do
      diagnostics.clear(b)
      h.delete_buf(b)
    end
    created_bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ctx.it("resolves scope precedence (Global < Collection < Folder outer->inner < Environment) and applies .local.json overrides", function()
    local globals_path = tmp_dir .. "/team.postman_globals.json"
    local globals_local_path = tmp_dir .. "/team.postman_globals.local.json"
    local env_path = tmp_dir .. "/dev.postman_environment.json"
    local env_local_path = tmp_dir .. "/dev.postman_environment.local.json"

    h.write_file(
      globals_path,
      vim.json.encode({
        name = "Team Globals",
        values = {
          { key = "only_global", value = "g-val", enabled = true },
          { key = "shared_col", value = "from-global", enabled = true },
          { key = "shared_env", value = "from-global", enabled = true },
          { key = "global_override_me", value = "base-global", enabled = true },
        },
      })
    )
    h.write_file(
      globals_local_path,
      vim.json.encode({
        values = {
          { key = "global_override_me", value = "local-global", enabled = true },
          { key = "only_in_globals_local", value = "from-globals-local", enabled = true },
        },
      })
    )

    h.write_file(
      env_path,
      vim.json.encode({
        name = "Development",
        values = {
          { key = "shared_env", value = "from-env", enabled = true },
          { key = "env_local_override", value = "from-env-base", enabled = true },
          { key = "env_disabled_in_local", value = "active-in-base", enabled = true },
        },
      })
    )
    h.write_file(
      env_local_path,
      vim.json.encode({
        values = {
          { key = "env_local_override", value = "from-env-local", enabled = true },
          { key = "env_disabled_in_local", value = "ignored", enabled = false },
        },
      })
    )

    local lines = {
      "[collection]",
      'name = "Precedence Demo"',
      "",
      "[collection.variables]",
      'shared_col = "from-collection"',
      'shared_folder = "from-collection"',
      'shared_env = "from-collection"',
      "",
      "[[folder]]",
      'path = "API"',
      "",
      "[folder.variables]",
      'shared_folder = "from-outer-folder"',
      'outer_only = "outer-val"',
      'shared_env = "from-outer-folder"',
      "",
      "[[folder]]",
      'path = "API/Users"',
      "",
      "[folder.variables]",
      'shared_folder = "from-inner-folder"',
      "",
      "[[request]]",
      'name = "Top Level"',
      'method = "GET"',
      'url = "https://example.com/{{shared_col}}"',
      "",
      "[[request]]",
      'name = "Inner Folder Req"',
      'folder = "API/Users"',
      'method = "POST"',
      'url = "https://example.com/{{shared_folder}}"',
      "body = '''",
      "[collection.variables]",
      'shared_folder = "fake-inside-multiline"',
      "[[request]]",
      "'''",
    }

    local buf = make_toml_buf(lines, tmp_dir)
    env.set_active_env(buf, env_path)

    -- Top-level request (row 25 = url line of first request)
    local top_col = vars.resolve_var(buf, "shared_col", 25)
    assert.equals("defined", top_col.status)
    assert.equals("from-collection", top_col.value)
    assert.equals("collection", top_col.scope)

    local top_folder_var = vars.resolve_var(buf, "shared_folder", 25)
    assert.equals("from-collection", top_folder_var.value)
    assert.equals("collection", top_folder_var.scope)

    -- Inner folder request (row 31 = url line, row 34 = inside multiline body)
    for _, row in ipairs({ 31, 34 }) do
      local r_global = vars.resolve_var(buf, "only_global", row)
      assert.equals("defined", r_global.status)
      assert.equals("g-val", r_global.value)
      assert.equals("global", r_global.scope)

      -- CLI の postman.LoadGlobals に合わせて globals.local.json も上書き適用する
      local r_g_local = vars.resolve_var(buf, "global_override_me", row)
      assert.equals("defined", r_g_local.status)
      assert.equals("local-global", r_g_local.value)
      assert.equals("global", r_g_local.scope)

      local r_g_local_only = vars.resolve_var(buf, "only_in_globals_local", row)
      assert.equals("defined", r_g_local_only.status)
      assert.equals("from-globals-local", r_g_local_only.value)
      assert.equals("global", r_g_local_only.scope)

      local r_outer = vars.resolve_var(buf, "outer_only", row)
      assert.equals("outer-val", r_outer.value)
      assert.equals("folder", r_outer.scope)

      local r_inner = vars.resolve_var(buf, "shared_folder", row)
      assert.equals("from-inner-folder", r_inner.value)
      assert.equals("folder", r_inner.scope)

      local r_env = vars.resolve_var(buf, "shared_env", row)
      assert.equals("from-env", r_env.value)
      assert.equals("environment", r_env.scope)
      assert.equals("Development", r_env.env_name)

      local r_env_local = vars.resolve_var(buf, "env_local_override", row)
      assert.equals("from-env-local", r_env_local.value)
      assert.equals("environment", r_env_local.scope)

      local r_disabled_local = vars.resolve_var(buf, "env_disabled_in_local", row)
      assert.equals("disabled", r_disabled_local.status)
      assert.equals("environment", r_disabled_local.scope)
    end

    -- Dynamic variables
    local dyn = vars.resolve_var(buf, "$guid", 31)
    assert.equals("dynamic", dyn.status)
    assert.equals("dynamic", dyn.scope)
    assert.is_false(dyn.secret)
  end)

  ctx.it("masks secret values across resolve_var, list_completions, omnifunc, and hover.format_hover", function()
    local env_path = tmp_dir .. "/secret.postman_environment.json"
    local env_local_path = tmp_dir .. "/secret.postman_environment.local.json"
    local plaintext_secret = "super-secret-token-xyz-999"
    local local_secret = "overridden-secret-abc-123"

    h.write_file(
      env_path,
      vim.json.encode({
        name = "Staging",
        values = {
          { key = "api_token", value = plaintext_secret, type = "secret", enabled = true },
          { key = "inherited_secret", value = "base-sec", type = "secret", enabled = true },
          { key = "public_host", value = "https://staging.example.com", type = "default", enabled = true },
        },
      })
    )
    h.write_file(
      env_local_path,
      vim.json.encode({
        values = {
          { key = "inherited_secret", value = local_secret, enabled = true },
        },
      })
    )

    local buf = make_toml_buf({
      "[collection]",
      'name = "Secrets"',
      "",
      "[[request]]",
      'name = "Auth"',
      'method = "GET"',
      'url = "{{public_host}}/me?token={{api_token}}"',
    }, tmp_dir)
    env.set_active_env(buf, env_path)

    local r1 = vars.resolve_var(buf, "api_token", 6)
    assert.equals("defined", r1.status)
    assert.is_true(r1.secret)
    assert.equals("********", r1.display_value)
    assert.equals("Staging", r1.env_name)

    local r2 = vars.resolve_var(buf, "inherited_secret", 6)
    assert.equals("defined", r2.status)
    assert.is_true(r2.secret)
    assert.equals("********", r2.display_value)

    -- list_completions must never expose plaintext secrets
    local comps = vars.list_completions(buf, 6)
    local by_word = {}
    for _, item in ipairs(comps) do
      assert.is_nil(item.value)
      by_word[item.word] = item
    end
    assert.is_true(by_word["api_token"].secret)
    assert.equals("********", by_word["api_token"].display_value)
    assert.equals("********", by_word["api_token"].info)
    assert.equals("********", by_word["inherited_secret"].display_value)
    assert.equals("********", by_word["inherited_secret"].info)
    assert.equals("https://staging.example.com", by_word["public_host"].display_value)
    assert.is_not_nil(by_word["$guid"])
    assert.is_not_nil(by_word["$randomEmail"])

    -- hover.format_hover must mask secret and include metadata
    local md = table.concat(hover.format_hover(r1), "\n")
    assert.contains("{{api_token}}", md)
    assert.contains("********", md)
    assert.contains("Staging", md)
    assert.contains("environment", md)
    assert.is_nil(md:find(plaintext_secret, 1, true))
    assert.is_nil(hover.format_hover(r2)[1]:find(local_secret, 1, true))
    assert.is_nil(table.concat(hover.format_hover(r2), "\n"):find(local_secret, 1, true))
  end)

  ctx.it("emits vim.diagnostic warnings for undefined and disabled variables and refreshes on env.set_active_env", function()
    local env_a = tmp_dir .. "/a.postman_environment.json"
    local env_b = tmp_dir .. "/b.postman_environment.json"

    h.write_file(
      env_a,
      vim.json.encode({
        name = "Env A",
        values = {
          { key = "disabled_env_var", value = "off", enabled = false },
        },
      })
    )
    h.write_file(
      env_b,
      vim.json.encode({
        name = "Env B",
        values = {
          { key = "disabled_env_var", value = "on", enabled = true },
          { key = "missing_until_env_b", value = "resolved-now", enabled = true },
        },
      })
    )

    local buf = make_toml_buf({
      "[collection]",
      'name = "Diag Test"',
      "",
      "[collection.variables]",
      'base_url = "https://api.example.com"',
      '# disabled_col_var = "old"',
      "",
      "[[request]]",
      'name = "Check"',
      'method = "GET"',
      'url = "{{base_url}}/{{disabled_col_var}}/{{disabled_env_var}}/{{missing_until_env_b}}/{{$timestamp}}"',
      '# url = "{{ignored_comment_var}}"',
    }, tmp_dir)

    env.set_active_env(buf, env_a)
    diagnostics.refresh(buf)

    local diags = vim.diagnostic.get(buf, { namespace = diagnostics.namespace })
    assert.equals(3, #diags)

    local messages = {}
    for _, d in ipairs(diags) do
      assert.equals(vim.diagnostic.severity.WARN, d.severity)
      assert.equals(10, d.lnum) -- 0-based line 10 (the active url line, NOT line 11 comment)
      table.insert(messages, d.message)
    end
    local joined = table.concat(messages, "\n")
    assert.contains("Disabled variable: {{disabled_col_var}}", joined)
    assert.contains("Disabled variable: {{disabled_env_var}}", joined)
    assert.contains("Undefined variable: {{missing_until_env_b}}", joined)
    assert.is_nil(joined:find("ignored_comment_var", 1, true))
    assert.is_nil(joined:find("$timestamp", 1, true))
    assert.is_nil(joined:find("base_url", 1, true))

    -- Switching active env via env.set_active_env automatically triggers refresh_all()
    env.set_active_env(buf, env_b)
    local diags_after = vim.diagnostic.get(buf, { namespace = diagnostics.namespace })
    assert.equals(1, #diags_after)
    assert.equals("Disabled variable: {{disabled_col_var}}", diags_after[1].message)

    -- Disabling diagnostics in config clears diagnostics on refresh
    config.setup({ diagnostics = { enabled = false } })
    diagnostics.refresh(buf)
    local diags_cleared = vim.diagnostic.get(buf, { namespace = diagnostics.namespace })
    assert.equals(0, #diags_cleared)
  end)

  ctx.it("supports omnifunc findstart and filtered completion items", function()
    local env_path = tmp_dir .. "/comp.postman_environment.json"
    h.write_file(
      env_path,
      vim.json.encode({
        name = "CompEnv",
        values = {
          { key = "base_token", value = "secret-xyz", type = "secret", enabled = true },
        },
      })
    )

    local buf = make_toml_buf({
      "[collection.variables]",
      'base_url = "https://example.com"',
      'other_var = "abc"',
      "",
      "[[request]]",
      'name = "Req"',
      'method = "GET"',
      'url = "{{ba',
      'url2 = "{{base_url}}/users"',
    }, tmp_dir)
    env.set_active_env(buf, env_path)

    vim.api.nvim_win_set_buf(0, buf)

    -- Cursor at end of 'url = "{{ba' (1-based line 8, 0-based col 11)
    vim.api.nvim_win_set_cursor(0, { 8, 11 })
    local start_col = completion.omnifunc(1, "")
    assert.equals(9, start_col) -- right after "{{"

    local items = completion.omnifunc(0, "ba")
    assert.equals(2, #items)
    local by_word = {}
    for _, it in ipairs(items) do
      by_word[it.word] = it
    end
    assert.equals("[collection]", by_word["base_url"].menu)
    assert.equals("https://example.com", by_word["base_url"].info)
    assert.equals("[environment]", by_word["base_token"].menu)
    assert.equals("********", by_word["base_token"].info)

    -- Dynamic variable prefix
    local dyn_items = completion.omnifunc(0, "$g")
    assert.equals(1, #dyn_items)
    assert.equals("$guid", dyn_items[1].word)
    assert.equals("[dynamic]", dyn_items[1].menu)

    -- Not inside unclosed "{{" -> returns -3
    vim.api.nvim_win_set_cursor(0, { 9, 25 })
    assert.equals(-3, completion.omnifunc(1, ""))
  end)

  ctx.it("detects variable under cursor and shows hover floating window", function()
    local buf = make_toml_buf({
      "[collection.variables]",
      'base_url = "https://hover.example.com"',
      "",
      "[[request]]",
      'name = "HoverReq"',
      'method = "GET"',
      'url = "{{base_url}}/items"',
    }, tmp_dir)

    vim.api.nvim_win_set_buf(0, buf)

    -- Inside {{base_url}} (0-based row 6, col 10 is inside "base_url")
    local found = vars.get_var_under_cursor(buf, 6, 10)
    assert.is_not_nil(found)
    assert.equals("base_url", found.name)
    assert.equals(7, found.start_col)
    assert.equals(19, found.end_col)

    -- Outside {{base_url}} (col 20 is on 'i' of items)
    assert.is_nil(vars.get_var_under_cursor(buf, 6, 20))

    -- Calling hover.show outside variable notifies
    local notices = {}
    vim.notify = function(msg, level)
      table.insert(notices, { msg = msg, level = level })
    end
    vim.api.nvim_win_set_cursor(0, { 7, 20 })
    local fbuf_nil, fwin_nil = hover.show(buf)
    assert.is_nil(fbuf_nil)
    assert.is_nil(fwin_nil)
    assert.is_true(#notices > 0)

    -- Calling hover.show inside {{base_url}} opens floating preview
    vim.api.nvim_win_set_cursor(0, { 7, 10 })
    local fbuf, fwin = hover.show(buf)
    assert.is_not_nil(fbuf)
    assert.is_not_nil(fwin)
    local float_lines = vim.api.nvim_buf_get_lines(fbuf, 0, -1, false)
    local float_text = table.concat(float_lines, "\n")
    assert.contains("{{base_url}}", float_text)
    assert.contains("https://hover.example.com", float_text)
    if fwin and vim.api.nvim_win_is_valid(fwin) then
      pcall(vim.api.nvim_win_close, fwin, true)
    end
  end)

  ctx.it("lists requests (treesitter & fallback) and jumps cursor via picker.open", function()
    local buf = make_toml_buf({
      "[collection]",
      'name = "Picker Demo"',
      "",
      "[[request]]",
      'name = "List Users"',
      'folder = "Users"',
      'method = "GET"',
      'url = "https://example.com/users"',
      "",
      "[[request]]",
      'name = "Create User"',
      'folder = "Users/Admin"',
      'method = "POST"',
      'url = "https://example.com/users"',
    }, tmp_dir)

    local ts_reqs = picker.list_requests(buf)
    assert.equals(2, #ts_reqs)
    assert.equals(0, ts_reqs[1].index)
    assert.equals(4, ts_reqs[1].row)
    assert.equals("List Users", ts_reqs[1].name)
    assert.equals("GET", ts_reqs[1].method)
    assert.equals("Users", ts_reqs[1].folder)
    assert.equals(1, ts_reqs[2].index)
    assert.equals(10, ts_reqs[2].row)
    assert.equals("Create User", ts_reqs[2].name)
    assert.equals("POST", ts_reqs[2].method)
    assert.equals("Users/Admin", ts_reqs[2].folder)

    -- Fallback path when toml parser is unavailable
    local orig_get_parser = vim.treesitter.get_parser
    vim.treesitter.get_parser = function()
      error("no parser")
    end
    local ok_fb, fb_reqs = pcall(picker.list_requests, buf)
    vim.treesitter.get_parser = orig_get_parser
    assert.is_true(ok_fb)
    assert.equals(ts_reqs, fb_reqs)

    -- picker.open formats items and moves cursor to chosen request
    vim.api.nvim_win_set_buf(0, buf)
    vim.api.nvim_win_set_cursor(0, { 1, 0 })

    local orig_select = vim.ui.select
    local captured_labels = {}
    vim.ui.select = function(items, opts, on_choice)
      for _, it in ipairs(items) do
        table.insert(captured_labels, opts.format_item(it))
      end
      on_choice(items[2])
    end

    local ok_open, open_err = pcall(picker.open, buf)
    vim.ui.select = orig_select
    assert.is_true(ok_open, tostring(open_err))

    assert.equals("[GET] Users / List Users - https://example.com/users", captured_labels[1])
    assert.equals("[POST] Users/Admin / Create User - https://example.com/users", captured_labels[2])
    assert.equals({ 10, 0 }, vim.api.nvim_win_get_cursor(0))
  end)

  ctx.it("attaches omnifunc and diagnostics to standalone toml with [[request]] and postoffice:// buffers", function()
    vim.cmd("filetype on")

    -- Standalone .toml with [[request]]
    local standalone_path = tmp_dir .. "/collection.toml"
    h.write_file(
      standalone_path,
      table.concat({
        "[collection]",
        'name = "Standalone"',
        "",
        "[[request]]",
        'name = "Ping"',
        'method = "GET"',
        'url = "https://example.com/{{missing_standalone}}"',
      }, "\n") .. "\n"
    )

    vim.cmd.edit(vim.fn.fnameescape(standalone_path))
    local standalone_buf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, standalone_buf)

    assert.equals("toml", vim.bo[standalone_buf].filetype)
    assert.equals("v:lua.require'postoffice.completion'.omnifunc", vim.bo[standalone_buf].omnifunc)
    assert.is_true(vim.b[standalone_buf].postoffice_diagnostics_attached)
    local diags = vim.diagnostic.get(standalone_buf, { namespace = diagnostics.namespace })
    assert.equals(1, #diags)
    assert.contains("missing_standalone", diags[1].message)

    -- Standalone .toml WITHOUT [[request]] must NOT attach
    local plain_toml = tmp_dir .. "/Cargo.toml"
    h.write_file(plain_toml, '[package]\nname = "demo"\n')
    vim.cmd.edit(vim.fn.fnameescape(plain_toml))
    local plain_buf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, plain_buf)
    assert.is_nil(vim.b[plain_buf].postoffice_diagnostics_attached)

    -- postoffice:// buffer via buffer.open sets omnifunc and attaches diagnostics
    local col_path = tmp_dir .. "/virtual.postman_collection.json"
    h.write_file(col_path, '{"info":{"name":"V"}}\n')
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "mock-po",
      [=[#!/usr/bin/env bash
cat <<'EOF'
[collection]
name = "Virtual"

[[request]]
name = "Check"
method = "GET"
url = "https://example.com/{{virtual_missing}}"
EOF
]=]
    )
    config.setup({ cli_path = mock_cli })
    buffer.open(col_path)
    local vbuf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, vbuf)
    assert.equals("v:lua.require'postoffice.completion'.omnifunc", vim.bo[vbuf].omnifunc)
    assert.is_true(vim.b[vbuf].postoffice_diagnostics_attached)
    local vdiags = vim.diagnostic.get(vbuf, { namespace = diagnostics.namespace })
    assert.equals(1, #vdiags)
    assert.contains("virtual_missing", vdiags[1].message)

    -- User commands registered
    local cmds = vim.api.nvim_get_commands({})
    assert.is_not_nil(cmds.PostofficeHover)
    assert.is_not_nil(cmds.PostofficeRequests)
    assert.is_not_nil(cmds.PostofficeDiagnostics)
  end)

  ctx.it("scans # inside multiline/quoted strings and ignores trailing TOML comments outside strings", function()
    local buf = make_toml_buf({
      "[collection.variables]",
      'ok = "val"',
      "",
      "[[request]]",
      'name = "Comments"',
      'method = "POST"',
      'url = "https://example.com/{{ok}}" # {{ignored_trailing_comment}}',
      'url2 = "https://example.com/#frag/{{missing_after_hash_in_str}}" # {{ignored_after_str}}',
      'url3 = "escaped \\" # {{missing_in_escaped_quote}}" # {{ignored_after_escaped}}',
      "body = '''",
      "# {{missing_in_ml_literal}}",
      "''' # {{ignored_after_ml_literal}}",
      'body2 = """',
      'line \\""" # {{missing_in_ml_basic}}',
      '""" # {{ignored_after_ml_basic}}',
    }, tmp_dir)

    diagnostics.refresh(buf)
    local diags = vim.diagnostic.get(buf, { namespace = diagnostics.namespace })
    local messages = {}
    for _, d in ipairs(diags) do
      table.insert(messages, d.message)
    end
    table.sort(messages)

    assert.equals({
      "Undefined variable: {{missing_after_hash_in_str}}",
      "Undefined variable: {{missing_in_escaped_quote}}",
      "Undefined variable: {{missing_in_ml_basic}}",
      "Undefined variable: {{missing_in_ml_literal}}",
    }, messages)
  end)

  ctx.it("decodes basic string escapes in a single pass across vars and picker (treesitter & fallback)", function()
    assert.equals("\\n", vars.decode_basic_string([[\\n]]))
    assert.equals("a\nb", vars.decode_basic_string([[a\nb]]))
    assert.equals("a", vars.decode_basic_string([[\u0061]]))
    assert.equals("あ", vars.decode_basic_string([[\u3042]]))
    assert.equals("😀", vars.decode_basic_string([[\U0001F600]]))
    assert.equals('"', vars.decode_basic_string([[\"]]))
    assert.equals("\b\t\n\f\r", vars.decode_basic_string([[\b\t\n\f\r]]))

    local buf = make_toml_buf({
      "[collection.variables]",
      [["escaped\\n_key\u0061" = "val\\n_\\u0061_\\U0001F600"]],
      "",
      "[[request]]",
      'name = "Req\\nName \\u0061\\\\n"',
      'folder = "Dir\\u002FSub"',
      'method = "GET"',
      'url = "https://example.com/\\u0070\\u0061th"',
    }, tmp_dir)

    local resolved = vars.resolve_var(buf, "escaped\\n_keya", 4)
    assert.equals("defined", resolved.status)
    assert.equals("val\\n_\\u0061_\\U0001F600", resolved.value)
    assert.equals("val\\n_\\u0061_\\U0001F600", vars.decode_basic_string([[val\\n_\\u0061_\\U0001F600]]))
    -- Single-pass check on parsed TOML variable value:
    local doc = vars.parse_toml_document({
      "[collection.variables]",
      [["k\u0061\\n" = "v\\n\u0061\U0001F600"]],
    })
    assert.equals("v\\na😀", doc.collection_vars["ka\\n"])

    local ts_reqs = picker.list_requests(buf)
    assert.equals(1, #ts_reqs)
    assert.equals("Req\nName a\\n", ts_reqs[1].name)
    assert.equals("Dir/Sub", ts_reqs[1].folder)
    assert.equals("https://example.com/path", ts_reqs[1].url)

    local orig_get_parser = vim.treesitter.get_parser
    vim.treesitter.get_parser = function()
      error("no parser")
    end
    local ok_fb, fb_reqs = pcall(picker.list_requests, buf)
    vim.treesitter.get_parser = orig_get_parser
    assert.is_true(ok_fb)
    assert.equals(ts_reqs, fb_reqs)
  end)

  ctx.it("parses and normalizes TOML numeric variable values consistently with CLI ExtractString", function()
    local buf = make_toml_buf({
      "[collection.variables]",
      "n_underscore = 1_000",
      "n_exp_int = 1e3",
      "n_exp_frac = 1.5e-2",
      "n_plus = +42",
      "n_neg_float = -3.14",
      "n_hex = 0xff",
      "n_oct = 0o755",
      "n_bin = 0b1010",
      "n_neg_zero = -0",
      "",
      "[[request]]",
      'name = "Nums"',
      'method = "GET"',
      'url = "https://example.com"',
    }, tmp_dir)

    assert.equals("1000", vars.resolve_var(buf, "n_underscore", 12).value)
    assert.equals("1000", vars.resolve_var(buf, "n_exp_int", 12).value)
    assert.equals("0.015", vars.resolve_var(buf, "n_exp_frac", 12).value)
    assert.equals("42", vars.resolve_var(buf, "n_plus", 12).value)
    assert.equals("-3.14", vars.resolve_var(buf, "n_neg_float", 12).value)
    assert.equals("255", vars.resolve_var(buf, "n_hex", 12).value)
    assert.equals("493", vars.resolve_var(buf, "n_oct", 12).value)
    assert.equals("10", vars.resolve_var(buf, "n_bin", 12).value)
    assert.equals("0", vars.resolve_var(buf, "n_neg_zero", 12).value)
  end)

  ctx.it("stores multiline variable assignments in collection.variables, folder.variables, and request.path_variables", function()
    local lines = {
      "[collection.variables]",
      "col_lit = '''",
      "line1",
      "line2\\nraw",
      "'''",
      'col_basic = """',
      'hello \\',
      '  world\\n\\u0061\\\\n',
      '"""',
      "",
      "[[folder]]",
      'path = "Auth"',
      "",
      "[folder.variables]",
      "folder_ml = '''",
      "f-line1",
      "f-line2",
      "'''",
      "",
      "[[request]]",
      'name = "Multiline Vars"',
      'folder = "Auth"',
      'method = "GET"',
      'url = "https://example.com/{{col_lit}}/{{col_basic}}/{{folder_ml}}"',
      "",
      "[request.path_variables]",
      'id = """',
      'seg-1\\',
      '  -seg-2',
      '"""',
    }
    local buf = make_toml_buf(lines, tmp_dir)

    local r_col_lit = vars.resolve_var(buf, "col_lit", 23)
    assert.equals("defined", r_col_lit.status)
    assert.equals("line1\nline2\\nraw\n", r_col_lit.value)

    local r_col_basic = vars.resolve_var(buf, "col_basic", 23)
    assert.equals("defined", r_col_basic.status)
    assert.equals("hello world\na\\n\n", r_col_basic.value)

    local r_folder = vars.resolve_var(buf, "folder_ml", 23)
    assert.equals("defined", r_folder.status)
    assert.equals("f-line1\nf-line2\n", r_folder.value)

    local doc = vars.parse_toml_document(lines)
    assert.equals("seg-1-seg-2\n", doc.requests[1].path_variables["id"])
  end)

  ctx.it("ignores [[request]] inside multiline strings and attaches listeners when first [[request]] is added", function()
    vim.cmd("filetype on")

    -- 1. Standalone .toml with [[request]] ONLY inside multiline string must NOT attach
    local fake_req_path = tmp_dir .. "/fake_req.toml"
    h.write_file(
      fake_req_path,
      table.concat({
        'body = """',
        "[[request]]",
        'url = "https://example.com/{{ignored}}"',
        '"""',
      }, "\n") .. "\n"
    )
    vim.cmd.edit(vim.fn.fnameescape(fake_req_path))
    local fake_buf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, fake_buf)
    assert.is_false(vars.has_request_table(fake_buf))
    assert.is_nil(vim.b[fake_buf].postoffice_diagnostics_attached)

    -- 2. New/empty .toml buffer delays attachment until real [[request]] is added
    local delayed_path = tmp_dir .. "/delayed.toml"
    h.write_file(delayed_path, "")
    vim.cmd.edit(vim.fn.fnameescape(delayed_path))
    local delayed_buf = vim.api.nvim_get_current_buf()
    table.insert(created_bufs, delayed_buf)

    assert.equals("toml", vim.bo[delayed_buf].filetype)
    assert.is_nil(vim.b[delayed_buf].postoffice_diagnostics_attached)
    assert.is_false(vim.bo[delayed_buf].omnifunc == "v:lua.require'postoffice.completion'.omnifunc")

    -- Adding [[request]] inside a multiline string + TextChanged must still NOT attach
    vim.api.nvim_buf_set_lines(delayed_buf, 0, -1, false, {
      "body = '''",
      "[[request]]",
      "'''",
    })
    vim.api.nvim_exec_autocmds("TextChanged", { buffer = delayed_buf })
    assert.is_nil(vim.b[delayed_buf].postoffice_diagnostics_attached)

    -- Adding the first real [[request]] and triggering TextChanged attaches omnifunc & diagnostics
    vim.api.nvim_buf_set_lines(delayed_buf, 0, -1, false, {
      "[collection]",
      'name = "Delayed"',
      "",
      "[[request]]",
      'name = "First"',
      'method = "GET"',
      'url = "https://example.com/{{missing_delayed}}"',
    })
    vim.api.nvim_exec_autocmds("TextChanged", { buffer = delayed_buf })

    assert.is_true(vars.has_request_table(delayed_buf))
    assert.equals("v:lua.require'postoffice.completion'.omnifunc", vim.bo[delayed_buf].omnifunc)
    assert.is_true(vim.b[delayed_buf].postoffice_diagnostics_attached)
    local delayed_diags = vim.diagnostic.get(delayed_buf, { namespace = diagnostics.namespace })
    assert.equals(1, #delayed_diags)
    assert.contains("missing_delayed", delayed_diags[1].message)

    -- Temporary watch augroup should be removed after attachment
    local ok_au, watch_autocmds = pcall(vim.api.nvim_get_autocmds, { group = "PostofficeRequestWatch_" .. delayed_buf })
    assert.is_true((not ok_au) or (#watch_autocmds == 0))
  end)
end)
