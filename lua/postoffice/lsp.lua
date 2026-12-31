local config = require("postoffice.config")
local hover = require("postoffice.hover")
local vars = require("postoffice.vars")

local M = {}

M.CLIENT_NAME = "postoffice"

local URI_PREFIX = "postoffice://"
local RESPONSE_URI = "postoffice://response"

---@return boolean
function M.is_enabled()
  local lsp_opts = config.options.lsp
  return type(lsp_opts) == "table" and lsp_opts.enabled == true and lsp_opts.hover == true
end

---@param bufnr integer
---@return boolean
function M.is_eligible_buffer(bufnr)
  if type(bufnr) ~= "number" or not vim.api.nvim_buf_is_valid(bufnr) then
    return false
  end
  if vim.bo[bufnr].filetype ~= "toml" then
    return false
  end
  local name = vim.api.nvim_buf_get_name(bufnr)
  if name == RESPONSE_URI then
    return false
  end
  if vim.startswith(name, URI_PREFIX) then
    return true
  end
  return vars.has_postoffice_sections(bufnr)
end

---@param line string
---@param char_col integer 0-based column in `encoding`
---@param encoding "utf-8"|"utf-16"
---@return integer byte_col 0-based byte offset clamped to [0, #line]
local function utf_col_to_byte(line, char_col, encoding)
  local col = math.max(0, math.floor(tonumber(char_col) or 0))
  local len = #line
  if encoding ~= "utf-16" then
    return math.min(col, len)
  end

  local ok, byte_idx
  if vim.fn.has("nvim-0.11") == 1 then
    ok, byte_idx = pcall(vim.str_byteindex, line, "utf-16", col, false)
    if ok and type(byte_idx) == "number" then
      return math.max(0, math.min(byte_idx, len))
    end
    return len
  end

  local ok_len, _, utf16_len = pcall(vim.str_utfindex, line, len)
  if ok_len and type(utf16_len) == "number" and col >= utf16_len then
    return len
  end
  ok, byte_idx = pcall(vim.str_byteindex, line, col, true)
  if ok and type(byte_idx) == "number" then
    return math.max(0, math.min(byte_idx, len))
  end
  return len
end

---@param line string
---@param byte_col integer 0-based byte offset
---@param encoding "utf-8"|"utf-16"
---@return integer char_col 0-based column in `encoding`
local function byte_to_utf_col(line, byte_col, encoding)
  local bcol = math.max(0, math.min(math.floor(tonumber(byte_col) or 0), #line))
  if encoding ~= "utf-16" then
    return bcol
  end

  if vim.fn.has("nvim-0.11") == 1 then
    local ok, utf_idx = pcall(vim.str_utfindex, line, "utf-16", bcol, false)
    if ok and type(utf_idx) == "number" then
      return math.max(0, utf_idx)
    end
  else
    local ok, _, utf16_idx = pcall(vim.str_utfindex, line, bcol)
    if ok and type(utf16_idx) == "number" then
      return math.max(0, utf16_idx)
    end
  end
  return bcol
end

M._utf_col_to_byte = utf_col_to_byte
M._byte_to_utf_col = byte_to_utf_col

---@param path string
---@return string
local function normalize_path_for_compare(path)
  local norm = vim.fn.fnamemodify(path, ":p")
  if vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1 then
    norm = norm:gsub("\\", "/"):lower()
  end
  return norm
end

---@param uri string|nil
---@return integer|nil
local function resolve_bufnr_from_uri(uri)
  if type(uri) ~= "string" then
    return nil
  end

  if uri == "" or uri == "file://" then
    local cur = vim.api.nvim_get_current_buf()
    if vim.api.nvim_buf_is_valid(cur) and vim.api.nvim_buf_get_name(cur) == "" then
      return cur
    end
    return nil
  end

  if uri == RESPONSE_URI then
    return nil
  end

  if vim.startswith(uri, URI_PREFIX) then
    local target_path = normalize_path_for_compare(require("postoffice.buffer").uri_to_path(uri))
    for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
      if vim.api.nvim_buf_is_valid(bufnr) and vim.api.nvim_buf_is_loaded(bufnr) then
        local name = vim.api.nvim_buf_get_name(bufnr)
        if name == uri then
          return bufnr
        end
        if vim.startswith(name, URI_PREFIX) and name ~= RESPONSE_URI then
          if normalize_path_for_compare(require("postoffice.buffer").uri_to_path(name)) == target_path then
            return bufnr
          end
        end
      end
    end
    return nil
  end

  if vim.startswith(uri, "file://") then
    local ok, fname = pcall(vim.uri_to_fname, uri)
    if not ok or type(fname) ~= "string" or fname == "" then
      return nil
    end
    local target_path = normalize_path_for_compare(fname)
    for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
      if vim.api.nvim_buf_is_valid(bufnr) and vim.api.nvim_buf_is_loaded(bufnr) then
        local name = vim.api.nvim_buf_get_name(bufnr)
        if name ~= "" and not vim.startswith(name, URI_PREFIX) then
          if normalize_path_for_compare(name) == target_path then
            return bufnr
          end
        end
      end
    end
    return nil
  end

  return nil
end

---@param params table|nil
---@return "utf-8"|"utf-16"
local function negotiate_position_encoding(params)
  local encodings = params
    and params.capabilities
    and params.capabilities.general
    and params.capabilities.general.positionEncodings
  if type(encodings) == "table" then
    for _, enc in ipairs(encodings) do
      if enc == "utf-8" then
        return "utf-8"
      end
    end
  end
  return "utf-16"
end

---@param params table|nil
---@param encoding "utf-8"|"utf-16"
---@return table|nil
function M._handle_hover(params, encoding)
  if not M.is_enabled() then
    return nil
  end
  if type(params) ~= "table" or type(params.textDocument) ~= "table" or type(params.position) ~= "table" then
    return nil
  end

  local bufnr = resolve_bufnr_from_uri(params.textDocument.uri)
  if not bufnr or not M.is_eligible_buffer(bufnr) then
    return nil
  end

  local row = tonumber(params.position.line)
  local char_col = tonumber(params.position.character)
  if
    not row
    or not char_col
    or row ~= row
    or char_col ~= char_col
    or row == math.huge
    or char_col == math.huge
    or row < 0
    or char_col < 0
  then
    return nil
  end
  row = math.floor(row)
  char_col = math.floor(char_col)

  local lines = vim.api.nvim_buf_get_lines(bufnr, row, row + 1, false)
  local line = lines[1]
  if not line then
    return nil
  end

  local byte_col = utf_col_to_byte(line, char_col, encoding)
  local found = vars.get_var_under_cursor(bufnr, row, byte_col)
  if not found then
    return nil
  end

  local info = vars.resolve_var(bufnr, found.name, row)
  local md_lines = hover.format_hover(info)

  return {
    contents = {
      kind = "markdown",
      value = table.concat(md_lines, "\n"),
    },
    range = {
      start = {
        line = row,
        character = byte_to_utf_col(line, found.start_col, encoding),
      },
      ["end"] = {
        line = row,
        character = byte_to_utf_col(line, found.end_col, encoding),
      },
    },
  }
end

---@param dispatchers table
---@return table
local function create_server_cmd(dispatchers)
  local closing = false
  local position_encoding = "utf-16"
  local req_id = 0
  local srv = {}

  function srv.request(method, params, callback)
    req_id = req_id + 1
    local cur_id = req_id

    if method == "initialize" then
      position_encoding = negotiate_position_encoding(params)
      callback(nil, {
        capabilities = {
          positionEncoding = position_encoding,
          textDocumentSync = 0,
          hoverProvider = true,
        },
        serverInfo = {
          name = M.CLIENT_NAME,
        },
      })
    elseif method == "textDocument/hover" then
      local ok, result = pcall(M._handle_hover, params, position_encoding)
      if ok then
        callback(nil, result)
      else
        callback({ code = -32603, message = tostring(result) }, nil)
      end
    elseif method == "shutdown" then
      callback(nil, nil)
    else
      callback({ code = -32601, message = "Method not found: " .. tostring(method) }, nil)
    end

    return true, cur_id
  end

  local function close_once()
    if not closing then
      closing = true
      if dispatchers and dispatchers.on_exit then
        dispatchers.on_exit(0, 0)
      end
    end
  end

  function srv.notify(method)
    if method == "exit" then
      close_once()
    end
  end

  function srv.is_closing()
    return closing
  end

  function srv.terminate()
    close_once()
  end

  return srv
end

M._create_server_cmd = create_server_cmd

---@param bufnr integer
---@return integer|nil client_id
function M.attach(bufnr)
  if not M.is_enabled() then
    return nil
  end
  if not M.is_eligible_buffer(bufnr) then
    return nil
  end

  local existing = vim.lsp.get_clients({ bufnr = bufnr, name = M.CLIENT_NAME })
  if existing and #existing > 0 then
    return existing[1].id
  end

  return vim.lsp.start({
    name = M.CLIENT_NAME,
    cmd = create_server_cmd,
  }, {
    bufnr = bufnr,
    reuse_client = function(client, cfg)
      return client.name == cfg.name
    end,
  })
end

---起動中の postoffice インプロセス LSP クライアントをすべて終了する。
function M.stop()
  local clients = vim.lsp.get_clients({ name = M.CLIENT_NAME })
  for _, client in ipairs(clients) do
    if type(client.stop) == "function" then
      pcall(client.stop, client, true)
    else
      pcall(vim.lsp.stop_client, client.id, true)
    end
  end
end

---設定に応じてインプロセス LSP クライアントを停止または対象バッファへ再アタッチする。
function M.refresh_attachments()
  if not M.is_enabled() then
    M.stop()
    return
  end

  for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
    if vim.api.nvim_buf_is_valid(bufnr) and vim.api.nvim_buf_is_loaded(bufnr) then
      if M.is_eligible_buffer(bufnr) then
        M.attach(bufnr)
      end
    end
  end
end

return M
