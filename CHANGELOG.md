# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.1] - 2026-12-19

### Added

- `:checkhealth postoffice` health check module ([lua/postoffice/health.lua](./lua/postoffice/health.lua)) and Lua test suite ([tests/test_health.lua](./tests/test_health.lua)).
- Postman Compatibility feature matrix in [README.md](./README.md) and [doc/postoffice.txt](./doc/postoffice.txt).
- OSS community and documentation files: [SECURITY.md](./SECURITY.md), [CONTRIBUTING.md](./CONTRIBUTING.md), [CHANGELOG.md](./CHANGELOG.md), GitHub Issue/PR templates, and `Security` / `Troubleshooting` sections.
- Demo GIF ([assets/demo.gif](./assets/demo.gif)) in [README.md](./README.md).

### Changed

- Updated GitHub Actions in [ci.yml](./.github/workflows/ci.yml) and [release.yml](./.github/workflows/release.yml) to Node.js 24-compatible pinned versions (`actions/checkout` `v7.0.1`, `actions/setup-go` `v7.1.0`, `rhysd/action-setup-vim` `v1.6.2`, `actions/upload-artifact` `v7.0.2`, `actions/download-artifact` `v8.0.2`, `softprops/action-gh-release` `v3.0.6`).
- Unified user-facing Neovim plugin and Go CLI messages to English across notifications, diagnostics, UI labels, errors, and documentation.

## [0.1.0] - 2026-12-17

### Added

- Standalone `.toml` execution and transparent `postoffice://` editing of Postman Collection JSON (v2.0.0 / v2.1.0) with non-destructive v2.1.0 round-trip merge (`:PostofficeOpen`).
- Treesitter-based `[[request]]` detection under the cursor (`:PostofficeRun`) and reusable multi-view response window (`Body`, `Headers`, `Request`, `Verbose`, `Tests`, `:PostofficeResponse`).
- Variable scoping (`globals` < `collection` < `folder` < `environment` + `.local.json` overrides), `:param` path variables, dynamic variables (`{{$guid}}`, `{{$randomUUID}}`, `{{$timestamp}}`, `{{$isoTimestamp}}`, `{{$randomInt}}`, `{{$randomEmail}}`), and `:PostofficeEnv`.
- Authentication support for 11 schemes (`noauth`, `bearer`, `basic`, `apikey`, `oauth2`, `awsv4`, `digest`, `oauth1`, `ntlm`, `hawk`, `edgegrid`) with inheritance.
- Request body support across `raw` (`body`/`body_type`), `urlencoded`, `formdata`, `graphql`, and `file` modes, plus `# key = "value"` `disabled: true` preservation.
- Runnable and secret-masked `curl` export (`:PostofficeCopyCurl[!]`) for POSIX and PowerShell.
- `prerequest` and `test` JavaScript execution via Goja (`pm.*` compatible runtime) with local state persistence and `protocolProfileBehavior` support.
- Saved `item.response` browsing and saving (`:PostofficeSavedResponses`, `:PostofficeSaveResponse`).
- Editor UX features: real-time `vim.diagnostic` warnings (`:PostofficeDiagnostics`), `omnifunc` variable completion, variable hover (`:PostofficeHover`), and request picker (`:PostofficeRequests`).
- Cross-platform release workflow, SHA256-verified prebuilt installer scripts (`scripts/install.sh`, `scripts/install.ps1`) with source build fallback (`scripts/build.sh`, `scripts/build.ps1`), MIT [LICENSE](./LICENSE), and Go/Lua test suites.

### Security

- Untrusted collection defaults (`scripts.enabled = "ask"`, `allow_external_files = false`, `allow_collection_insecure = false`, side-effect-free `:PostofficeCopyCurl`).
- Comprehensive `type: "secret"` and credential masking (including URL/path/form-encoded values, derived auth headers, CLI errors, and saved response headers).
- Streaming response offloading with hard size caps (`max_response_bytes`), `0700` response cache directories with symlink/ownership checks, `0700`/`0600` state directory/file creation, cross-origin redirect header/body stripping, OAuth2 redirect rejection, HTTP Digest downgrade protection, Goja DoS limits, Windows `$PATH` binary hijack guard, and atomic `O_EXCL` buffer writes.

[Unreleased]: https://github.com/kokardy/postoffice.nvim/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/kokardy/postoffice.nvim/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/kokardy/postoffice.nvim/releases/tag/v0.1.0
