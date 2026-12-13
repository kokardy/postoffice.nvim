# postoffice.nvim

Postman-compatible HTTP client plugin for Neovim.

Edit standalone `.toml` files or transparently open and save `*.postman_collection.json` as TOML buffers, then execute the `[[request]]` under your cursor using Treesitter and a Go CLI backend.

## Requirements

- Neovim >= 0.10
- Go >= 1.27.5 (for building the CLI binary)
- Treesitter `toml` parser (`:TSInstall toml` or bundled parser)

## Installation

### [lazy.nvim](https://github.com/folke/lazy.nvim)

```lua
{
  "kokardy/postoffice.nvim",
  build = "cd cli && go build -o ../bin/postoffice ./cmd/postoffice",
  opts = {
    -- See Configuration section for all available options
  },
}
```

### Manual CLI Build & Binary Resolution

If you do not use a plugin manager `build` hook, build the Go CLI manually from the plugin root directory:

```bash
cd cli && go build -o ../bin/postoffice ./cmd/postoffice
```

On Windows, output `../bin/postoffice.exe`.

`postoffice.nvim` resolves the CLI binary in the following order:

1. Explicit path set in `cli_path`
2. `<plugin_root>/bin/postoffice` (`<plugin_root>/bin/postoffice.exe` on Windows)
3. `postoffice` (`postoffice.exe` on Windows) found on `$PATH`

## Configuration

Calling `require("postoffice").setup(opts)` is optional if you are happy with the defaults. Below is the complete default configuration:

```lua
require("postoffice").setup({
  -- Path to the postoffice CLI binary.
  -- When nil, resolves <plugin_root>/bin/postoffice(.exe) or searches $PATH.
  cli_path = nil,

  -- Split direction for the response window: "vsplit" | "split"
  split_direction = "vsplit",

  -- HTTP request timeout in milliseconds.
  timeout_ms = 30000,

  -- Maximum HTTP redirects allowed (0 disables redirects, hard cap 50).
  max_redirects = 10,

  -- Skip TLS certificate verification (useful for local self-signed certs).
  insecure = false,

  -- Allow protocol_profile_behavior.strict_ssl = false in collections/requests to skip TLS verification.
  allow_collection_insecure = false,

  -- Allow body.mode = "file" and formdata files outside the buffer's base_dir.
  allow_external_files = false,

  -- Target shell for :PostofficeCopyCurl: "auto" | "posix" | "powershell".
  -- "auto" uses "posix" on Unix and "powershell" (curl.exe) on Windows. cmd.exe is not supported.
  curl_shell = "auto",

  -- Script execution policy for prerequest / test scripts: "ask" | true | false.
  scripts = {
    enabled = "ask",
  },

  -- Directories to search for *.postman_environment.json files.
  -- When nil, searches the buffer directory, git root, and current working directory.
  env_search_dirs = nil,

  -- Large text / binary response body file offloading settings.
  response_body = {
    max_inline_bytes = 262144,    -- 256 KB (<= 0 disables inline limit; max_response_bytes still applies)
    max_response_bytes = 52428800, -- 50 MB hard streaming cap for total response body
    output_dir = nil,             -- Defaults to stdpath("cache")/postoffice/responses (0700)
    max_age_days = 7,          -- Auto-cleanup max age in default cache dir (<= 0 disables)
    max_files = 100,           -- Auto-cleanup max files in default cache dir (<= 0 disables)
    extra_extensions = {},     -- Additional allowed extensions (e.g. { ".html", ".svg" })
  },

  -- Buffer-local normal-mode keymaps inside the response window.
  -- Set a key to "" or false to disable that mapping.
  response_keymaps = {
    body = "1",
    headers = "2",
    request = "3",
    verbose = "4",
    next_view = "<Tab>",
    prev_view = "<S-Tab>",
    close = "q",
  },
})
```

### Options Reference

