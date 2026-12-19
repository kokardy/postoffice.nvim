# Contributing to postoffice.nvim

Thank you for your interest in contributing to `postoffice.nvim`!

## Prerequisites

- **Neovim** >= 0.10 (with the Treesitter `toml` parser installed)
- **Go** >= 1.27.5
- **lefthook** (optional, for pre-commit `gofmt` formatting defined in [lefthook.yml](./lefthook.yml))

## Development Setup

Clone the repository and build the Go CLI binary locally:

```bash
git clone https://github.com/kokardy/postoffice.nvim.git
cd postoffice.nvim
./scripts/build.sh
```

On Windows (PowerShell):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1
```

If you use `lefthook`, install the Git hooks:

```bash
lefthook install
```

## Running Tests & Checks

Before opening a pull request, run the same checks as CI:

1. **Go formatting, static analysis, vulnerability scan, and tests** (from repository root):

   ```bash
   (
     cd cli
     test -z "$(gofmt -l .)"
     go vet ./...
     go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
     go test -race -v ./...
   )
   ```

   > Note: On Unix, response cache tests verify that parent/temp directories are not world-writable. If your environment uses a permissive `umask` (such as `0000`), run with `umask 0022`.

2. **Shell script syntax & build checks**:

   ```bash
   bash -n scripts/build.sh
   bash -n scripts/install.sh
   ./scripts/build.sh
   POSTOFFICE_FROM_SOURCE=1 ./scripts/install.sh
   ```

3. **Neovim Lua test suite**:

   ```bash
   ./tests/run.sh
   ```

## Pull Request Workflow

1. Check existing issues or open a new issue describing the bug or feature.
2. Create a topic branch from `main` (for example, `feat/issue-12-short-name` or `fix/issue-12-short-name`).
3. Make focused changes and add or update Go/Lua tests covering the behavior and edge cases.
4. Update user-facing documentation ([README.md](./README.md) and [doc/postoffice.txt](./doc/postoffice.txt)) if commands, options, or compatibility change.
5. Open a pull request against `main` using the PR template and ensure all CI checks pass.

> Note: Design specifications under [`spec/`](./spec/) are written in Japanese.
