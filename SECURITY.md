# Security Policy

## Supported Versions

Security updates are provided for the latest release line and `main`:

| Version | Supported |
| :--- | :--- |
| `v0.1.x` / `main` | Yes |

## Security Model

`postoffice.nvim` executes HTTP requests and user-authored Postman collections/scripts locally, so conservative defaults are enabled out of the box:

- **Untrusted collection protections**:
  - `scripts.enabled = "ask"` (default) prompts via `vim.ui.select` before running `prerequest` / `test` scripts.
  - `allow_external_files = false` (default) rejects `body.mode = "file"` and `formdata` file references outside the buffer's `base_dir` (including absolute paths, `..`, and escaping symlinks).
  - `allow_collection_insecure = false` (default) ignores `protocol_profile_behavior.strict_ssl = false` unless explicitly opted in.
  - `:PostofficeCopyCurl` skips `prerequest` scripts and OAuth2 network token fetches by default.
- **Secret masking**:
  - Environment/Globals variables with `"type": "secret"` and authentication credentials (`bearer`, `basic`, `apikey`, `oauth2`, etc.) are masked as `********` across `Request`, `Verbose`, CLI error messages, and `:PostofficeCopyCurl!` output (including URL/path/form-encoded forms and derived auth headers).
  - `:PostofficeSaveResponse` automatically masks sensitive request/response headers (`Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`, `API-Key`, `X-Auth-Token`, `X-Access-Token`) before writing to `collection.json`.
- **Network & authentication hardening**:
  - Cross-origin redirects strip sensitive headers and suppress forwarding request bodies and non-GET/HEAD methods; `max_redirects` defaults to `10` (hard cap `50`).
  - OAuth2 `client_credentials` token requests reject redirects and warn on plaintext HTTP.
  - HTTP Digest authentication rejects algorithm downgrades and validates `qop` against an allowlist.
- **Resource, local storage & installer hardening**:
  - Response bodies stream in 32 KB chunks with a default 50 MB hard cap (`max_response_bytes`), 16 MB CLI stdin limit, and 50 MB outgoing file limit.
  - Response cache directories enforce `0700` permissions on creation along with symlink rejection, ownership, and world-writable checks (Unix); script state persistence (`stdpath("state")/postoffice`) creates new directories with `0700` permissions and state/lock files with `0600`.
  - Goja script execution enforces depth/output bounds to mitigate formatting and memory-growth DoS.
  - On Windows, `$PATH` binary fallback rejects CLI executables located under the current working directory or active buffer directory.
  - Prebuilt installer scripts (`scripts/install.sh`, `scripts/install.ps1`) strictly verify SHA256 against `checksums.txt` and abort immediately on mismatch without falling back to source build.

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Report vulnerabilities privately via GitHub Private Vulnerability Reporting:

- https://github.com/kokardy/postoffice.nvim/security/advisories/new

When reporting, please include:

1. A clear description of the vulnerability and potential impact.
2. Minimal reproduction steps (TOML / collection JSON / environment JSON with real secrets removed).
3. Your OS, Neovim version, Go version (if applicable), and plugin commit/tag.
