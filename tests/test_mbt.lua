local h = require("tests.helpers")
local assert = h.assert
local mbt = require("tests.mbt")

local buffer = require("postoffice.buffer")
local cli = require("postoffice.cli")
local config = require("postoffice.config")
local env = require("postoffice.env")
local response = require("postoffice.response")

---@return integer[]
local function find_response_wins()
  if not response._bufnr or not vim.api.nvim_buf_is_valid(response._bufnr) then
    return {}
  end
  return vim.fn.win_findbuf(response._bufnr)
end

---@param has_script boolean
---@return string[]
local function expected_visible_views(has_script)
  if has_script then
    return { "body", "headers", "request", "verbose", "tests" }
  end
  return { "body", "headers", "request", "verbose" }
end

---@param rng table
---@param with_tests boolean
---@param seq integer
---@return table, string
local function build_response_payload(rng, with_tests, seq)
  local variant = rng:choice({ "json", "text", "empty", "binary", "offloaded" })
  local status_choice = rng:choice({
    { code = 200, text = "200 OK" },
    { code = 302, text = "302 Found" },
    { code = 404, text = "404 Not Found" },
    { code = 500, text = "500 100% Error" },
  })

  local data = {
    status_code = status_choice.code,
    status_text = status_choice.text,
    proto = "HTTP/1.1",
    duration_ms = 10 + seq,
    size_bytes = 64,
    is_binary = false,
    content_type = "text/plain",
    body = "ok-" .. seq,
    body_file = "",
    headers = {
      { key = "X-Seq", value = tostring(seq) },
    },
    request = {
      method = "GET",
      url = "https://example.com/items/" .. seq,
      headers = {
        { key = "Accept", value = "application/json" },
      },
    },
    verbose = "* Connected\n> GET /items HTTP/1.1\n< HTTP/1.1 " .. status_choice.text .. "\n<\nbody\n* Timings: total=10ms",
    verbose_body_range = { start_line = 5, end_line = 5 },
  }

  if variant == "json" then
    data.content_type = "application/json; charset=utf-8"
    data.body = string.format('{\n  "seq": %d\n}', seq)
  elseif variant == "text" then
    data.content_type = "text/plain"
    data.body = "line1-" .. seq .. "\nline2"
  elseif variant == "empty" then
    data.content_type = "text/plain"
    data.body = ""
    data.size_bytes = 0
  elseif variant == "binary" then
    data.content_type = "image/png"
    data.is_binary = true
    data.body = ""
    data.size_bytes = 512
    data.body_file = rng:bool() and ("/tmp/postoffice/bin-" .. seq .. ".png") or ""
  elseif variant == "offloaded" then
    data.content_type = "application/json"
    data.is_binary = false
    data.body = ""
    data.size_bytes = 300000
    data.body_file = "/tmp/postoffice/large-" .. seq .. ".json"
  end

  if with_tests then
    local mode = rng:choice({ "tests", "logs", "errors" })
    if mode == "tests" then
      data.tests = {
        { name = "pass-" .. seq, passed = true },
        { name = "fail-" .. seq, passed = false, error = "mismatch" },
      }
    elseif mode == "logs" then
      data.console_logs = {
        { level = "log", message = "trace-" .. seq },
      }
    else
      data.script_errors = {
        "ReferenceError: x_" .. seq,
      }
    end
  end

  return data, variant
end

local function close_extra_windows(keep_win)
  for _, w in ipairs(vim.api.nvim_list_wins()) do
    if w ~= keep_win and vim.api.nvim_win_is_valid(w) then
      pcall(vim.api.nvim_win_close, w, true)
    end
  end
  if keep_win and vim.api.nvim_win_is_valid(keep_win) then
    vim.api.nvim_set_current_win(keep_win)
  end
end

