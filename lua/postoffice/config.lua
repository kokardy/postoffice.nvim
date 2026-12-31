local M = {}

---@class PostofficeResponseKeymaps
---@field body string
---@field headers string
---@field request string
---@field verbose string
---@field tests string
---@field next_view string
---@field prev_view string
---@field save string
---@field close string

---@class PostofficeDiagnosticsConfig
---@field enabled boolean

---@class PostofficeLspConfig
---@field enabled boolean
---@field hover boolean

---@class PostofficeScriptsConfig
---@field enabled boolean|"ask"

---@class PostofficeResponseBodyConfig
---@field max_inline_bytes integer
---@field max_response_bytes integer
---@field output_dir? string
---@field max_age_days integer
---@field max_files integer
---@field extra_extensions string[]

---@class PostofficeConfig
---@field cli_path? string
---@field split_direction "vsplit"|"split"
---@field timeout_ms number
---@field max_redirects integer
---@field insecure boolean
---@field allow_collection_insecure boolean
---@field allow_external_files boolean
---@field curl_shell "auto"|"posix"|"powershell"
---@field env_search_dirs? string[]
---@field diagnostics PostofficeDiagnosticsConfig
---@field lsp PostofficeLspConfig
---@field scripts PostofficeScriptsConfig
---@field response_body PostofficeResponseBodyConfig
---@field response_keymaps PostofficeResponseKeymaps

---@type PostofficeConfig
M.defaults = {
  cli_path = nil,
  split_direction = "vsplit",
  timeout_ms = 30000,
  max_redirects = 10,
  insecure = false,
  allow_collection_insecure = false,
  allow_external_files = false,
  curl_shell = "auto",
  env_search_dirs = nil,
  diagnostics = {
    enabled = true,
  },
  lsp = {
    enabled = true,
    hover = true,
  },
  scripts = {
    enabled = "ask",
  },
  response_body = {
    max_inline_bytes = 262144,
    max_response_bytes = 52428800,
    output_dir = nil,
    max_age_days = 7,
    max_files = 100,
    extra_extensions = {},
  },
  response_keymaps = {
    body = "1",
    headers = "2",
    request = "3",
    verbose = "4",
    tests = "5",
    next_view = "<Tab>",
    prev_view = "<S-Tab>",
    save = "s",
    close = "q",
  },
}

---@type PostofficeConfig
M.options = vim.deepcopy(M.defaults)

---@param opts? table
function M.setup(opts)
  M.options = vim.tbl_deep_extend("force", vim.deepcopy(M.defaults), opts or {})
end

return M
