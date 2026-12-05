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

  ctx.it("identifies 0-based request_index across multiple [[request]] blocks and [request.*] subtables", function()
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
