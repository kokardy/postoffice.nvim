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

local ux_group = vim.api.nvim_create_augroup("PostofficeEditorUX", { clear = true })

vim.api.nvim_create_autocmd("FileType", {
  group = ux_group,
  pattern = "toml",
  callback = function(ev)
    local name = vim.api.nvim_buf_get_name(ev.buf)
    if vim.startswith(name, "postoffice://") then
      return
    end
    local lines = vim.api.nvim_buf_get_lines(ev.buf, 0, -1, false)
    local has_request = false
    for _, line in ipairs(lines) do
      if line:match("^%s*%[%[request%]%]%s*$") or line:match("^%s*%[%[request%]%]%s*#") then
        has_request = true
        break
      end
    end
    if not has_request then
      return
    end
    vim.bo[ev.buf].omnifunc = "v:lua.require'postoffice.completion'.omnifunc"
    require("postoffice.diagnostics").attach(ev.buf)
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

vim.api.nvim_create_user_command("PostofficeHover", function()
  require("postoffice").hover()
end, {
  desc = "Show variable resolution hover under cursor",
})

vim.api.nvim_create_user_command("PostofficeRequests", function()
  require("postoffice").pick_request()
end, {
  desc = "Pick and jump to a [[request]] in the current buffer",
})

vim.api.nvim_create_user_command("PostofficeDiagnostics", function()
  require("postoffice").refresh_diagnostics()
end, {
  desc = "Refresh postoffice variable diagnostics in current buffer",
})
