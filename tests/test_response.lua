local h = require("tests.helpers")
local assert = h.assert
local response = require("postoffice.response")

---@return table
local function sample_response_data()
  return {
    status_code = 200,
    status_text = "200 OK",
    proto = "HTTP/1.1",
    duration_ms = 123,
    size_bytes = 2048,
    is_binary = false,
    content_type = "application/json; charset=utf-8",
    body = '{\n  "ok": true\n}',
    headers = {
      { key = "Content-Type", value = "application/json; charset=utf-8" },
      { key = "X-Trace-Id", value = "abc-123" },
    },
    request = {
      method = "POST",
      url = "https://example.com/items",
      headers = {
        { key = "Accept", value = "application/json" },
      },
      body = '{"name":"item"}',
    },
    verbose = "* Connected to example.com\n> POST /items HTTP/1.1\n< HTTP/1.1 200 OK",
  }
end

---@return integer|nil
local function get_response_win()
  if not response._bufnr or not vim.api.nvim_buf_is_valid(response._bufnr) then
    return nil
  end
  local wins = vim.fn.win_findbuf(response._bufnr)
  return wins[1]
end

return h.suite("response", function(ctx)
  ctx.before_each(function()
    h.reset_postoffice_state()
  end)

  ctx.after_each(function()
    h.reset_postoffice_state()
  end)

  ctx.it("shows JSON body, sets json filetype, keeps caller focus, and formats winbar", function()
    local caller_win = vim.api.nvim_get_current_win()
    local data = sample_response_data()

    response.show(data)

    assert.equals(caller_win, vim.api.nvim_get_current_win())
    assert.equals("body", response.get_current_view())

    local bufnr = response._bufnr
    assert.is_not_nil(bufnr)
    assert.is_false(vim.bo[bufnr].modifiable)
    assert.equals("json", vim.bo[bufnr].filetype)
    assert.equals({ "{", '  "ok": true', "}" }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))

    local win = get_response_win()
    assert.is_not_nil(win)
    local winbar = vim.wo[win].winbar
    assert.contains("%#PostofficeStatusOk#200 OK%*", winbar)
    assert.contains("123 ms", winbar)
    assert.contains("2.0 KB", winbar)
    assert.contains("%#PostofficeTabActive#[Body]%*  Headers  Request  Verbose", winbar)
  end)

  ctx.it("switches across body, headers, request, and verbose via set_view and cycle_view", function()
    response.show(sample_response_data())
    local bufnr = response._bufnr
    local win = get_response_win()
    assert.is_not_nil(win)

    -- cycle forward: body -> headers -> request -> verbose -> body
    response.cycle_view(1)
    assert.equals("headers", response.get_current_view())
    assert.equals("http", vim.bo[bufnr].filetype)
    assert.equals({
      "HTTP/1.1 200 OK",
      "",
      "Content-Type: application/json; charset=utf-8",
      "X-Trace-Id: abc-123",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))
    assert.contains("Body  %#PostofficeTabActive#[Headers]%*  Request  Verbose", vim.wo[win].winbar)

    response.cycle_view(1)
    assert.equals("request", response.get_current_view())
    assert.equals("http", vim.bo[bufnr].filetype)
    assert.equals({
      "POST https://example.com/items",
      "",
      "Accept: application/json",
      "",
      '{"name":"item"}',
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))
    assert.contains("Body  Headers  %#PostofficeTabActive#[Request]%*  Verbose", vim.wo[win].winbar)

    response.cycle_view(1)
    assert.equals("verbose", response.get_current_view())
    assert.equals("postoffice_verbose", vim.bo[bufnr].filetype)
    assert.equals({
      "* Connected to example.com",
      "> POST /items HTTP/1.1",
      "< HTTP/1.1 200 OK",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))
    assert.contains("Body  Headers  Request  %#PostofficeTabActive#[Verbose]%*", vim.wo[win].winbar)

    local ns_id = vim.api.nvim_get_namespaces().postoffice_response
    assert.is_not_nil(ns_id)
    local extmarks = vim.api.nvim_buf_get_extmarks(bufnr, ns_id, 0, -1, { details = true })
    assert.equals(3, #extmarks)
    assert.equals("PostofficeVerboseMeta", extmarks[1][4].hl_group)
    assert.equals("PostofficeVerboseReq", extmarks[2][4].hl_group)
    assert.equals("PostofficeVerboseResp", extmarks[3][4].hl_group)

    -- wrap forward to body
    response.cycle_view(1)
    assert.equals("body", response.get_current_view())

    -- cycle backward: body -> verbose -> request
    response.cycle_view(-1)
    assert.equals("verbose", response.get_current_view())
    response.cycle_view(-1)
    assert.equals("request", response.get_current_view())

    -- set_view direct and invalid view ignored
    response.set_view("headers")
    assert.equals("headers", response.get_current_view())
    response.set_view("unknown_view")
    assert.equals("headers", response.get_current_view())
  end)

  ctx.it("renders binary responses, status highlight levels, and escaped winbar text", function()
    response.show({
      status_code = 500,
      status_text = "500 100% Error",
      duration_ms = 42,
      size_bytes = 512,
      is_binary = true,
      content_type = "image/png",
      body = "",
    })

    local bufnr = response._bufnr
    local win = get_response_win()
    assert.equals("text", vim.bo[bufnr].filetype)
    assert.equals({
      "[Binary response: image/png (512 bytes)]",
      "Binary response omitted from text preview.",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))

    local winbar = vim.wo[win].winbar
    assert.contains("%#PostofficeStatusErr#500 100%% Error%*", winbar)
    assert.contains("42 ms", winbar)
    assert.contains("512 B", winbar)

    -- 4xx warning highlight & MB formatting
    response.show({
      status_code = 404,
      status_text = "404 Not Found",
      duration_ms = 10,
      size_bytes = 2 * 1024 * 1024,
      is_binary = false,
      content_type = "text/plain",
      body = "",
    })
    win = get_response_win()
    winbar = vim.wo[win].winbar
    assert.contains("%#PostofficeStatusWarn#404 Not Found%*", winbar)
    assert.contains("2.00 MB", winbar)
    assert.equals({ "(empty body)" }, vim.api.nvim_buf_get_lines(response._bufnr, 0, -1, false))
  end)

  ctx.it("supports toggle, close, and loading state", function()
    local notifications = {}
    vim.notify = function(msg, level)
      table.insert(notifications, { msg = msg, level = level })
    end

    -- toggle before any response does not open window
    response.toggle()
    assert.is_nil(get_response_win())
    assert.is_true(#notifications > 0)
    assert.contains("No response history available yet", notifications[#notifications].msg)

    -- show_loading renders loading indicator
    response.show_loading()
    local win = get_response_win()
    assert.is_not_nil(win)
    assert.equals({ "Running..." }, vim.api.nvim_buf_get_lines(response._bufnr, 0, -1, false))
    assert.contains("Postoffice: Running...", vim.wo[win].winbar)

    -- show, close, toggle reopen, toggle close
    response.show(sample_response_data())
    assert.is_not_nil(get_response_win())

    response.close()
    assert.is_nil(get_response_win())

    response.toggle()
    assert.is_not_nil(get_response_win())

    response.toggle()
    assert.is_nil(get_response_win())
  end)

  ctx.it("renders tests tab, highlights, console logs, script errors, and empty fallback", function()
    local data = sample_response_data()
    data.tests = {
      { name = "status is 200", passed = true },
      { name = "body has id", passed = false, error = "expected undefined to equal 1" },
    }
    data.console_logs = {
      { level = "log", message = "debug msg" },
      { level = "warn", message = "slow response" },
    }
    data.script_errors = {
      "ReferenceError: foo is not defined",
    }

    response.show(data)
    local bufnr = response._bufnr
    local win = get_response_win()
    assert.is_not_nil(win)
    assert.contains("%#PostofficeTabActive#[Body]%*  Headers  Request  Verbose  Tests (1/2)", vim.wo[win].winbar)

    -- cycle backward from body wraps to tests when script output exists
    response.cycle_view(-1)
    assert.equals("tests", response.get_current_view())
    assert.equals("postoffice_tests", vim.bo[bufnr].filetype)
    assert.contains("Body  Headers  Request  Verbose  %#PostofficeTabActive#[Tests (1/2)]%*", vim.wo[win].winbar)

    assert.equals({
      "[PASS] status is 200",
      "[FAIL] body has id",
      "  expected undefined to equal 1",
      "",
      "--- Console Logs ---",
      "[log] debug msg",
      "[warn] slow response",
      "",
      "--- Script Errors ---",
      "ReferenceError: foo is not defined",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))

    local ns_id = vim.api.nvim_get_namespaces().postoffice_response
    local extmarks = vim.api.nvim_buf_get_extmarks(bufnr, ns_id, 0, -1, { details = true })
    assert.is_true(#extmarks >= 7)
    assert.equals("PostofficeStatusOk", extmarks[1][4].hl_group)
    assert.equals("PostofficeStatusErr", extmarks[2][4].hl_group)
    assert.equals("PostofficeStatusErr", extmarks[3][4].hl_group)

    -- direct set_view("tests") when response has no script output shows empty message and keeps 4 winbar tabs
    response.show(sample_response_data())
    assert.is_nil(vim.wo[get_response_win()].winbar:find("Tests", 1, true))
    response.set_view("tests")
    assert.equals("tests", response.get_current_view())
    assert.equals({ "(no test results)" }, vim.api.nvim_buf_get_lines(response._bufnr, 0, -1, false))
    assert.is_nil(vim.wo[get_response_win()].winbar:find("Tests", 1, true))
  end)

  ctx.it("skips verbose highlights inside verbose_body_range", function()
    local data = sample_response_data()
    data.verbose = table.concat({
      "* Connected to example.com",
      "> POST /items HTTP/1.1",
      "< HTTP/1.1 200 OK",
      "<",
      "{",
      '  "meta": "* inside body",',
      "> quoted line inside body",
      "< tag inside body",
      "}",
      "* Timings: dns=1ms tcp=2ms tls=0ms ttfb=5ms total=8ms",
    }, "\n")
    data.verbose_body_range = { start_line = 5, end_line = 9 }

    response.show(data)
    response.set_view("verbose")

    local bufnr = response._bufnr
    local ns_id = vim.api.nvim_get_namespaces().postoffice_response
    local extmarks = vim.api.nvim_buf_get_extmarks(bufnr, ns_id, 0, -1, { details = true })
    assert.equals(5, #extmarks)

    local rows = {}
    for _, em in ipairs(extmarks) do
      rows[em[2] + 1] = em[4].hl_group
    end
    assert.equals("PostofficeVerboseMeta", rows[1])
    assert.equals("PostofficeVerboseReq", rows[2])
    assert.equals("PostofficeVerboseResp", rows[3])
    assert.equals("PostofficeVerboseResp", rows[4])
    assert.is_nil(rows[5])
    assert.is_nil(rows[6])
    assert.is_nil(rows[7])
    assert.is_nil(rows[8])
    assert.is_nil(rows[9])
    assert.equals("PostofficeVerboseMeta", rows[10])
  end)

  ctx.it("renders saved file path notice for offloaded text and binary responses", function()
    response.show({
      status_code = 200,
      status_text = "200 OK",
      duration_ms = 25,
      size_bytes = 524288,
      is_binary = false,
      content_type = "application/json",
      body = "",
      body_file = "/tmp/postoffice/20261206-190512_GET_list-users.json",
    })

    local bufnr = response._bufnr
    assert.equals("text", vim.bo[bufnr].filetype)
    assert.equals({
      "[Large response: application/json (512.0 KB)]",
      "Response exceeded inline display limit and was written to file.",
      "File path (press gf on the path to open):",
      "/tmp/postoffice/20261206-190512_GET_list-users.json",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))

    response.show({
      status_code = 200,
      status_text = "200 OK",
      duration_ms = 12,
      size_bytes = 1024,
      is_binary = true,
      content_type = "image/png",
      body = "",
      body_file = "/tmp/postoffice/20261206-190512_GET_avatar.png",
    })

    bufnr = response._bufnr
    assert.equals("text", vim.bo[bufnr].filetype)
    assert.equals({
      "[Binary response: image/png (1.0 KB)]",
      "Binary response written to file.",
      "File path (press gf on the path to open):",
      "/tmp/postoffice/20261206-190512_GET_avatar.png",
    }, vim.api.nvim_buf_get_lines(bufnr, 0, -1, false))
  end)
end)
