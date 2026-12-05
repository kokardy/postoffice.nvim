# postoffice.nvim

Postman-compatible HTTP client plugin for Neovim.

Edit standalone `.toml` files or transparently open and save `*.postman_collection.json` as TOML buffers, then execute the `[[request]]` under your cursor using Treesitter and a Go CLI backend.

## Requirements

- Neovim >= 0.10
- Go >= 1.23 (for building the CLI binary)
- Treesitter `toml` parser (`:TSInstall toml` or bundled parser)

## Installation

### [lazy.nvim](https://github.com/folke/lazy.nvim)

```lua
{
  "kokardy/postoffice.nvim",
  build = "cd cli && go build -o ../bin/postoffice ./cmd/postoffice",
  opts = {},
}
```

## Commands

| Command | Description |
| :--- | :--- |
| `:PostofficeOpen [path]` | Open `collection.json` (or current JSON buffer) transparently as TOML (`postoffice://`) |
| `:PostofficeRun` | Execute the `[[request]]` at the cursor position |
| `:PostofficeEnv` | Select active `*.postman_environment.json` |
| `:PostofficeCopyCurl` | Copy the request under cursor as a `curl` command to registers (`+`, `"`) |
| `:PostofficeCopyCurl!` | Copy the `curl` command with `type: "secret"` variables masked |
| `:PostofficeResponse` | Toggle the latest response split window |

## Quick Example

```toml
[collection.variables]
base_url = "https://httpbin.org"

[[request]]
name = "Create Item"
method = "POST"
url = "{{base_url}}/post"
body_type = "json"
body = '''
{
  "hello": "postoffice"
}
'''

[request.headers]
Accept = "application/json"
```

## Response Window Keymaps

- `1` / `2` / `3` / `4`: Switch between `Body`, `Headers`, `Request`, and `Verbose` (`curl -v` equivalent) views
- `<Tab>` / `<S-Tab>`: Cycle views
- `q`: Close the response window

## Specifications

- [TOML Format & Non-Destructive Merge](./spec/toml-format.md)
- [Architecture & CLI Contract](./spec/architecture.md)
- [Postman Collection JSON](./spec/collection-json.md)
- [Postman Environment JSON](./spec/environment-json.md)
