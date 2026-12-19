#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKILL_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(git -C "$SKILL_DIR" rev-parse --show-toplevel)"

OUT_DIR="$(pwd)"
TAPE_FILE="$SKILL_DIR/resources/demo.tape"
TOML_FILE="$SKILL_DIR/resources/demo.toml"
GLOBALS_FILE="$SKILL_DIR/resources/demo.postman_globals.json"
INIT_FILE="$SKILL_DIR/resources/demo_init.lua"
PORT="18923"
TOML_IS_DEFAULT=1

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Options:
  --out <dir>       Output directory for generated GIF/PNG files (default: current directory)
  --tape <file>     Path to VHS .tape file (default: resources/demo.tape)
  --toml <file>     Path to sample .toml file (default: resources/demo.toml)
  --globals <file>  Path to Postman globals JSON (default: resources/demo.postman_globals.json)
  --init <file>     Path to Neovim init.lua (default: resources/demo_init.lua)
  --port <port>     Mock HTTP server port (default: 18923)
  -h, --help        Show this help message
EOF
}

require_arg() {
  if [[ $# -lt 2 || -z "${2:-}" || "$2" == -* ]]; then
    echo "Error: Option $1 requires a value" >&2
    usage >&2
    exit 1
  fi
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out)
      require_arg "$@"
      OUT_DIR="$2"
      shift 2
      ;;
    --tape)
      require_arg "$@"
      TAPE_FILE="$2"
      shift 2
      ;;
    --toml)
      require_arg "$@"
      TOML_FILE="$2"
      TOML_IS_DEFAULT=0
      shift 2
      ;;
    --globals)
      require_arg "$@"
      GLOBALS_FILE="$2"
      shift 2
      ;;
    --init)
      require_arg "$@"
      INIT_FILE="$2"
      shift 2
      ;;
    --port)
      require_arg "$@"
      PORT="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Error: Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ ! "$PORT" =~ ^[0-9]+$ ]] || (( PORT < 1 || PORT > 65535 )); then
  echo "Error: --port must be an integer between 1 and 65535: $PORT" >&2
  exit 1
fi

for cmd in vhs ttyd ffmpeg nvim python3; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "Error: Required command not found: $cmd" >&2
    exit 1
  fi
done

if [[ ! -x "$REPO_ROOT/bin/postoffice" ]]; then
  echo "Error: CLI binary not found or not executable: $REPO_ROOT/bin/postoffice" >&2
  echo "Run ./scripts/build.sh first." >&2
  exit 1
fi

for f in "$TAPE_FILE" "$TOML_FILE" "$GLOBALS_FILE" "$INIT_FILE"; do
  if [[ ! -f "$f" ]]; then
    echo "Error: File not found: $f" >&2
    exit 1
  fi
done

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

WORK_DIR="$(mktemp -d)"
SERVER_PID=""
cleanup() {
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

cp "$INIT_FILE" "$WORK_DIR/demo_init.lua"
cp "$TOML_FILE" "$WORK_DIR/work.toml"
if [[ "$TOML_IS_DEFAULT" -eq 1 && "$PORT" != "18923" ]]; then
  POSTOFFICE_MOCK_PORT="$PORT" python3 -B -c "import os, pathlib, sys; p = pathlib.Path(sys.argv[1]); p.write_text(p.read_text(encoding='utf-8').replace('http://127.0.0.1:18923', f'http://127.0.0.1:{os.environ[\"POSTOFFICE_MOCK_PORT\"]}'), encoding='utf-8')" "$WORK_DIR/work.toml"
fi
cp "$GLOBALS_FILE" "$WORK_DIR/demo.postman_globals.json"
cp "$TAPE_FILE" "$WORK_DIR/demo.tape"

POSTOFFICE_MOCK_PORT="$PORT" python3 -B "$SCRIPT_DIR/mock_server.py" &
SERVER_PID=$!

READY=0
for _ in $(seq 1 50); do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Error: Mock HTTP server exited unexpectedly on port $PORT" >&2
    exit 1
  fi
  if POSTOFFICE_MOCK_PORT="$PORT" python3 -B -c "import os, urllib.request; urllib.request.urlopen(f'http://127.0.0.1:{os.environ[\"POSTOFFICE_MOCK_PORT\"]}/health', timeout=0.5).read()" >/dev/null 2>&1; then
    READY=1
    break
  fi
  sleep 0.1
done

if [[ "$READY" -ne 1 ]]; then
  echo "Error: Mock HTTP server did not become ready on port $PORT" >&2
  exit 1
fi

export POSTOFFICE_REPO_ROOT="$REPO_ROOT"
export POSTOFFICE_DEMO_DIR="$WORK_DIR"

(
  cd "$WORK_DIR"
  vhs demo.tape
)

shopt -s nullglob
OUTPUTS=("$WORK_DIR"/*.gif "$WORK_DIR"/*.png "$WORK_DIR"/*.mp4 "$WORK_DIR"/*.webm)
if [[ ${#OUTPUTS[@]} -eq 0 ]]; then
  echo "Error: No output media files were generated in $WORK_DIR" >&2
  exit 1
fi

for out in "${OUTPUTS[@]}"; do
  cp "$out" "$OUT_DIR/"
  echo "Generated: $OUT_DIR/$(basename "$out")"
done