| Option | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `cli_path` | `string \| nil` | `nil` | Explicit path to the `postoffice` CLI executable. When `nil`, falls back to `bin/postoffice` (or `bin/postoffice.exe`) and then `$PATH`. |
| `split_direction` | `"vsplit" \| "split"` | `"vsplit"` | Window split direction when opening the response buffer (`botright vsplit` or `botright split`). |
| `timeout_ms` | `number` | `30000` | HTTP request timeout in milliseconds passed to `--timeout`. |
| `max_redirects` | `integer` | `10` | Maximum HTTP redirects allowed (`0` disables redirects, hard cap `50`). Collection `protocol_profile_behavior.max_redirects` exceeding this value is clamped with a warning. On cross-origin redirects, sensitive headers (`Cookie`, `Authorization`, `Proxy-Authorization`, `X-API-Key`, `X-Auth-Token`, `Api-Key`, secret-expanded headers) are stripped and request bodies/non-GET/HEAD methods are suppressed. |
| `insecure` | `boolean` | `false` | When `true`, passes `--insecure` to skip TLS certificate verification for both `:PostofficeRun` and `:PostofficeCopyCurl`. |
| `allow_collection_insecure` | `boolean` | `false` | When `true`, passes `--allow-collection-insecure` so `protocol_profile_behavior.strict_ssl = false` in a collection/folder/request can skip TLS certificate verification (emits a warning on `:PostofficeRun` and includes `-k` in `:PostofficeCopyCurl`). When `false` (default), `strict_ssl = false` is ignored (with a warning on `:PostofficeRun`, and without `-k` in `:PostofficeCopyCurl`). |
| `allow_external_files` | `boolean` | `false` | When `true`, passes `--allow-external-files` so `body.mode = "file"` and `formdata` files can reference paths outside `base_dir` (absolute paths, `..`, or symlinks escaping `base_dir`). When `false` (default), references outside `base_dir` are rejected. |
| `curl_shell` | `"auto" \| "posix" \| "powershell"` | `"auto"` | Target shell quoting style forwarded via `--shell` for `:PostofficeCopyCurl`. `"auto"` selects `"posix"` on Unix (`curl`) and `"powershell"` on Windows (`curl.exe` with single-quote/smart-quote escaping). Assumes PowerShell 7.3+ (`$PSNativeCommandArgumentPassing = 'Standard'` or `'Windows'`); Windows PowerShell 5.1 (`powershell.exe`) / `Legacy` mode cannot safely pass unescaped `"` inside single quotes to native commands. `cmd.exe` is intentionally unsupported because safe quoting cannot be guaranteed. |
| `scripts` | `table` | `{ enabled = "ask" }` | Script execution policy (`enabled = "ask" \| true \| false`). When `"ask"` (default), `:PostofficeRun` prompts via `vim.ui.select` before running `prerequest` / `test` scripts for a buffer/collection; `false` passes `--disable-scripts` unconditionally; `true` always runs scripts. `:PostofficeCopyCurl` skips `prerequest` scripts and OAuth2 network token fetches by default. |
| `env_search_dirs` | `string[] \| nil` | `nil` | List of directories to scan for `*.postman_environment.json`. When `nil`, scans the active buffer's directory, the nearest `.git` project root, and `getcwd()`. |
| `response_body` | `table` | `{ max_inline_bytes = 262144, max_response_bytes = 52428800, output_dir = nil, max_age_days = 7, max_files = 100, extra_extensions = {} }` | Response body streaming and offloading settings. Streams in 32 KB chunks with a hard `max_response_bytes` cap (50 MB default). Text responses larger than `max_inline_bytes` (`<= 0` disables inline limit) and non-empty binary responses are streamed directly to `output_dir` (defaults to `stdpath("cache")/postoffice/responses` with `0700`, symlink/ownership checks, and automatic cleanup after `max_age_days` days or `max_files` files). Extensions are restricted to a safe allowlist plus `extra_extensions`. |
| `response_keymaps` | `table` | See above | Buffer-local normal-mode keymaps bound in the response window (`body`, `headers`, `request`, `verbose`, `next_view`, `prev_view`, `close`). |

