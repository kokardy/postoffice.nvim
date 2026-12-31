local source = debug.getinfo(1, "S").source
if source:sub(1, 1) == "@" then
  source = source:sub(2)
end
local root = vim.fn.fnamemodify(source, ":p:h:h")

vim.opt.rtp:prepend(root)
package.path = table.concat({
  root .. "/?.lua",
  root .. "/?/init.lua",
  root .. "/lua/?.lua",
  root .. "/lua/?/init.lua",
  package.path,
}, ";")

vim.cmd.source(vim.fn.fnameescape(root .. "/plugin/postoffice.lua"))

local h = require("tests.helpers")

local suites = {
  require("tests.test_config_cli"),
  require("tests.test_treesitter"),
  require("tests.test_buffer"),
  require("tests.test_export"),
  require("tests.test_env"),
  require("tests.test_response"),
  require("tests.test_saved_responses"),
  require("tests.test_editor_ux"),
  require("tests.test_lsp"),
  require("tests.test_health"),
  require("tests.test_mbt"),
}

local ok, res = xpcall(function()
  return h.run_suites(suites)
end, debug.traceback)

if not ok then
  io.stderr:write("Test runner crashed:\n" .. tostring(res) .. "\n")
  io.stderr:flush()
  vim.cmd("cq!")
elseif res.failed > 0 then
  vim.cmd("cq!")
else
  vim.cmd("qa!")
end
