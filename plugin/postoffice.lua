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

---@param bufnr integer
local function attach_editor_ux(bufnr)
  vim.bo[bufnr].omnifunc = "v:lua.require'postoffice.completion'.omnifunc"
  require("postoffice.diagnostics").attach(bufnr)
end

vim.api.nvim_create_autocmd("FileType", {
  group = ux_group,
  pattern = "toml",
  callback = function(ev)
    local name = vim.api.nvim_buf_get_name(ev.buf)
    if vim.startswith(name, "postoffice://") then
      return
    end

    local vars = require("postoffice.vars")
    local lsp_watch_group_name = "PostofficeLspWatch_" .. ev.buf
    if vars.has_postoffice_sections(ev.buf) then
      pcall(vim.api.nvim_del_augroup_by_name, lsp_watch_group_name)
      require("postoffice.lsp").attach(ev.buf)
    else
      local lsp_watch_group = vim.api.nvim_create_augroup(lsp_watch_group_name, { clear = true })
      vim.api.nvim_create_autocmd({ "TextChanged", "InsertLeave", "BufWritePost" }, {
        group = lsp_watch_group,
        buffer = ev.buf,
        callback = function()
          if not vim.api.nvim_buf_is_valid(ev.buf) or vim.bo[ev.buf].filetype ~= "toml" then
            pcall(vim.api.nvim_del_augroup_by_id, lsp_watch_group)
            return true
          end
          if vars.has_postoffice_sections(ev.buf) then
            pcall(vim.api.nvim_del_augroup_by_id, lsp_watch_group)
            require("postoffice.lsp").attach(ev.buf)
            return true
          end
        end,
      })
    end

    local watch_group_name = "PostofficeRequestWatch_" .. ev.buf
    if vars.has_request_table(ev.buf) then
      pcall(vim.api.nvim_del_augroup_by_name, watch_group_name)
      attach_editor_ux(ev.buf)
      return
    end

    local watch_group = vim.api.nvim_create_augroup(watch_group_name, { clear = true })
    vim.api.nvim_create_autocmd({ "TextChanged", "InsertLeave", "BufWritePost" }, {
      group = watch_group,
      buffer = ev.buf,
      callback = function()
        if not vim.api.nvim_buf_is_valid(ev.buf) or vim.bo[ev.buf].filetype ~= "toml" then
          pcall(vim.api.nvim_del_augroup_by_id, watch_group)
          return true
        end
        if vars.has_request_table(ev.buf) then
          pcall(vim.api.nvim_del_augroup_by_id, watch_group)
          attach_editor_ux(ev.buf)
          return true
        end
      end,
    })
  end,
})

vim.api.nvim_create_user_command("PostofficeOpen", function(opts)
  require("postoffice").open(opts.args ~= "" and opts.args or nil)
end, {
  nargs = "?",
  complete = "file",
  desc = "Open Postman collection.json transparently as TOML",
})

vim.api.nvim_create_user_command("PostofficeExport", function(opts)
  require("postoffice").export(opts.args ~= "" and opts.args or nil, { bang = opts.bang })
end, {
  nargs = "?",
  bang = true,
  complete = "file",
  desc = "Export current TOML buffer to Postman Collection JSON (! overwrites existing file)",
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
