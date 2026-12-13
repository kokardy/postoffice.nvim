local h = require("tests.helpers")
local assert = h.assert
local config = require("postoffice.config")
local env = require("postoffice.env")

return h.suite("env", function(ctx)
  local tmp_dir
  local orig_cwd
  local bufs = {}

  local function new_buf()
    local b = vim.api.nvim_create_buf(false, true)
    table.insert(bufs, b)
    return b
  end

  ctx.before_each(function()
    h.reset_postoffice_state()
    tmp_dir = h.make_temp_dir()
    orig_cwd = vim.fn.getcwd()
    bufs = {}
  end)

  ctx.after_each(function()
    vim.fn.chdir(orig_cwd)
    for _, b in ipairs(bufs) do
      h.delete_buf(b)
    end
    bufs = {}
    h.reset_postoffice_state()
    h.rm_rf(tmp_dir)
  end)

  ctx.it("discovers *.postman_environment.json and excludes *.postman_environment.local.json", function()
    local dev_env = tmp_dir .. "/dev.postman_environment.json"
    local prod_env = tmp_dir .. "/nested/prod.postman_environment.json"
    local local_env = tmp_dir .. "/dev.postman_environment.local.json"
    local nested_local = tmp_dir .. "/nested/secret.postman_environment.local.json"
    local globals_file = tmp_dir .. "/team.postman_globals.json"
    local collection_file = tmp_dir .. "/api.postman_collection.json"

    h.write_file(dev_env, '{"name": "Development"}\n')
    h.write_file(prod_env, '{"environment": {"name": "Production"}}\n')
    h.write_file(local_env, '{"name": "Local Override"}\n')
    h.write_file(nested_local, '{"name": "Nested Local"}\n')
    h.write_file(globals_file, '{"name": "Globals"}\n')
    h.write_file(collection_file, '{"info": {"name": "API"}}\n')

    config.setup({ env_search_dirs = { tmp_dir } })
    local buf = new_buf()
    local items = env.discover_envs(buf)

    assert.equals(2, #items)
    local paths = { items[1].path, items[2].path }
    table.sort(paths)
    assert.equals({ dev_env, prod_env }, paths)

    local labels_by_path = {}
    for _, item in ipairs(items) do
      labels_by_path[item.path] = item.label
    end
    assert.contains("Development", labels_by_path[dev_env])
    assert.contains("Production", labels_by_path[prod_env])
  end)

  ctx.it("finds *.postman_globals.json in base_dir or git root and returns nil when absent", function()
    local root_dir = tmp_dir .. "/repo"
    local sub_dir = root_dir .. "/collections"
    vim.fn.mkdir(root_dir .. "/.git", "p")
    vim.fn.mkdir(sub_dir, "p")
    vim.fn.chdir(sub_dir)

    local buf = new_buf()
    vim.b[buf].postoffice_base_dir = sub_dir

    -- No globals file yet
    assert.is_nil(env.find_globals(buf))

    -- Globals placed at git root is discovered from nested base_dir
    local globals_path = root_dir .. "/workspace.postman_globals.json"
    h.write_file(globals_path, '{"name": "Workspace Globals", "values": []}\n')
    assert.equals(globals_path, env.find_globals(buf))

    -- Environments in git root are also discovered when env_search_dirs is unset
    local root_env = root_dir .. "/staging.postman_environment.json"
    local root_local = root_dir .. "/staging.postman_environment.local.json"
    h.write_file(root_env, '{"name": "Staging"}\n')
    h.write_file(root_local, '{"name": "Staging Local"}\n')

    local discovered = env.discover_envs(buf)
    assert.equals(1, #discovered)
    assert.equals(root_env, discovered[1].path)
  end)

  ctx.it("manages per-buffer and default active environment with set_active_env and get_active_env", function()
    local buf1 = new_buf()
    local buf2 = new_buf()
    local buf3 = new_buf()
    local env_a = tmp_dir .. "/a.postman_environment.json"
    local env_b = tmp_dir .. "/b.postman_environment.json"

    assert.is_nil(env.get_active_env(buf1))
    assert.is_nil(env.get_active_env(buf2))

    -- Setting env on buf1 also updates default env for unassigned buffers
    env.set_active_env(buf1, env_a)
    assert.equals(env_a, env.get_active_env(buf1))
    assert.equals(env_a, env.get_active_env(buf2))

    -- Overriding env on buf2 does not alter buf1
    env.set_active_env(buf2, env_b)
    assert.equals(env_a, env.get_active_env(buf1))
    assert.equals(env_b, env.get_active_env(buf2))
    assert.equals(env_b, env.get_active_env(buf3))

    -- Clearing env on buf1 clears buf1 and default env, while buf2 keeps its override
    env.set_active_env(buf1, nil)
    assert.is_nil(env.get_active_env(buf1))
    assert.is_nil(env.get_active_env(buf3))
    assert.equals(env_b, env.get_active_env(buf2))
  end)

  ctx.it("scopes default environment per git root so different repos do not share envs", function()
    local repo_a = tmp_dir .. "/repo_a"
    local repo_b = tmp_dir .. "/repo_b"
    vim.fn.mkdir(repo_a .. "/.git", "p")
    vim.fn.mkdir(repo_a .. "/sub", "p")
    vim.fn.mkdir(repo_b .. "/.git", "p")

    local env_a = repo_a .. "/prod.postman_environment.json"
    local col_a1 = repo_a .. "/sub/req1.toml"
    local col_a2 = repo_a .. "/req2.toml"
    local col_b1 = repo_b .. "/untrusted.toml"
    h.write_file(env_a, '{"name":"Prod"}\n')
    h.write_file(col_a1, '[[request]]\nurl = "https://a1"\n')
    h.write_file(col_a2, '[[request]]\nurl = "https://a2"\n')
    h.write_file(col_b1, '[[request]]\nurl = "https://b1"\n')

    vim.cmd.edit(vim.fn.fnameescape(col_a1))
    local buf_a1 = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_a1)
    vim.cmd.edit(vim.fn.fnameescape(col_a2))
    local buf_a2 = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_a2)
    vim.cmd.edit(vim.fn.fnameescape(col_b1))
    local buf_b1 = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_b1)

    env.set_active_env(buf_a1, env_a)
    assert.equals(env_a, env.get_active_env(buf_a1))
    assert.equals(env_a, env.get_active_env(buf_a2))
    assert.is_nil(env.get_active_env(buf_b1))

    -- Non-git directories isolate by base_dir and do not share with git repos
    local nongit_a = tmp_dir .. "/nongit_a"
    local nongit_b = tmp_dir .. "/nongit_b"
    vim.fn.mkdir(nongit_a, "p")
    vim.fn.mkdir(nongit_b, "p")
    local env_ng = nongit_a .. "/dev.postman_environment.json"
    local col_ng_a = nongit_a .. "/a.toml"
    local col_ng_b = nongit_b .. "/b.toml"
    h.write_file(env_ng, '{"name":"NG"}\n')
    h.write_file(col_ng_a, '[[request]]\nurl = "https://nga"\n')
    h.write_file(col_ng_b, '[[request]]\nurl = "https://ngb"\n')

    vim.cmd.edit(vim.fn.fnameescape(col_ng_a))
    local buf_nga = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_nga)
    vim.cmd.edit(vim.fn.fnameescape(col_ng_b))
    local buf_ngb = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_ngb)

    env.set_active_env(buf_nga, env_ng)
    assert.equals(env_ng, env.get_active_env(buf_nga))
    assert.is_nil(env.get_active_env(buf_ngb))
    assert.is_nil(env.get_active_env(buf_b1))

    -- Clearing env in one scope does not clear default env in another scope
    env.set_active_env(buf_nga, nil)
    assert.is_nil(env.get_active_env(buf_nga))
    assert.equals(env_a, env.get_active_env(buf_a2))
  end)

  ctx.it("get_source_path falls back to standalone buffer path and passes --source in run/copy_curl", function()
    vim.notify = function() end
    local postoffice = require("postoffice")
    local curl = require("postoffice.curl")
    local captured_file = tmp_dir .. "/captured-args.txt"
    local mock_cli = h.write_mock_script(
      tmp_dir,
      "capture-cli",
      string.format(
        [[#!/usr/bin/env bash
printf '%%s\n' "$@" >> %q
printf '{"status_code":200,"status_text":"200 OK","headers":[],"body":"ok","request":{"method":"GET","url":"https://example.com","headers":[]},"warnings":[]}\n'
]],
        captured_file
      )
    )
    config.setup({ cli_path = mock_cli })

    local toml_a = tmp_dir .. "/first.toml"
    local toml_b = tmp_dir .. "/second.toml"
    h.write_file(toml_a, '[[request]]\nmethod = "GET"\nurl = "https://example.com/a"\n')
    h.write_file(toml_b, '[[request]]\nmethod = "GET"\nurl = "https://example.com/b"\n')

    -- Standalone TOML buffer gets its full path as source_path
    vim.cmd.edit(vim.fn.fnameescape(toml_a))
    local buf_a = vim.api.nvim_get_current_buf()
    table.insert(bufs, buf_a)
    assert.equals(vim.fn.fnamemodify(toml_a, ":p"), env.get_source_path(buf_a))

    -- postoffice_source_json overrides buffer name when present
    vim.b[buf_a].postoffice_source_json = "/explicit/col.json"
    assert.equals("/explicit/col.json", env.get_source_path(buf_a))
    vim.b[buf_a].postoffice_source_json = nil

    -- Unnamed / postoffice:// buffer without postoffice_source_json returns nil
    local unnamed = new_buf()
    assert.is_nil(env.get_source_path(unnamed))
    local virtual_buf = new_buf()
    vim.api.nvim_buf_set_name(virtual_buf, "postoffice:///tmp/col.json")
    assert.is_nil(env.get_source_path(virtual_buf))

    -- M.run and curl.copy pass distinct --source for standalone .toml files in the same dir
    local treesitter = require("postoffice.treesitter")
    local orig_get_request_index = treesitter.get_request_index
    treesitter.get_request_index = function()
      return 0, nil
    end
    local ok_exec, exec_err = pcall(function()
      vim.api.nvim_set_current_buf(buf_a)
      local done_run = false
      postoffice.run(function()
        done_run = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done_run
      end, 10), "postoffice.run timed out")

      vim.cmd.edit(vim.fn.fnameescape(toml_b))
      local buf_b = vim.api.nvim_get_current_buf()
      table.insert(bufs, buf_b)
      local done_curl = false
      curl.copy(buf_b, false, function()
        done_curl = true
      end)
      assert.is_true(vim.wait(3000, function()
        return done_curl
      end, 10), "curl.copy timed out")
    end)
    treesitter.get_request_index = orig_get_request_index
    assert.is_true(ok_exec, exec_err)

    local args_text = h.read_file(captured_file)
    assert.contains(vim.fn.fnamemodify(toml_a, ":p"), args_text)
    assert.contains(vim.fn.fnamemodify(toml_b, ":p"), args_text)
    assert.contains("--max-inline-body-bytes\n262144", args_text)
    assert.contains("--response-body-dir", args_text)
  end)
end)
