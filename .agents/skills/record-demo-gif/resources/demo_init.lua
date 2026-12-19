local repo_root = vim.env.POSTOFFICE_REPO_ROOT
if not repo_root or repo_root == "" then
  repo_root = vim.fn.getcwd()
end

local demo_dir = vim.env.POSTOFFICE_DEMO_DIR
if not demo_dir or demo_dir == "" then
  demo_dir = vim.fn.getcwd()
end

vim.opt.rtp:prepend(repo_root)

local tokyonight_dir = vim.fn.expand("~/.local/share/nvim/lazy/tokyonight.nvim")
if vim.fn.isdirectory(tokyonight_dir) == 1 then
  vim.opt.rtp:prepend(tokyonight_dir)
end

vim.opt.termguicolors = true
vim.opt.number = true
vim.opt.signcolumn = "yes"
vim.opt.laststatus = 2
vim.opt.cmdheight = 1
vim.opt.wrap = false
vim.opt.swapfile = false
vim.opt.showmode = true
vim.opt.hlsearch = false

local ok = pcall(vim.cmd.colorscheme, "tokyonight-night")
if not ok then
  pcall(vim.cmd.colorscheme, "habamax")
end

vim.cmd.source(repo_root .. "/plugin/postoffice.lua")

require("postoffice").setup({
  cli_path = repo_root .. "/bin/postoffice",
  split_direction = "vsplit",
  scripts = {
    enabled = true,
  },
  env_search_dirs = { demo_dir },
})

vim.api.nvim_create_autocmd("FileType", {
  pattern = { "toml", "json" },
  callback = function(ev)
    pcall(vim.treesitter.start, ev.buf)
  end,
})
