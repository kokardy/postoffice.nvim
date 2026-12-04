local M = {}

---@class PostofficeConfig
M.config = {}

---@param opts? PostofficeConfig
function M.setup(opts)
  M.config = vim.tbl_deep_extend("force", M.config, opts or {})
end

return M
