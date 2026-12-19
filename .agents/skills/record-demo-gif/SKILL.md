---
name: record-demo-gif
description: >-
  postoffice.nvim のデモ GIF とスクリーンショットを VHS でターミナル完結撮影するワークフロー。
  README 用のデモ画像や GIF を新規作成・再撮影・調整するときに使用する。
---

# postoffice.nvim デモ GIF / スクリーンショット撮影スキル

VHS（`vhs` + `ttyd` + `ffmpeg` + Chromium）とローカルモック HTTP サーバーを使い、外部通信なし・再現可能な手順で `postoffice.nvim` のデモ GIF およびスクリーンショット（PNG）をターミナル完結で撮影する。

## 前提条件

- コマンド: `vhs`, `ttyd`, `ffmpeg`, `nvim`（>= 0.10 + Treesitter `toml` パーサ）, `python3`, Chromium 系ブラウザ（`google-chrome` / `chromium`）
- ビルド済み CLI バイナリ: リポジトリルートの `bin/postoffice`（未ビルドなら `./scripts/build.sh` を実行）
- サンドボックス制約があるエージェント環境では、`vhs` / `ttyd` / headless Chrome / ローカルポート通信のためサンドボックス外（`BypassSandbox: true`）で実行すること

## クイックスタート（標準デモの撮影）

[record.sh](./scripts/record.sh) を実行すると、一時作業ディレクトリ上でモックサーバー（[mock_server.py](./scripts/mock_server.py)）を起動し、標準シナリオを撮影して指定ディレクトリへ成果物を出力する。

```bash
./.agents/skills/record-demo-gif/scripts/record.sh --out /tmp/postoffice-demo
```

標準シナリオ（[demo.tape](./resources/demo.tape)）では以下の素材が生成される:

- `demo.gif`: `:PostofficeHover`（シークレットマスク表示）→ TOML 編集 → `:PostofficeRun` → `Body` / `Verbose` / `Tests` ビュー切替のデモ GIF
- `screenshot_hover.png`: `:PostofficeHover` 表示の静止画
- `screenshot_body.png`: `Body` ビュー表示の静止画
- `screenshot_verbose.png`: `Verbose` ビュー（`Authorization: Bearer ********` マスク）の静止画
- `screenshot_tests.png`: `Tests (2/2)` PASS 表示の静止画

### 主なオプション

| オプション | デフォルト | 説明 |
| :--- | :--- | :--- |
| `--out <dir>` | カレントディレクトリ | 生成された `.gif` / `.png` の出力先 |
| `--tape <file>` | [demo.tape](./resources/demo.tape) | 使用する VHS `.tape` ファイル |
| `--toml <file>` | [demo.toml](./resources/demo.toml) | Neovim で開くサンプル TOML（`work.toml` としてコピーされる） |
| `--globals <file>` | [demo.postman_globals.json](./resources/demo.postman_globals.json) | テスト用 Postman Globals JSON |
| `--init <file>` | [demo_init.lua](./resources/demo_init.lua) | 最小 Neovim 設定ファイル |
| `--port <port>` | `18923` | ローカルモック HTTP サーバーの待受ポート（デフォルトの `demo.toml` 使用時は接続先ポートも自動追従。カスタム `--toml` では `base_url` のポートを一致させること） |

## カスタマイズ手順

別シナリオ（`:PostofficeOpen` による `*.postman_collection.json` 透過編集、`:PostofficeEnv`、`:PostofficeRequests` 等）を撮影する場合は、`resources/` 内のファイルを一時ディレクトリへコピーして編集し、`--tape` や `--toml` などで渡す。

1. `resources/` から必要なファイル（`demo.tape`, `demo.toml` など）を一時ディレクトリへコピーして編集する
2. `demo.tape` 内の Neovim 起動コマンドは、一時ディレクトリをカレントとして `nvim -u demo_init.lua work.toml` の形で記述する
3. `./.agents/skills/record-demo-gif/scripts/record.sh --tape /path/to/custom.tape --toml /path/to/custom.toml --out /path/to/out` を実行する

## レイアウト・見た目チューニングの知見

- **winbar 切れ防止**: レスポンスウィンドウの `winbar`（`201 Created  |  26 ms  |  176 B  |  [Body]  Headers  Request  Verbose  Tests (2/2)`）は約 85 文字幅を必要とする。`vsplit` 時に左端が `<` で省略されないよう、`Width 1600` / `Height 800` / `FontSize 14`（`Padding 16` / `Margin 14`）を基準にする。
- **日本語フォント**: `:PostofficeHover` に日本語（`定義済み (defined)` 等）が含まれるため、`FontFamily "Noto Sans Mono"`（CJK フォールバックあり）または `"Noto Sans Mono CJK JP"` を指定する。
- **撮影用 Neovim 設定（[demo_init.lua](./resources/demo_init.lua)）**:
  - `scripts = { enabled = true }` として確認プロンプトを抑制する
  - `hlsearch = false` を設定し、カーソル移動用の検索後にハイライトが残らないようにする
  - `FileType`（`toml`, `json`）で `pcall(vim.treesitter.start, ev.buf)` を明示呼び出しし、Treesitter ハイライトを確実に有効化する

## 視覚検証チェックリスト

撮影後は必ず画像ファイルとメタデータを確認し、見切れや表示崩れがないか目視検証する:

1. `ls -lh` と `ffprobe` で `demo.gif` と `screenshot_*.png` の解像度・フレーム数・ファイルサイズを確認する
2. 各 PNG（または GIF から `ffmpeg` で切り出したフレーム）を画像読み込みで開き、以下を確認する:
   - `winbar` の左端（`201 Created` 等）が `<` で省略されていないか
   - `:PostofficeHover` 内の日本語が文字化け（豆腐）になっていないか
   - Treesitter ハイライト、シークレットマスク（`********`）、テスト結果（`[PASS]`）が意図通り表示されているか
   - エラー通知や不要なメッセージがコマンドラインに残っていないか
3. リポジトリの作業ツリーに一時ファイルやテスト用成果物が残っていないこと（`git status -s`）を確認する
