if vim.g.loaded_postoffice then
  return
end
vim.g.loaded_postoffice = true

local group = vim.api.nvim_create_augroup("PostofficeVirtualBuffer", { clear = true })

vim.api.nvim_create_autocmd("BufReadCmd", {
  group = group,
  pattern = "postoffice://*",
  callback = function(ev)
    require("postoffice.buffer").on_buf_read(ev.buf, ev.match)
  end,
})

vim.api.nvim_create_autocmd("BufWriteCmd", {
  group = group,
  pattern = "postoffice://*",
  callback = function(ev)
    require("postoffice.buffer").on_buf_write(ev.buf, ev.match)
  end,
})

vim.api.nvim_create_user_command("PostofficeOpen", function(opts)
  require("postoffice").open(opts.args ~= "" and opts.args or nil)
end, {
  nargs = "?",
  complete = "file",
  desc = "Open Postman collection.json transparently as TOML",
})

vim.api.nvim_create_user_command("PostofficeRun", function()
  require("postoffice").run()
end, {
  desc = "Execute HTTP request under cursor",
})

vim.api.nvim_create_user_command("PostofficeEnv", function()
  require("postoffice").select_env()
end, {
  desc = "Select active Postman environment",
})

vim.api.nvim_create_user_command("PostofficeCopyCurl", function(opts)
  require("postoffice").copy_curl({ bang = opts.bang })
end, {
  bang = true,
  desc = "Copy request under cursor as curl command (! masks secrets)",
})

vim.api.nvim_create_user_command("PostofficeResponse", function()
  require("postoffice").toggle_response()
end, {
  desc = "Toggle latest response window",
})

vim.api.nvim_create_user_command("PostofficeSavedResponses", function()
  require("postoffice").saved_responses()
end, {
  desc = "Browse saved responses for request under cursor",
})

vim.api.nvim_create_user_command("PostofficeSaveResponse", function(opts)
  require("postoffice").save_response(opts.args ~= "" and opts.args or nil)
end, {
  nargs = "?",
  desc = "Save latest response to collection.json",
})
