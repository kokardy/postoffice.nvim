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
end)
