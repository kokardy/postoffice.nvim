local h = require("tests.helpers")
local assert = h.assert
local treesitter = require("postoffice.treesitter")

---@return boolean
local function ensure_toml_parser()
  local ok_add = pcall(vim.treesitter.language.add, "toml")
  if not ok_add then
    local data_dir = vim.fn.stdpath("data")
    local candidates = {
      data_dir .. "/site",
      data_dir .. "/lazy/nvim-treesitter",
    }
    for _, dir in ipairs(candidates) do
      if vim.fn.isdirectory(dir) == 1 then
        vim.opt.rtp:append(dir)
      end
    end
    pcall(vim.treesitter.language.add, "toml")
  end

  local buf = vim.api.nvim_create_buf(false, true)
  local ok_parser, parser = pcall(vim.treesitter.get_parser, buf, "toml")
  h.delete_buf(buf)
  return ok_parser and parser ~= nil
end

local HAS_TOML_PARSER = ensure_toml_parser()

---@param lines string[]
---@return integer
local function make_toml_buf(lines)
  local buf = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
  vim.bo[buf].filetype = "toml"
  return buf
end

---@param ntype string
---@param start_row? integer
---@param text? string
---@param children? table[]
---@return table
local function make_mock_node(ntype, start_row, text, children)
  return {
    _type = ntype,
    _start_row = start_row or 0,
    _text = text or "",
    _children = children or {},
    type = function(self)
      return self._type
    end,
    range = function(self)
      return self._start_row, 0, self._start_row, 0
    end,
    iter_children = function(self)
      local i = 0
      return function()
        i = i + 1
        return self._children[i]
      end
    end,
  }
end

---@param key_parts string[]
---@return table
local function make_key_node(key_parts)
  if #key_parts == 1 then
    return make_mock_node("bare_key", 0, key_parts[1])
  end
  local subs = {}
  for idx, part in ipairs(key_parts) do
    local is_quoted = part:sub(1, 1) == '"' or part:sub(1, 1) == "'"
    table.insert(subs, make_mock_node(is_quoted and "quoted_key" or "bare_key", 0, part))
    if idx < #key_parts then
      table.insert(subs, make_mock_node(".", 0, "."))
    end
  end
  return make_mock_node("dotted_key", 0, table.concat(key_parts, "."), subs)
end

---@param bufnr integer
---@param top_nodes table[]
---@param fn fun()
local function with_mock_toml_ast(bufnr, top_nodes, fn)
  local orig_get_parser = vim.treesitter.get_parser
  local orig_get_node_text = vim.treesitter.get_node_text

  local root = make_mock_node("document", 0, "", top_nodes)
  local mock_tree = {
    root = function()
      return root
    end,
  }
  local mock_parser = {
    parse = function()
      return { mock_tree }
    end,
  }

  vim.treesitter.get_parser = function(target_buf, lang)
    if target_buf == bufnr and lang == "toml" then
      return mock_parser
    end
    return orig_get_parser(target_buf, lang)
  end
  vim.treesitter.get_node_text = function(node, target_buf)
    if target_buf == bufnr and type(node) == "table" and node._text ~= nil then
      return node._text
    end
    return orig_get_node_text(node, target_buf)
  end

  local ok, err = xpcall(fn, debug.traceback)
  vim.treesitter.get_parser = orig_get_parser
  vim.treesitter.get_node_text = orig_get_node_text
  if not ok then
    error(err, 0)
  end
end