return h.suite("mbt", function(ctx)
  ctx.it("response UI state machine preserves window, view, and buffer invariants", function()
    mbt.run({
      name = "response_ui",
      trials = 30,
      max_steps = 25,
      init = function()
        h.reset_postoffice_state()
        vim.notify = function() end
        local root_win = vim.api.nvim_get_current_win()
        close_extra_windows(root_win)
        return {
          root_win = root_win,
          seq = 0,
          has_data = false,
          has_script_output = false,
          is_loading = false,
          has_win = false,
          current_view = "body",
          last_data = nil,
          last_variant = nil,
        }
      end,
      actions = {
        {
          name = "show_with_tests",
          run = function(st, rng)
            st.seq = st.seq + 1
            local data, variant = build_response_payload(rng, true, st.seq)
            local prev_win = vim.api.nvim_get_current_win()
            response.show(data)
            if vim.api.nvim_win_is_valid(prev_win) then
              assert.equals(prev_win, vim.api.nvim_get_current_win(), "show should restore caller focus")
            end
            st.has_data = true
            st.has_script_output = true
            st.is_loading = false
            st.has_win = true
            st.current_view = "body"
            st.last_data = data
            st.last_variant = variant
            return variant
          end,
        },
        {
          name = "show_without_tests",
          run = function(st, rng)
            st.seq = st.seq + 1
            local data, variant = build_response_payload(rng, false, st.seq)
            local prev_win = vim.api.nvim_get_current_win()
            response.show(data)
            if vim.api.nvim_win_is_valid(prev_win) then
              assert.equals(prev_win, vim.api.nvim_get_current_win(), "show should restore caller focus")
            end
            st.has_data = true
            st.has_script_output = false
            st.is_loading = false
            st.has_win = true
            st.current_view = "body"
            st.last_data = data
            st.last_variant = variant
            return variant
          end,
        },
        {
          name = "show_loading",
          run = function(st)
            local prev_win = vim.api.nvim_get_current_win()
            response.show_loading()
            if vim.api.nvim_win_is_valid(prev_win) then
              assert.equals(prev_win, vim.api.nvim_get_current_win(), "show_loading should restore caller focus")
            end
            st.has_data = false
            st.has_script_output = false
            st.is_loading = true
            st.has_win = true
            st.last_data = nil
            st.last_variant = nil
          end,
        },
        {
          name = "set_view",
          run = function(st, rng)
            local v = rng:choice({ "body", "headers", "request", "verbose", "tests", "invalid_view" })
            response.set_view(v)
            if v ~= "invalid_view" then
              st.current_view = v
              st.has_win = true
            end
            return v
          end,
        },
        {
          name = "cycle_view",
          run = function(st, rng)
            local delta = rng:choice({ 1, -1 })
            response.cycle_view(delta)
            local views = expected_visible_views(st.has_script_output)
            local cur_idx = 1
            for i, v in ipairs(views) do
              if v == st.current_view then
                cur_idx = i
                break
              end
            end
            local next_idx = ((cur_idx - 1 + delta) % #views) + 1
            st.current_view = views[next_idx]
            st.has_win = true
            return tostring(delta) .. "->" .. st.current_view
          end,
        },
        {
          name = "toggle",
          run = function(st)
            response.toggle()
            if st.has_win then
              st.has_win = false
            elseif st.has_data then
              st.has_win = true
            end
          end,
        },
        {
          name = "close",
          run = function(st)
            response.close()
            st.has_win = false
          end,
        },
        {
          name = "user_close_win",
          run = function(st)
            local wins = find_response_wins()
            if #wins > 0 and #vim.api.nvim_list_wins() >= 2 then
              vim.api.nvim_win_close(wins[1], true)
              st.has_win = false
              return "closed"
            end
            return "noop"
          end,
        },
        {
          name = "user_wipe_buf",
          run = function(st)
            local bufnr = response._bufnr
            if bufnr and vim.api.nvim_buf_is_valid(bufnr) and (#vim.api.nvim_list_wins() >= 2 or not st.has_win) then
              vim.api.nvim_buf_delete(bufnr, { force = true })
              st.has_win = false
              return "wiped"
            end
            return "noop"
          end,
        },
        {
          name = "switch_split_dir",
          run = function(_, rng)
            local dir = rng:choice({ "vsplit", "split" })
            config.options.split_direction = dir
            return dir
          end,
        },
      },
      check = function(st)
        local wins = find_response_wins()
        assert.is_true(#wins <= 1, "response buffer must not appear in multiple windows")
        assert.equals(st.has_win, #wins == 1, "response window presence mismatch")
        assert.equals(st.current_view, response.get_current_view(), "current_view mismatch")

        if st.has_win then
          local win = wins[1]
          local bufnr = response._bufnr
          assert.is_not_nil(bufnr)
          assert.is_true(vim.api.nvim_buf_is_valid(bufnr), "response buffer must be valid")
          assert.equals("nofile", vim.bo[bufnr].buftype)
          assert.is_false(vim.bo[bufnr].swapfile)
          assert.is_false(vim.bo[bufnr].modifiable)

          local winbar = vim.wo[win].winbar
          assert.is_true(type(winbar) == "string" and winbar ~= "", "winbar must be non-empty")

          local lines = vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
          if not st.has_data then
            assert.contains("Postoffice: Running...", winbar)
            assert.equals({ "Running..." }, lines)
          else
            if st.has_script_output then
              assert.contains("Tests", winbar)
            else
              assert.is_nil(winbar:find("Tests", 1, true), "winbar should not show Tests tab without script output")
            end

            if st.current_view == "body" then
              if st.last_variant == "binary" then
                assert.equals("text", vim.bo[bufnr].filetype)
                assert.is_true(vim.startswith(lines[1], "[Binary response:"), "expected binary notice")
              elseif st.last_variant == "offloaded" then
                assert.equals("text", vim.bo[bufnr].filetype)
                assert.is_true(vim.startswith(lines[1], "[Large response:"), "expected large response notice")
              elseif st.last_variant == "empty" then
                assert.equals("text", vim.bo[bufnr].filetype)
                assert.equals({ "(empty body)" }, lines)
              elseif st.last_variant == "json" then
                assert.equals("json", vim.bo[bufnr].filetype)
                assert.equals("{", lines[1])
              elseif st.last_variant == "text" then
                assert.equals("text", vim.bo[bufnr].filetype)
                assert.is_true(vim.startswith(lines[1], "line1-"), "expected text body line1")
              end
            end
          end
        end
      end,
      cleanup = function(st)
        h.reset_postoffice_state()
        close_extra_windows(st.root_win)
      end,
    })
  end)

  ctx.it("buffer transparent edit lifecycle preserves disk file and modified state", function()
    mbt.run({
      name = "buffer_lifecycle",
      trials = 25,
      max_steps = 20,
      init = function()
        h.reset_postoffice_state()
        local tmp_dir = h.make_temp_dir()
        local col_path = tmp_dir .. "/mbt.postman_collection.json"
        local init_name = "InitCol"
        local init_json = vim.json.encode({ info = { name = init_name } }) .. "\n"
        h.write_file(col_path, init_json)

        local orig_run_sync = cli.run_sync
        local notifications = {}
        vim.notify = function(msg, level)
          table.insert(notifications, { msg = msg, level = level })
        end

        cli.run_sync = function(args, stdin_text)
          if args[1] == "convert" and args[2] == "json-to-toml" then
            local src = args[4]
            local ok_read, content = pcall(h.read_file, src)
            if not ok_read then
              return nil, "read error"
            end
            local ok_dec, parsed = pcall(vim.json.decode, content)
            if not ok_dec or type(parsed) ~= "table" or type(parsed.info) ~= "table" then
              return nil, "invalid JSON"
            end
            local toml = string.format('[collection]\nname = %q\n', tostring(parsed.info.name or ""))
            return toml, nil
          elseif args[1] == "convert" and args[2] == "toml-to-json" then
            local body = stdin_text or ""
            if body:find("INVALID_TOML", 1, true) then
              return nil, "invalid TOML syntax"
            end
            local extracted = body:match('name%s*=%s*"([^"]*)"')
            if not extracted then
              return nil, "missing collection name"
            end
            local out_json = vim.json.encode({ info = { name = extracted } }) .. "\n"
            return out_json, nil
          end
          return nil, "unexpected command"
        end

        buffer.open(col_path)
        local bufnr = vim.api.nvim_get_current_buf()

        return {
          tmp_dir = tmp_dir,
          col_path = col_path,
          bufnr = bufnr,
          orig_run_sync = orig_run_sync,
          notifications = notifications,
          seq = 0,
          disk_name = init_name,
          disk_json = init_json,
          buf_valid = true,
          buf_name = init_name,
          modified = false,
        }
      end,
      actions = {
        {
          name = "edit_valid",
          run = function(st)
            st.seq = st.seq + 1
            local next_name = "Valid-" .. st.seq
            vim.api.nvim_buf_set_lines(st.bufnr, 0, -1, false, {
              "[collection]",
              string.format('name = %q', next_name),
            })
            st.buf_valid = true
            st.buf_name = next_name
            st.modified = true
            return next_name
          end,
        },
        {
          name = "edit_invalid",
          run = function(st)
            st.seq = st.seq + 1
            vim.api.nvim_buf_set_lines(st.bufnr, 0, -1, false, {
              "INVALID_TOML " .. st.seq,
            })
            st.buf_valid = false
            st.modified = true
            return "seq=" .. st.seq
          end,
        },
        {
          name = "write_buf",
          run = function(st)
            local prev_notif_count = #st.notifications
            vim.cmd.write()
            if st.buf_valid then
              st.disk_name = st.buf_name
              st.disk_json = vim.json.encode({ info = { name = st.disk_name } }) .. "\n"
              st.modified = false
              return "saved:" .. st.disk_name
            else
              assert.is_true(#st.notifications > prev_notif_count, "failed write should emit error notification")
              assert.equals(vim.log.levels.ERROR, st.notifications[#st.notifications].level)
              return "rejected"
            end
          end,
        },
        {
          name = "reload_bang",
          run = function(st)
            vim.cmd.edit({ bang = true })
            st.buf_valid = true
            st.buf_name = st.disk_name
            st.modified = false
            return st.disk_name
          end,
        },
        {
          name = "external_change",
          run = function(st)
            st.seq = st.seq + 1
            local ext_name = "External-" .. st.seq
            local ext_json = vim.json.encode({ info = { name = ext_name } }) .. "\n"
            h.write_file(st.col_path, ext_json)
            st.disk_name = ext_name
            st.disk_json = ext_json
            return ext_name
          end,
        },
      },
      check = function(st)
        assert.is_true(vim.api.nvim_buf_is_valid(st.bufnr))
        assert.equals("acwrite", vim.bo[st.bufnr].buftype)
        assert.equals("toml", vim.bo[st.bufnr].filetype)
        assert.is_false(vim.bo[st.bufnr].swapfile)
        assert.equals(st.col_path, vim.b[st.bufnr].postoffice_source_json)
        assert.equals(st.modified, vim.bo[st.bufnr].modified)
        assert.equals(st.disk_json, h.read_file(st.col_path))

        local leftover_tmps = vim.fn.glob(st.tmp_dir .. "/*.postoffice.tmp.*", false, true)
        assert.equals(0, #leftover_tmps, "atomic write temp files must not remain on disk")
      end,
      cleanup = function(st)
        cli.run_sync = st.orig_run_sync
        h.delete_buf(st.bufnr)
        h.reset_postoffice_state()
        h.rm_rf(st.tmp_dir)
      end,
    })
  end)

  ctx.it("env multi-buffer selection and discovery state machine", function()
    mbt.run({
      name = "env_selection",
      trials = 25,
      max_steps = 20,
      init = function()
        h.reset_postoffice_state()
        vim.notify = function() end
        local tmp_dir = h.make_temp_dir()
        config.setup({ env_search_dirs = { tmp_dir } })

        local bufs = {}
        for i = 1, 4 do
          table.insert(bufs, vim.api.nvim_create_buf(false, true))
        end

        local specs = {
          {
            key = "dev",
            path = tmp_dir .. "/dev.postman_environment.json",
            local_path = tmp_dir .. "/dev.postman_environment.local.json",
            name = "Development",
          },
          {
            key = "staging",
            path = tmp_dir .. "/staging.postman_environment.json",
            local_path = tmp_dir .. "/staging.postman_environment.local.json",
            name = "Staging",
          },
          {
            key = "prod",
            path = tmp_dir .. "/prod.postman_environment.json",
            local_path = tmp_dir .. "/prod.postman_environment.local.json",
            name = "Production",
          },
        }

        local existing_envs = {
          [specs[1].path] = true,
          [specs[2].path] = true,
        }
        h.write_file(specs[1].path, '{"name":"Development"}\n')
        h.write_file(specs[1].local_path, '{"name":"Development Local"}\n')
        h.write_file(specs[2].path, '{"name":"Staging"}\n')

        return {
          tmp_dir = tmp_dir,
          bufs = bufs,
          specs = specs,
          existing_envs = existing_envs,
          model_buf_envs = {},
          model_default_env = nil,
          orig_ui_select = vim.ui.select,
        }
      end,
      actions = {
        {
          name = "set_active_env",
          run = function(st, rng)
            local buf = rng:choice(st.bufs)
            local spec = rng:choice(st.specs)
            env.set_active_env(buf, spec.path)
            st.model_buf_envs[buf] = spec.path
            st.model_default_env = spec.path
            return spec.key
          end,
        },
        {
          name = "clear_active_env",
          run = function(st, rng)
            local buf = rng:choice(st.bufs)
            env.set_active_env(buf, nil)
            st.model_buf_envs[buf] = ""
            st.model_default_env = nil
          end,
        },
        {
          name = "select_env_ui",
          run = function(st, rng)
            local buf = rng:choice(st.bufs)
            local mode = rng:choice({ "pick", "none", "cancel" })
            st.orig_ui_select = st.orig_ui_select or vim.ui.select
            vim.ui.select = function(choices, _, on_choice)
              if mode == "cancel" then
                on_choice(nil)
              elseif mode == "none" then
                on_choice(choices[1])
                st.model_buf_envs[buf] = ""
                st.model_default_env = nil
              else
                local picked = rng:choice(choices)
                on_choice(picked)
                if picked.path == nil then
                  st.model_buf_envs[buf] = ""
                  st.model_default_env = nil
                else
                  st.model_buf_envs[buf] = picked.path
                  st.model_default_env = picked.path
                end
              end
            end
            local ok, err = pcall(env.select_env, buf)
            vim.ui.select = st.orig_ui_select
            if not ok then
              error(err)
            end
            return mode
          end,
        },
        {
          name = "mutate_env_files",
          run = function(st, rng)
            local spec = rng:choice(st.specs)
            local target_local = rng:bool()
            if target_local then
              if vim.uv.fs_stat(spec.local_path) then
                vim.fn.delete(spec.local_path)
                return "del_local:" .. spec.key
              else
                h.write_file(spec.local_path, '{"name":"Local"}\n')
                return "add_local:" .. spec.key
              end
            else
              if st.existing_envs[spec.path] then
                vim.fn.delete(spec.path)
                st.existing_envs[spec.path] = nil
                return "del_env:" .. spec.key
              else
                h.write_file(spec.path, string.format('{"name":%q}\n', spec.name))
                st.existing_envs[spec.path] = true
                return "add_env:" .. spec.key
              end
            end
          end,
        },
      },
      check = function(st)
        for _, buf in ipairs(st.bufs) do
          local want_env
          local v = st.model_buf_envs[buf]
          if v == "" then
            want_env = nil
          elseif v ~= nil then
            want_env = v
          else
            want_env = st.model_default_env
          end
          assert.equals(want_env, env.get_active_env(buf), "get_active_env mismatch")
        end

        local want_paths = {}
        for p, exists in pairs(st.existing_envs) do
          if exists then
            table.insert(want_paths, p)
          end
        end
        table.sort(want_paths)

        local discovered = env.discover_envs(st.bufs[1])
        local got_paths = {}
        for _, item in ipairs(discovered) do
          assert.is_false(vim.endswith(item.path, ".postman_environment.local.json"), "local override must be excluded")
          table.insert(got_paths, item.path)
        end
        assert.equals(want_paths, got_paths, "discover_envs paths mismatch")
      end,
      cleanup = function(st)
        vim.ui.select = st.orig_ui_select
        for _, buf in ipairs(st.bufs) do
          h.delete_buf(buf)
        end
        h.reset_postoffice_state()
        h.rm_rf(st.tmp_dir)
      end,
    })
  end)
end)
