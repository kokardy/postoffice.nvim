# postoffice.nvim

[![CI](https://github.com/kokardy/postoffice.nvim/actions/workflows/ci.yml/badge.svg)](https://github.com/kokardy/postoffice.nvim/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/kokardy/postoffice.nvim)](https://github.com/kokardy/postoffice.nvim/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)

Postman-compatible HTTP client plugin for Neovim.

Edit standalone `.toml` files or transparently open and save `*.postman_collection.json` as TOML buffers, then execute the `[[request]]` under your cursor using Treesitter and a Go CLI backend.

![postoffice.nvim demo](./assets/demo.gif)

## Requirements

- Neovim >= 0.10
- Treesitter `toml` parser (`:TSInstall toml` or bundled parser)
- Prebuilt installer tools (downloaded automatically from GitHub Releases):
  - Unix (Linux / macOS): `curl`, `tar`, and `sha256sum` or `shasum`
  - Windows: PowerShell
- Go >= 1.27.5 (only required when building from source or on unsupported platforms)

## Installation

### [lazy.nvim](https://github.com/folke/lazy.nvim)

Linux / macOS:

```lua
{
  "kokardy/postoffice.nvim",
  build = "./scripts/install.sh",
  opts = {
    -- See Configuration section for all available options
  },
}
```

On Windows (PowerShell):

```lua
{
  "kokardy/postoffice.nvim",
  build = "powershell -NoProfile -ExecutionPolicy Bypass -File scripts/install.ps1",
  opts = {},
}
```

`scripts/install.sh` and `scripts/install.ps1` download the matching prebuilt binary from GitHub Releases, verify its SHA256 checksum against `checksums.txt`, and place it in `bin/postoffice` (`bin/postoffice.exe` on Windows). If downloading fails or your platform is unsupported, they automatically fall back to building from source with `go` (`scripts/build.sh` / `scripts/build.ps1`). Checksum mismatches abort installation without falling back.

Optional environment variables:

- `POSTOFFICE_VERSION=v0.1.0`: Install a specific release tag instead of the checked-out tag or `latest`.
- `POSTOFFICE_FROM_SOURCE=1`: Skip downloading and always build from source using Go.

### Manual CLI Build & Binary Resolution

You can also download a prebuilt archive (`postoffice-<tag>-<os>-<arch>.tar.gz` or `.zip`) and `checksums.txt` manually from [GitHub Releases](https://github.com/kokardy/postoffice.nvim/releases), verify the SHA256 checksum, and place the binary at `<plugin_root>/bin/postoffice` (`<plugin_root>/bin/postoffice.exe` on Windows).

Or build from source manually from the plugin root directory:

```bash
./scripts/build.sh
# or directly: cd cli && go build -o ../bin/postoffice ./cmd/postoffice
```

On Windows, run `powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1` (outputs `bin/postoffice.exe`).

`postoffice.nvim` resolves the CLI binary in the following order:

1. Explicit path set in `cli_path`
2. `<plugin_root>/bin/postoffice` (`<plugin_root>/bin/postoffice.exe` on Windows)
3. `postoffice` (`postoffice.exe` on Windows) found on `$PATH`

### Health Check

Run `:checkhealth postoffice` in Neovim to verify:

- Neovim version (`>= 0.10`)
- CLI binary resolution and executable probe
- Treesitter `toml` parser availability
- Optional tools (`go`, prebuilt installer tools) and active configuration values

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

  -- Real-time variable diagnostics (vim.diagnostic) for undefined/disabled {{var}}.
  diagnostics = {
    enabled = true,
  },

  -- Built-in in-process LSP server providing textDocument/hover on {{var}}.
  lsp = {
    enabled = true,
    hover = true,
  },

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
    tests = "5",
    next_view = "<Tab>",
    prev_view = "<S-Tab>",
    save = "s",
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
| `diagnostics` | `table` | `{ enabled = true }` | Real-time `vim.diagnostic` warnings for undefined or disabled `{{var}}` references in `postoffice://` and `.toml` buffers containing `[[request]]`. |
| `lsp` | `table` | `{ enabled = true, hover = true }` | Built-in in-process LSP server (`postoffice`) providing `textDocument/hover` on `{{var}}` in `postoffice://` (excluding `postoffice://response`) and `.toml` buffers containing `[collection]`, `[[folder]]`, or `[[request]]`. Works with Neovim's built-in `K` (`vim.lsp.buf.hover()`) and LSP UI plugins without hardcoding keymaps; returns `nil` outside `{{var}}` so other LSPs (e.g. `taplo`) keep handling normal TOML hover. |
| `response_body` | `table` | `{ max_inline_bytes = 262144, max_response_bytes = 52428800, output_dir = nil, max_age_days = 7, max_files = 100, extra_extensions = {} }` | Response body streaming and offloading settings. Streams in 32 KB chunks with a hard `max_response_bytes` cap (50 MB default). Text responses larger than `max_inline_bytes` (`<= 0` disables inline limit) and non-empty binary responses are streamed directly to `output_dir` (defaults to `stdpath("cache")/postoffice/responses` with `0700`, symlink/ownership checks, and automatic cleanup after `max_age_days` days or `max_files` files). Extensions are restricted to a safe allowlist plus `extra_extensions`. |
| `response_keymaps` | `table` | See above | Buffer-local normal-mode keymaps bound in the response window (`body`, `headers`, `request`, `verbose`, `tests`, `next_view`, `prev_view`, `save`, `close`). |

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
    map("<leader>ph", "<cmd>PostofficeHover<CR>", "Postoffice: Hover variable under cursor")
    map("<leader>pf", "<cmd>PostofficeRequests<CR>", "Postoffice: Pick request in buffer")
    map("<leader>pb", "<cmd>PostofficeSavedResponses<CR>", "Postoffice: Browse saved responses")
    map("<leader>ps", "<cmd>PostofficeSaveResponse<CR>", "Postoffice: Save latest response")
  end,
})

vim.keymap.set("n", "<leader>po", "<cmd>PostofficeOpen<CR>", { desc = "Postoffice: Open collection.json as TOML" })
```

## Commands

| Command | Description |
| :--- | :--- |
| `:PostofficeOpen [path]` | Open `collection.json` (or the current `.json` buffer when `[path]` is omitted) transparently as TOML (`postoffice://`) |
| `:PostofficeExport[!] [path]` | Export the current TOML buffer (including unsaved edits) to Postman Collection v2.1.0 JSON; `!` overwrites an existing file |
| `:PostofficeRun` | Execute the `[[request]]` at the cursor position asynchronously and display the response |
| `:PostofficeEnv` | Open `vim.ui.select` to switch or clear the active `*.postman_environment.json` |
| `:PostofficeCopyCurl` | Copy the request under cursor as a runnable `curl` command to registers (`+` and `"`) |
| `:PostofficeCopyCurl!` | Copy the `curl` command with sensitive values and `type: "secret"` variables masked as `********` |
| `:PostofficeResponse` | Toggle the latest response split window |
| `:PostofficeHover` | Show variable resolution details for `{{var}}` under the cursor in a floating window |
| `:PostofficeRequests` | Open a `vim.ui.select` picker to jump to a `[[request]]` in the current buffer |
| `:PostofficeDiagnostics` | Refresh variable diagnostics (`vim.diagnostic`) in the current buffer |
| `:PostofficeSavedResponses` | Browse saved `item.response` examples for the `[[request]]` under cursor (`postoffice://` buffers) |
| `:PostofficeSaveResponse [name]` | Save the latest execution response into `collection.json` (`item.response`) with sensitive headers masked |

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

## Exporting TOML to Postman Collection JSON

Use `:PostofficeExport[!] [path]` to export the current TOML buffer (including unsaved edits) as a Postman Collection v2.1.0 JSON file without leaving the buffer:

- **Standalone `.toml` files**: Generates a new Postman Collection JSON without requiring an existing source JSON. When `[path]` is omitted, `vim.ui.input` prompts with `<dir>/<stem>.postman_collection.json` (or `<cwd>/collection.postman_collection.json` for unnamed buffers). Buffers must have `filetype=toml` and contain `[collection]`, `[[folder]]`, or `[[request]]`.
- **`postoffice://` buffers ("Save As")**: Merges non-destructively with the original `collection.json` via `--source` and writes the result to the target path without altering the original file.
- **Overwrite protection**: Fails if the target file already exists; use `:PostofficeExport! [path]` to overwrite.

### CLI Usage

The underlying CLI supports both non-destructive merge and standalone export:

```bash
# Non-destructive merge against an existing collection.json
postoffice convert toml-to-json --source collection.json < edited.toml > updated.json

# Standalone export to a new Postman Collection v2.1.0 JSON
postoffice convert toml-to-json --input api.toml --output api.postman_collection.json --name "My API"

# Overwrite an existing output file
postoffice convert toml-to-json --input api.toml --output api.postman_collection.json --force
```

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

Supported authentication types in `[collection.auth]`, `[folder.auth]`, and `[request.auth]` are `noauth`, `bearer`, `basic`, `apikey`, as well as advanced schemes `oauth2`, `awsv4`, `digest`, `oauth1`, `ntlm`, `hawk`, and `edgegrid`. Supported body formats are concise `body` / `body_type` (`json`, `text`, `xml`, `html`, `javascript` — when a recognized `body_type` is specified without an explicit `Content-Type` header, its corresponding `Content-Type` is added automatically; omitting `body_type` does not infer or add `Content-Type`) or `[request.body]` with `mode` set to `urlencoded`, `formdata`, `graphql`, `file`, or `raw` (concise and sub-table syntax cannot be mixed in the same `[[request]]`). See [TOML Format & Non-Destructive Merge](./spec/toml-format.md) for the complete schema.

## Environments & Variables

### Discovery & `env_search_dirs`

- Run `:PostofficeEnv` to choose an active `*.postman_environment.json` (or `(No environment)` to clear). The selection is stored per buffer and also remembered as the default for subsequent buffers within the same `.git` project root (or `base_dir` if outside a Git repository).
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

The `winbar` displays the HTTP status code/text (color-coded by status class), response duration (`ms`), payload size (`B` / `KB` / `MB`), and the view tabs (`Tests` appears when script assertions, console logs, or script errors are present):

- `Body`: Formatted response body with `filetype` inferred from `Content-Type` (`json`, `xml`, `html`, `yaml`, `javascript`, or `text`). Binary responses and text responses exceeding `response_body.max_inline_bytes` are saved raw to disk and display the file path (openable with `gf`).
- `Headers`: HTTP protocol, status line, and response headers (`filetype=http`).
- `Request`: Resolved HTTP method, URL, headers, and body with secrets masked (`filetype=http`).
- `Verbose`: `curl -v`-style trace log (`* ` connection/TLS/timing info, `> ` sent request, `< ` received response headers followed by the formatted response body without prefix or the saved file notice) with secrets masked (`filetype=postoffice_verbose`).
- `Tests`: Shown when `tests`, `console_logs`, or `script_errors` are returned from `prerequest` / `test` scripts (`Tests (passed/total)` in the `winbar`, `filetype=postoffice_tests`).

### Response Window Keymaps

| Action | Default Key | `response_keymaps` Field |
| :--- | :--- | :--- |
| Switch to `Body` view | `1` | `body` |
| Switch to `Headers` view | `2` | `headers` |
| Switch to `Request` view | `3` | `request` |
| Switch to `Verbose` view | `4` | `verbose` |
| Switch to `Tests` view | `5` | `tests` |
| Cycle to next view | `<Tab>` | `next_view` |
| Cycle to previous view | `<S-Tab>` | `prev_view` |
| Save latest response to `collection.json` | `s` | `save` |
| Close response window | `q` | `close` |

Customize or disable any response window keymap via `setup`:

```lua
require("postoffice").setup({
  response_keymaps = {
    body = "gb",
    headers = "gh",
    request = "gr",
    verbose = "gv",
    tests = "gt",
    next_view = "]v",
    prev_view = "[v",
    save = "S",
    close = "<Esc>",
  },
})
```

### Highlight Groups

All highlight groups are defined with `default = true` and can be overridden by your colorscheme:

`PostofficeStatusOk`, `PostofficeStatusRedirect`, `PostofficeStatusWarn`, `PostofficeStatusErr`, `PostofficeTabActive`, `PostofficeVerboseMeta`, `PostofficeVerboseReq`, `PostofficeVerboseResp`

## Scripts & Tests (`prerequest` / `test`)

Collections, folders, and requests can define JavaScript `prerequest` and `test` scripts under `[collection.scripts]`, `[folder.scripts]`, and `[request.scripts]`:

```toml
[request.scripts]
prerequest = '''
pm.variables.set("req_ts", String(Date.now()));
'''
test = '''
pm.test("status is 200", function () {
  pm.response.to.have.status(200);
});
'''
```

- **Execution order**: `prerequest` scripts run in order `Collection -> Folder (outer to inner) -> Request` before variable/auth resolution; `test` scripts run in the same order after the HTTP response is received.
- **Postman `pm.*` runtime (Goja)**: Supports `pm.environment`, `pm.collectionVariables`, `pm.globals` (`get`, `set`, `unset`, `has`, `clear`, `toObject`), `pm.variables` (`get`, `set`, `unset`, `has`, `replaceIn`, `toObject`), `pm.info` (`eventName`, `requestName`, `requestId`), `pm.request` (`headers.get/has/add/upsert/remove/all/each`, `body.toString()`), `pm.response` (`code`, `status`, `responseTime`, `responseSize`, `text()`, `json()`, `headers`, `pm.response.to.be/have.*`), `pm.test`, `pm.expect`, `console.log/info/warn/error`, and `btoa`/`atob`.
- **Local state persistence & policy**: Script mutations to `environment`, `collectionVariables`, and `globals` are persisted locally under `stdpath("state")/postoffice` (`0700` permissions). Execution is governed by `scripts.enabled` (`"ask"` by default prompts via `vim.ui.select`, `true` allows, `false` passes `--disable-scripts`).

## Advanced Authentication & Protocol Profile Behavior

- **Authentication schemes**: In addition to `noauth`, `bearer`, `basic`, and `apikey`, `[collection.auth]`, `[folder.auth]`, and `[request.auth]` support `oauth2` (static `accessToken` or `client_credentials` token exchange), `awsv4`, `digest` (challenge-response with MD5/SHA-256 and `auth`/`auth-int` qop), `oauth1`, `ntlm`, `hawk`, and `edgegrid`.
- **Protocol Profile Behavior**: Configure per-collection, per-folder, or per-request HTTP behavior in `[collection.protocol_profile_behavior]`, `[folder.protocol_profile_behavior]`, or `[request.protocol_profile_behavior]` (with inheritance `Request -> Folder -> Collection`):
  - `follow_redirects`, `max_redirects`, `follow_original_http_method`, `follow_authorization_header`, `disable_body_pruning`, `strict_ssl` (requires `allow_collection_insecure = true` when `false`), and `[*.protocol_profile_behavior.disabled_system_headers]`.

## Saved Responses

For `postoffice://` buffers backed by a `collection.json`:

- **Browse saved examples**: Run `:PostofficeSavedResponses` inside a `[[request]]` block to select one of its saved `item.response` examples and inspect it in the response window.
- **Save latest response**: Run `:PostofficeSaveResponse [name]` (or press `s` inside the response window) to append the most recent execution result to `item.response` in `collection.json` non-destructively. Sensitive headers (`Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`, `API-Key`, `X-Auth-Token`, `X-Access-Token`) are automatically masked as `********` with warnings emitted when masking occurs.

## Editor UX

For `postoffice://` buffers and `.toml` buffers containing `[[request]]`:

- **Real-time diagnostics**: Undefined or `enabled: false` `{{var}}` references are highlighted via `vim.diagnostic` (refresh manually with `:PostofficeDiagnostics`, or disable via `diagnostics = { enabled = false }`).
- **Variable completion**: `omnifunc` (`<C-x><C-o>`) completes defined scope variables and dynamic `{{$...}}` variables inside `{{...}}`.
- **Hover inspection**: `:PostofficeHover` opens a floating window showing resolution status, scope, source environment, and value (masked as `********` for secrets) for the `{{var}}` under your cursor. A built-in in-process LSP server (`postoffice`, enabled by default via `lsp = { enabled = true, hover = true }`) also exposes `textDocument/hover` with Markdown contents and `range` for `postoffice://` and `.toml` buffers containing `[collection]`, `[[folder]]`, or `[[request]]`, so standard `K` / `vim.lsp.buf.hover()` and LSP hover UI plugins work without overriding keymaps. Outside `{{var}}`, it returns `nil` to defer to other LSPs such as `taplo`.
- **Request picker**: `:PostofficeRequests` lists all `[[request]]` blocks (`[METHOD] folder / name - url`) via `vim.ui.select` and jumps the cursor to the selected request.

## Postman Compatibility

Summary of Postman features supported by `postoffice.nvim` (for the underlying Go CLI and Neovim integration):

| Category | Feature | Status | Notes |
| :--- | :--- | :--- | :--- |
| **Collection & Folder** | Collection JSON v2.0.0 / v2.1.0 | Supported | Reads v2.0 / v2.1, writes v2.1 non-destructively |
| | Standalone TOML export (`:PostofficeExport[!] [path]`) | Supported | Exports `.toml` buffers to new v2.1.0 JSON; `postoffice://` performs non-destructive Save As |
| | Nested folders & inheritance (`auth`, `variables`, `scripts`, `protocolProfileBehavior`) | Supported | Outer-to-inner folder precedence |
| | Unknown fields, `_postman_id`, `proxy`, `certificate` | Preserved on save | Kept intact on round-trip `:w` |
| **Requests & Body** | HTTP methods, headers, query, `:param` path vars, `disabled: true` | Supported | Commented `# key = "value"` maps to `disabled: true` |
| | Body modes (`raw`, `urlencoded`, `formdata`, `graphql`, `file`) | Supported | Streaming response offload for large/binary bodies |
| **Authentication** | `noauth`, `bearer`, `basic`, `apikey`, `awsv4`, `digest`, `oauth1`, `ntlm`, `hawk`, `edgegrid` | Supported | Full inheritance (`request -> folder -> collection`) |
| | `oauth2` (static `accessToken` / `client_credentials`) | Supported | Redirects blocked on token endpoint for safety |
| | `oauth2` interactive browser flows (Authorization Code / PKCE / Implicit) & auto-refresh | Not supported | Use static token or `client_credentials` |
| **Variables & Secrets** | Scopes (`globals` < `collection` < `folder` < `environment`) + path vars | Supported | Nested expansion (depth 10) with cycle detection |
| | Local overrides (`*.postman_environment.local.json`) | Supported (extension) | Excluded from picker, merged per key automatically |
| | `type: "secret"` masking (`********`) | Supported | Masked in response UI, errors, and `:PostofficeCopyCurl!` |
| | Dynamic variables (`{{$...}}`) | Partial | Supports `$guid`, `$randomUUID`, `$timestamp`, `$isoTimestamp`, `$randomInt`, `$randomEmail`; other faker vars not supported |
| | Data-driven CSV / JSON runner files | Not supported | — |
| **Scripts & Tests** | `prerequest` / `test` scripts (Goja runtime, Collection -> Folder -> Request) | Supported | Local state persisted in `stdpath("state")/postoffice` |
| | `pm.environment`, `pm.collectionVariables`, `pm.globals`, `pm.variables`, `pm.info`, `pm.request`, `pm.response`, `pm.test`, `pm.expect`, `console.*`, `btoa`/`atob` | Supported | Core Postman sandbox APIs |
| | `pm.sendRequest()`, `pm.cookies`, `pm.visualizer`, `pm.execution` (`setNextRequest`), timers/async, external libs (`CryptoJS`, `lodash`, `moment`, `cheerio`, `xml2Json`) | Not supported | — |
| **Protocol & Transport** | `protocolProfileBehavior` (`follow_redirects`, `max_redirects`, `follow_original_http_method`, `follow_authorization_header`, `disable_body_pruning`, `strict_ssl`, `disabled_system_headers`) | Supported | `strict_ssl = false` requires `allow_collection_insecure = true` |
| | Cookie jar across requests | Not supported | Send explicit `Cookie` headers manually |
| | Client certificates (`certificate` / mTLS) & per-request `proxy` execution | Not supported | Preserved in JSON on save; Go standard env proxies (`HTTP_PROXY`/`HTTPS_PROXY`) apply |
| **Workflows & Protocols** | Saved responses (`item.response` browse & save) | Supported | Sensitive headers masked automatically on save |
| | `curl` command export (`:PostofficeCopyCurl[!]`) | Supported | POSIX & PowerShell quoting |
| | Collection Runner, Mock Servers, Monitors, API Docs, Postman Cloud sync | Not supported | Single-request execution under cursor |
| | Non-HTTP protocols (gRPC, WebSocket, Socket.IO, MQTT) | Not supported | HTTP / HTTPS only |

## Security

`postoffice.nvim` enforces conservative defaults for untrusted collections and sensitive values:

- `scripts.enabled = "ask"` prompts before running `prerequest` / `test` scripts.
- `allow_external_files = false` and `allow_collection_insecure = false` prevent external file reads and TLS verification bypasses unless explicitly opted in.
- Secret variables (`type: "secret"`) and auth credentials are masked as `********` in response views, CLI errors, `:PostofficeCopyCurl!`, and `:PostofficeSaveResponse`.
- Cross-origin redirects strip sensitive headers, response reads stream under `max_response_bytes`, and prebuilt installers verify SHA256 strictly.

See [SECURITY.md](./SECURITY.md) for the full security model and private vulnerability reporting instructions.

## Troubleshooting

- **Treesitter `toml` parser missing**: `:PostofficeRun` and `:PostofficeCopyCurl` require a `toml` Treesitter parser (no regex fallback). Install it via `:TSInstall toml` (with `nvim-treesitter`) and verify with `:checkhealth postoffice`.
- **Prebuilt download fails or offline/proxy environments**: Set `POSTOFFICE_FROM_SOURCE=1` when running `./scripts/install.sh` (or run `./scripts/build.sh` / `scripts/build.ps1`) to build locally with Go. Note that SHA256 mismatches abort installation intentionally for security.
- **Windows PowerShell and `curl_shell`**: On Windows, `curl_shell = "auto"` targets PowerShell 7.3+ (`$PSNativeCommandArgumentPassing = 'Standard'` or `'Windows'`). Windows PowerShell 5.1 (`powershell.exe`) / `Legacy` mode cannot safely forward unescaped `"` inside single-quoted `curl.exe` arguments.
- **Keeping local secrets out of Git**: Add `*.postman_environment.local.json` and `*.postman_globals.local.json` to `.gitignore` so personal overrides never get committed.

## Specifications

Design specifications (written in Japanese):

- [TOML Format & Non-Destructive Merge](./spec/toml-format.md)
- [Architecture & CLI Contract](./spec/architecture.md)
- [Postman Collection JSON](./spec/collection-json.md)
- [Postman Environment JSON](./spec/environment-json.md)

## Contributing

Contributions are welcome! See [CONTRIBUTING.md](./CONTRIBUTING.md) for local build/test instructions and PR guidelines.

## Changelog

See [CHANGELOG.md](./CHANGELOG.md) for release notes.

## License

MIT License. See [LICENSE](./LICENSE) for details.