### Keymap Configuration Example

`postoffice.nvim` does not define global keymaps automatically so it will not conflict with your existing setup. You can bind the commands globally or only for TOML buffers:

```lua
vim.api.nvim_create_autocmd("FileType", {
  pattern = "toml",
  callback = function(ev)
    local map = function(lhs, rhs, desc)
      vim.keymap.set("n", lhs, rhs, { buffer = ev.buf, desc = desc })
    end
    map("<leader>pr", "<cmd>PostofficeRun<CR>", "Postoffice: Run request under cursor")
    map("<leader>pe", "<cmd>PostofficeEnv<CR>", "Postoffice: Select environment")
    map("<leader>pc", "<cmd>PostofficeCopyCurl<CR>", "Postoffice: Copy curl command")
    map("<leader>pC", "<cmd>PostofficeCopyCurl!<CR>", "Postoffice: Copy masked curl command")
    map("<leader>pv", "<cmd>PostofficeResponse<CR>", "Postoffice: Toggle response window")
  end,
})

vim.keymap.set("n", "<leader>po", "<cmd>PostofficeOpen<CR>", { desc = "Postoffice: Open collection.json as TOML" })
```

## Commands

| Command | Description |
| :--- | :--- |
| `:PostofficeOpen [path]` | Open `collection.json` (or the current `.json` buffer when `[path]` is omitted) transparently as TOML (`postoffice://`) |
| `:PostofficeRun` | Execute the `[[request]]` at the cursor position asynchronously and display the response |
| `:PostofficeEnv` | Open `vim.ui.select` to switch or clear the active `*.postman_environment.json` |
| `:PostofficeCopyCurl` | Copy the request under cursor as a runnable `curl` command to registers (`+` and `"`) |
| `:PostofficeCopyCurl!` | Copy the `curl` command with sensitive values and `type: "secret"` variables masked as `********` |
| `:PostofficeResponse` | Toggle the latest response split window |

## Transparent Editing (`postoffice://`)

Opening a Postman Collection JSON with standard `:e foo.postman_collection.json` keeps it as raw JSON. To edit a collection transparently as TOML, use either:

- `:PostofficeOpen [path]` (omit `[path]` while viewing a `.json` file to reopen the current buffer as `postoffice://`)
- `:e postoffice:///abs/path/to/foo.postman_collection.json`

### How Read and Write Work

1. **Read (`BufReadCmd`)**: `postoffice convert json-to-toml --source <path>` converts the Postman Collection (v2.0.0 or v2.1.0) into an editable TOML buffer with `buftype=acwrite`, `filetype=toml`, `swapfile=false`, and `modified=false`.
2. **Execute (`:PostofficeRun` / `:PostofficeCopyCurl`)**: Always sends the current in-memory buffer text to the CLI, so you can test edits without saving first.
3. **Write (`:w` / `BufWriteCmd`)**: `postoffice convert toml-to-json --source <path>` performs a **non-destructive merge** against the original JSON file on disk and writes the resulting v2.1.0 JSON atomically via a temporary file rename.
   - Preserved fields include `_postman_id`, `event` (`prerequest` / `test` scripts), saved `response` examples, `protocolProfileBehavior`, `proxy`, `certificate`, and unknown extension properties.
   - Commented key-value pairs (`# key = "value"`) inside `[request.headers]`, `[request.query]`, `[collection.variables]`, `[folder.variables]`, and `[request.body.fields]` (`mode = "urlencoded"`) are preserved as `disabled: true` entries. Free-form comments are ignored.
   - If validation or TOML parsing fails during `:w`, the original JSON file on disk is left untouched and `modified` remains `true`.
4. **Reload (`:e!`)**: Re-generates the TOML buffer from the source JSON on disk.

## Quick Example