return h.suite("treesitter", function(ctx)
  local created_bufs = {}

  local function track_buf(lines)
    local buf = make_toml_buf(lines)
    table.insert(created_bufs, buf)
    return buf
  end

  ctx.after_each(function()
    for _, buf in ipairs(created_bufs) do
      h.delete_buf(buf)
    end
    created_bufs = {}
  end)

  ctx.it("[unit] identifies 0-based request_index, subtables, boundaries, and out-of-range rows", function()
    local line_count = 38
    local buf = track_buf(vim.split(string.rep("\n", line_count - 1), "\n", { plain = true }))
    local ast = {
      make_mock_node("table", 0, "", { make_key_node({ "collection" }) }),
      make_mock_node("table", 3, "", { make_key_node({ "collection", "variables" }) }),
      make_mock_node("table_array_element", 6, "", { make_key_node({ "request" }) }),
      make_mock_node("table", 11, "", { make_key_node({ "request", "headers" }) }),
      make_mock_node("table", 14, "", { make_key_node({ "request", "body" }) }),
      make_mock_node("table", 17, "", { make_key_node({ "request", '"query"' }) }),
      make_mock_node("table_array_element", 20, "", { make_key_node({ "folder" }) }),
      make_mock_node("table_array_element", 23, "", { make_key_node({ "request" }) }),
      make_mock_node("table", 28, "", { make_key_node({ "request", "auth" }) }),
      make_mock_node("table", 31, "", { make_key_node({ "collection" }) }),
      make_mock_node("table_array_element", 34, "", { make_key_node({ "request" }) }),
    }

    with_mock_toml_ast(buf, ast, function()
      for _, row in ipairs({ 0, 1, 3, 4 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(idx, "row " .. row)
        assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
      end

      for _, row in ipairs({ 6, 7, 11, 14, 17, 19 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(err, "row " .. row)
        assert.equals(0, idx, "row " .. row)
      end

      for _, row in ipairs({ 20, 22 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(idx, "row " .. row)
        assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
      end

      for _, row in ipairs({ 23, 28, 30 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(err, "row " .. row)
        assert.equals(1, idx, "row " .. row)
      end

      for _, row in ipairs({ 31, 33 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(idx, "row " .. row)
        assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
      end

      for _, row in ipairs({ 34, 37 }) do
        local idx, err = treesitter.get_request_index(buf, row)
        assert.is_nil(err, "row " .. row)
        assert.equals(2, idx, "row " .. row)
      end

      local idx_neg, err_neg = treesitter.get_request_index(buf, -1)
      assert.is_nil(idx_neg)
      assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err_neg)

      local idx_past, err_past = treesitter.get_request_index(buf, line_count)
      assert.is_nil(idx_past)
      assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err_past)
    end)
  end)

  ctx.it("[unit] handles empty request list, cursor_row omission, and missing parser errors", function()
    local buf = track_buf({
      "[collection]",
      'name = "Empty"',
      "",
      "[[request]]",
      'url = "https://example.com/1"',
      "",
      "[[request]]",
      'url = "https://example.com/2"',
    })

    -- No [[request]] in AST
    with_mock_toml_ast(buf, {
      make_mock_node("table", 0, "", { make_key_node({ "collection" }) }),
    }, function()
      local idx, err = treesitter.get_request_index(buf, 0)
      assert.is_nil(idx)
      assert.contains("バッファ内に `[[request]]` が定義されていません", err)
    end)

    -- Uses current window cursor when cursor_row is omitted
    with_mock_toml_ast(buf, {
      make_mock_node("table", 0, "", { make_key_node({ "collection" }) }),
      make_mock_node("table_array_element", 3, "", { make_key_node({ "request" }) }),
      make_mock_node("table_array_element", 6, "", { make_key_node({ "request" }) }),
    }, function()
      local orig_buf = vim.api.nvim_get_current_buf()
      vim.api.nvim_win_set_buf(0, buf)
      vim.api.nvim_win_set_cursor(0, { 8, 0 }) -- 0-based row 7 -> second request (index 1)
      local idx, err = treesitter.get_request_index(buf)
      vim.api.nvim_win_set_buf(0, orig_buf)
      assert.is_nil(err)
      assert.equals(1, idx)
    end)

    -- Missing parser error message
    local orig_get_parser = vim.treesitter.get_parser
    vim.treesitter.get_parser = function()
      error("no parser for toml")
    end
    local ok, idx, err = pcall(treesitter.get_request_index, buf, 0)
    vim.treesitter.get_parser = orig_get_parser
    assert.is_true(ok)
    assert.is_nil(idx)
    assert.contains("Treesitter の `toml` パーサーが見つかりません", err)
  end)

  ctx.it("[integration] identifies 0-based request_index across multiple [[request]] blocks and [request.*] subtables", function()
    if not HAS_TOML_PARSER then
      h.skip("toml treesitter parser not available")
    end

    local lines = {
      "[collection]",                -- 0
      'name = "Demo"',               -- 1
      "",                            -- 2
      "[collection.variables]",      -- 3
      'base_url = "https://x.test"', -- 4
      "",                            -- 5
      "[[request]]",                 -- 6  -> request 0
      'name = "First"',              -- 7
      'method = "GET"',              -- 8
      'url = "{{base_url}}/1"',      -- 9
      "",                            -- 10
      "[request.headers]",           -- 11 -> request 0
      'Accept = "application/json"', -- 12
      "",                            -- 13
      "[request.body]",              -- 14 -> request 0
      'raw = "{}"',                  -- 15
      "",                            -- 16
      '[request."query"]',           -- 17 -> request 0 (quoted subtable)
      'page = "1"',                  -- 18
      "",                            -- 19
      "[[folder]]",                  -- 20 -> boundary
      'name = "Auth"',               -- 21
      "",                            -- 22
      "[[request]]",                 -- 23 -> request 1
      'name = "Second"',             -- 24
      'method = "POST"',             -- 25
      'url = "{{base_url}}/2"',      -- 26
      "",                            -- 27
      "[request.auth]",              -- 28 -> request 1
      'type = "bearer"',             -- 29
      "",                            -- 30
      "[collection]",                -- 31 -> boundary
      'extra = "tail"',              -- 32
      "",                            -- 33
      "[[request]]",                 -- 34 -> request 2
      'name = "Third"',              -- 35
      'method = "DELETE"',           -- 36
      'url = "{{base_url}}/3"',      -- 37
    }
    local buf = track_buf(lines)

    -- Before first [[request]] ([collection] and [collection.variables])
    for _, row in ipairs({ 0, 1, 3, 4 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(idx, "row " .. row)
      assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
    end

    -- Inside request 0 and its [request.*] subtables
    for _, row in ipairs({ 6, 7, 9, 11, 12, 14, 15, 17, 18 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(err, "row " .. row)
      assert.equals(0, idx, "row " .. row)
    end

    -- [[folder]] boundary terminates request 0
    for _, row in ipairs({ 20, 21 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(idx, "row " .. row)
      assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
    end

    -- Inside request 1 and [request.auth]
    for _, row in ipairs({ 23, 24, 26, 28, 29 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(err, "row " .. row)
      assert.equals(1, idx, "row " .. row)
    end

    -- [collection] boundary terminates request 1
    for _, row in ipairs({ 31, 32 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(idx, "row " .. row)
      assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err)
    end

    -- Inside request 2 up to EOF
    for _, row in ipairs({ 34, 35, 37 }) do
      local idx, err = treesitter.get_request_index(buf, row)
      assert.is_nil(err, "row " .. row)
      assert.equals(2, idx, "row " .. row)
    end
  end)

  ctx.it("returns nil and error for out-of-range cursor rows", function()
    if not HAS_TOML_PARSER then
      h.skip("toml treesitter parser not available")
    end

    local buf = track_buf({
      "[[request]]",
      'name = "Only"',
      'method = "GET"',
      'url = "https://example.com"',
    })

    local idx_neg, err_neg = treesitter.get_request_index(buf, -1)
    assert.is_nil(idx_neg)
    assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err_neg)

    local idx_past, err_past = treesitter.get_request_index(buf, 4)
    assert.is_nil(idx_past)
    assert.contains("カーソル位置に実行対象の `[[request]]` がありません", err_past)
  end)

  ctx.it("returns nil and error when buffer has no [[request]]", function()
    if not HAS_TOML_PARSER then
      h.skip("toml treesitter parser not available")
    end

    local buf = track_buf({
      "[collection]",
      'name = "Empty"',
      "",
      "[[folder]]",
      'name = "Only Folder"',
    })

    local idx, err = treesitter.get_request_index(buf, 0)
    assert.is_nil(idx)
    assert.contains("バッファ内に `[[request]]` が定義されていません", err)
  end)

  ctx.it("uses current window cursor row when cursor_row argument is omitted", function()
    if not HAS_TOML_PARSER then
      h.skip("toml treesitter parser not available")
    end

    local buf = track_buf({
      "[[request]]",
      'name = "First"',
      'method = "GET"',
      'url = "https://example.com/1"',
      "",
      "[[request]]",
      'name = "Second"',
      'method = "POST"',
      'url = "https://example.com/2"',
    })

    local orig_buf = vim.api.nvim_get_current_buf()
    vim.api.nvim_win_set_buf(0, buf)
    vim.api.nvim_win_set_cursor(0, { 7, 0 }) -- 1-based line 7 -> 0-based row 6 (Second request)

    local idx, err = treesitter.get_request_index(buf)
    vim.api.nvim_win_set_buf(0, orig_buf)

    assert.is_nil(err)
    assert.equals(1, idx)
  end)
end)
