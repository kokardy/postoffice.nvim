#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

exec nvim --headless -u NONE -n -i NONE -c "luafile tests/run_tests.lua" -c "cq!"