Standalone `.toml` files work with as little as a single `[[request]]` block:

```toml
[collection]
name = "Httpbin Demo"

[collection.variables]
base_url = "https://httpbin.org"

[[request]]
name = "Create Item"
method = "POST"
url = "{{base_url}}/post"
body_type = "json"
body = '''
{
  "hello": "postoffice",
  "trace_id": "{{$guid}}"
}
'''

[request.headers]
Accept = "application/json"
# X-Debug = "true"
```

Move your cursor anywhere inside a `[[request]]` block (including its sub-tables such as `[request.headers]`, `[request.query]`, `[request.path_variables]`, `[request.auth]`, or `[request.body]`) and run `:PostofficeRun`.

Supported authentication types in `[collection.auth]`, `[folder.auth]`, and `[request.auth]` are `noauth`, `bearer`, `basic`, and `apikey`. Supported body formats are concise `body` / `body_type` (`json`, `text`, `xml`, `html`, `javascript` — when a recognized `body_type` is specified without an explicit `Content-Type` header, its corresponding `Content-Type` is added automatically; omitting `body_type` does not infer or add `Content-Type`) or `[request.body]` with `mode` set to `urlencoded`, `formdata`, `graphql`, `file`, or `raw` (concise and sub-table syntax cannot be mixed in the same `[[request]]`). See [TOML Format & Non-Destructive Merge](./spec/toml-format.md) for the complete schema.

## Environments & Variables

### Discovery & `env_search_dirs`

- Run `:PostofficeEnv` to choose an active `*.postman_environment.json` (or `(環境なし)` to clear). The selection is stored per buffer and also remembered as the default for subsequent buffers within the same `.git` project root (or `base_dir` if outside a Git repository).
- By default (`env_search_dirs = nil`), `postoffice.nvim` searches the buffer's base directory, the `.git` project root (if present), and `getcwd()` for `*.postman_environment.json`.
- Set `env_search_dirs` to restrict or customize search locations:

```lua
require("postoffice").setup({
  env_search_dirs = {
    vim.fn.getcwd() .. "/environments",
    vim.fn.expand("~/.config/postoffice/envs"),
  },
})
```

### Local Overrides (`*.postman_environment.local.json`)

- Any `*.postman_environment.local.json` file is excluded from the `:PostofficeEnv` picker and treated as an automatic local override for the matching `*.postman_environment.json` in the same directory (for example, `dev.postman_environment.local.json` overrides `dev.postman_environment.json`).
- Variables in the `.local.json` file override matching `key` entries from the base environment. Setting `enabled: false` in `.local.json` disables that key even if enabled in the base file, and `type: "secret"` from the base file is preserved unless overridden as secret.
- Add `*.postman_environment.local.json` and `*.postman_globals.local.json` to `.gitignore` so personal tokens and local endpoints stay out of version control while shared template environments remain committed.

### Globals (`*.postman_globals.json`)

- `postoffice.nvim` automatically detects `*.postman_globals.json` in the buffer's base directory and `.git` project root (using the first match in sorted path order) and passes it via `--globals`.

### Variable Scope Precedence

Template variables (`{{name}}`) are resolved from lowest to highest priority:

1. **Global** (`*.postman_globals.json`)
2. **Collection** (`[collection.variables]`)
3. **Folder** (`[[folder]]` `[folder.variables]`, outer folder to inner folder)
4. **Environment** (`*.postman_environment.json` merged with `*.postman_environment.local.json`)

Separately from `{{name}}` template resolution, **Path Variables** (`[request.path_variables]`) substitute `:param` segments in the URL path (and values inside `path_variables` expand `{{name}}` using the scopes above, without overriding `{{name}}` variables of the same name).

Built-in dynamic variables evaluated per execution:

- `{{$guid}}`, `{{$randomUUID}}`, `{{$timestamp}}`, `{{$isoTimestamp}}`, `{{$randomInt}}`, `{{$randomEmail}}`

Disabled entries (`enabled: false`) are skipped during resolution, so disabling a key in a higher scope (such as Environment) falls back to any enabled definition in a lower scope (such as Collection or Folder) without warning. Only variables with no effective definition across any scope remain as literal `{{name}}` and surface warnings during `:PostofficeRun`. Nested variable expansion supports up to 10 levels with cycle detection.

### Secret Protection (`type: "secret"`)

Variables marked with `"type": "secret"` in Environment or Globals JSON, as well as authentication credentials (`bearer`, `basic`, `apikey`, and `oauth2` tokens), are tracked as sensitive values:

- **Response Window & Error Output**: Secret values (including URL/path-encoded forms and derived auth header values such as `Basic ...`, `Bearer ...`, `Digest ...`, or `AWS4-HMAC-SHA256 ...`) are masked as `********` across `Request`, `Verbose`, and CLI error messages.
- **`:PostofficeCopyCurl`**: Generates a directly runnable `curl` command with expanded values and copies it to registers `+` and `"`.
- **`:PostofficeCopyCurl!`**: Passes `--mask-secrets` to mask literal, URL/form-encoded, and authentication credential secrets as `********` before copying to registers `+` and `"`.
- **`:PostofficeSaveResponse`**: Automatically masks sensitive request/response headers (`Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`, `API-Key`, `X-Auth-Token`, `X-Access-Token`) as `********` and warns before writing to `collection.json` (remember to review response bodies manually before committing saved responses).

## Response Window

Execution results open in a single reusable read-only split buffer (`postoffice://response`) without creating duplicate splits on subsequent runs. Focus returns to your editing window after running a request.

The `winbar` displays the HTTP status code/text (color-coded by status class), response duration (`ms`), payload size (`B` / `KB` / `MB`), and the 4 view tabs:

- `Body`: Formatted response body with `filetype` inferred from `Content-Type` (`json`, `xml`, `html`, `yaml`, `javascript`, or `text`). Binary responses and text responses exceeding `response_body.max_inline_bytes` are saved raw to disk and display the file path (openable with `gf`).
- `Headers`: HTTP protocol, status line, and response headers (`filetype=http`).
- `Request`: Resolved HTTP method, URL, headers, and body with secrets masked (`filetype=http`).
- `Verbose`: `curl -v`-style trace log (`* ` connection/TLS/timing info, `> ` sent request, `< ` received response headers followed by the formatted response body without prefix or the saved file notice) with secrets masked (`filetype=postoffice_verbose`).

### Response Window Keymaps

| Action | Default Key | `response_keymaps` Field |
| :--- | :--- | :--- |
| Switch to `Body` view | `1` | `body` |
| Switch to `Headers` view | `2` | `headers` |
| Switch to `Request` view | `3` | `request` |
| Switch to `Verbose` view | `4` | `verbose` |
| Cycle to next view | `<Tab>` | `next_view` |
| Cycle to previous view | `<S-Tab>` | `prev_view` |
| Close response window | `q` | `close` |

Customize or disable any response window keymap via `setup`:

```lua
require("postoffice").setup({
  response_keymaps = {
    body = "gb",
    headers = "gh",
    request = "gr",
    verbose = "gv",
    next_view = "]v",
    prev_view = "[v",
    close = "<Esc>",
  },
})
```

### Highlight Groups

All highlight groups are defined with `default = true` and can be overridden by your colorscheme:

`PostofficeStatusOk`, `PostofficeStatusRedirect`, `PostofficeStatusWarn`, `PostofficeStatusErr`, `PostofficeTabActive`, `PostofficeVerboseMeta`, `PostofficeVerboseReq`, `PostofficeVerboseResp`

## Specifications

- [TOML Format & Non-Destructive Merge](./spec/toml-format.md)
- [Architecture & CLI Contract](./spec/architecture.md)
- [Postman Collection JSON](./spec/collection-json.md)
- [Postman Environment JSON](./spec/environment-json.md)
