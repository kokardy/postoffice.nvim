# アーキテクチャおよび実装仕様書 (`architecture.md`)

本ドキュメントは、`postoffice.nvim` の全体アーキテクチャ、Neovim (Lua) 層と Go CLI 層の責務・入出力契約、Treesitter 連携、HTTP 実行と `curl -v` 相当トレース、環境変数管理、レスポンス表示 UI、およびビルド・拡張方針を定義します。

関連仕様:
- [TOML フォーマットおよび非破壊変換仕様書](./toml-format.md)
- [Postman Collection JSON 仕様書](./collection-json.md)
- [Postman Environment JSON 仕様書](./environment-json.md)

---

## 1. 概要・設計原則

- **直接編集可能なテキストバッファ**: 専用 TUI フォームや入力モーダルは設けず、通常の Neovim バッファ（`filetype=toml`）をそのまま編集し、カーソル位置のリクエストを直接実行できる体験を提供します。
- **2 通りのファイル運用**:
  - **スタンドアロン `.toml`**: 手書き・管理された `.toml` ファイルを直接編集・実行。
  - **`collection.json` の透過編集**: `:PostofficeOpen` または `postoffice://` URI で開いた `*.postman_collection.json` を TOML バッファとして透過的に編集し、保存時に元 JSON へ非破壊マージで書き戻します（通常の `:e *.json` は生 JSON のまま開きます）。
- **Lua と Go CLI の明確な責務分離**:
  - **Neovim (Lua 層)**: エディタ統合（仮想バッファ・コマンド・キーマップ）、`vim.treesitter` によるカーソル位置の `[[request]]` 特定、`vim.system` による非同期実行、環境選択 UI、レスポンスバッファ表示、クリップボード/レジスタ操作を担当。
  - **Go CLI バイナリ**: JSON <-> TOML の非破壊変換、コメントアウトされた `disabled` 項目の解析・復元、変数スコープ解決と動的変数生成、`auth` 継承解決、`net/http` + `httptrace` による HTTP 実行および `curl -v` 相当トレース収集、`curl` コマンド生成を担当。
- **段階的拡張を前提とした設計**: 初期フェーズでは主要機能（変換・実行・基本認証・主要ボディ・環境変数・Verbose トレース・`curl` コピー）を堅牢に実装し、将来的に `prerequest` / `test` スクリプトや高度な認証方式を追加しやすい疎結合なモジュール構成にします。

---

## 2. リポジトリ・ディレクトリ構成（モノレポ）

```text
postoffice.nvim/
├── plugin/
│   └── postoffice.lua          # コマンド定義・BufReadCmd/BufWriteCmd autocmd 登録
├── lua/
│   └── postoffice/
│       ├── init.lua            # エントリポイント・setup(opts)・公開 API
│       ├── config.lua          # デフォルト設定と設定マージ
│       ├── buffer.lua          # postoffice:// 仮想バッファ・透過読み書き制御
│       ├── treesitter.lua      # toml パーサーによる [[request]] 特定
│       ├── cli.lua             # Go CLI バイナリ探索・vim.system 非同期/同期呼び出し
│       ├── env.lua             # environment / globals ファイル検出・選択状態管理
│       ├── vars.lua            # バッファ変数解決・補完候補・ホバー用パーサー
│       ├── diagnostics.lua     # vim.diagnostic による未定義/無効化 {{var}} 警告
│       ├── completion.lua      # omnifunc による {{var}} 補完
│       ├── hover.lua           # :PostofficeHover フローティング表示
│       ├── lsp.lua             # インプロセス LSP サーバー (textDocument/hover)
│       ├── picker.lua          # :PostofficeRequests ピッカー
│       ├── response.lua        # 分割ウィンドウ・winbar・5ビュー切替表示
│       ├── saved_responses.lua # item.response 閲覧・保存 (:PostofficeSavedResponses / :PostofficeSaveResponse)
│       └── curl.lua            # :PostofficeCopyCurl 実行・レジスタコピー
├── cli/
│   ├── go.mod
│   ├── cmd/
│   │   └── postoffice/
│   │       └── main.go         # サブコマンドルーティング・CLI エントリポイント
│   └── internal/
│       ├── postman/            # Collection / Environment / Globals JSON モデル (v2.0/v2.1)・ローカル状態管理
│       ├── tomlconv/           # JSON <-> TOML 変換・非破壊マージ・コメント disabled 解析
│       ├── vars/               # スコープ解決・再帰展開・動的変数・secret マスク
│       ├── auth/               # 認証継承解決 (全11方式)
│       ├── script/             # Goja ベース pm.* スクリプトランタイム (prerequest / test)
│       ├── savedresp/          # 保存済みレスポンス (item.response) の一覧・原子的保存
│       ├── httpexec/           # net/http + httptrace 実行・curl -v 相当トレース生成
│       └── curlgen/            # シェルエスケープ済み curl コマンド生成
├── bin/                        # ローカルビルド済みバイナリ格納先（.gitignore 対象）
└── spec/                       # 仕様書群
```

---

## 3. 透過編集フロー（`postoffice://` URI / `:PostofficeOpen`）

通常の `:e foo.postman_collection.json` は従来通り生 JSON ファイルとして開きます。TOML による透過編集は明示的なトリガーでのみ開始します。

### 3.1 開くトリガー

1. `:PostofficeOpen [path]`
   - 引数 `[path]` を指定した場合はその JSON ファイルを対象とします。
   - 引数を省略した場合、現在開いているバッファが `.json` ファイルであればそのファイルパスを対象とし、現在のウィンドウ（または設定に応じたバッファ）で `postoffice://<abs_path>` を開きます。
2. `:e postoffice:///abs/path/to/foo.postman_collection.json`
   - URI スキーム `postoffice://` を直接開きます。

### 3.2 `BufReadCmd`（読み込み・JSON -> TOML 展開）

1. `plugin/postoffice.lua` に登録された `BufReadCmd`（パターン `postoffice://*`）が発火します。
2. URI から元 JSON の絶対パスを抽出し、存在確認と正規化を行います。
3. Go CLI の `postoffice convert json-to-toml --source <json_path>` を実行し、変換された TOML テキストをバッファへ書き込みます。
4. バッファオプションを以下のように設定します。
   - `buftype = "acwrite"`（Neovim の通常ファイル書き込みを抑止し、`BufWriteCmd` へ委譲）
   - `filetype = "toml"`（Treesitter ハイライトおよびカーソル位置判定を有効化）
   - `modified = false`
   - バッファ変数 `vim.b.postoffice_source_json = <abs_path>` および `vim.b.postoffice_base_dir = <dirname(abs_path)>` を保持。

### 3.3 `BufWriteCmd`（保存・TOML -> JSON 非破壊書き戻し）

1. `:w` 実行時に `BufWriteCmd`（パターン `postoffice://*`）が発火します。
2. 現在のバッファ内容全体（`nvim_buf_get_lines`）を stdin として `postoffice convert toml-to-json --source <json_path>` を呼び出します。
3. CLI 側で元 JSON との非破壊マージおよびバリデーションが成功したら、一時ファイルへ書き出した上で `rename` による原子的書き込みを元 JSON パスに対して行います（CLI が stdout に JSON を返し Lua 側で原子書き込みするか、CLI `--in-place` 相当の原子的更新を行います。仕様としては CLI は stdout 出力を基本とし、Lua 側または CLI 側の原子的置換で元ファイル破損を防ぎます）。
4. 書き込み成功時のみ `vim.bo[buf].modified = false` に戻し、保存完了を通知します。変換エラー（TOML 構文エラーや排他指定違反など）が発生した場合は元 JSON を上書きせず、`modified` を維持したままエラー詳細を通知します。

### 3.4 外部変更とリロード

- `:e!` 実行時は `BufReadCmd` により元 JSON から再度 TOML を生成して読み込みます。
- 実行時（`:PostofficeRun` / `:PostofficeCopyCurl`）はディスク保存の有無に関わらず **現在のバッファ上の未保存 TOML 内容** をそのまま Go CLI へ渡して処理します。

---

## 4. Treesitter によるカーソル位置特定

### 4.1 必須要件と前提チェック

- **Neovim >= 0.10** および **Treesitter の `toml` パーサー** を必須とします。
- 実行時に `vim.treesitter.get_parser(bufnr, "toml")` が取得できない場合は、自動フォールバックは行わず、`:TSInstall toml` 等による導入案内を含む明確なエラー通知を出して処理を中断します。

### 4.2 `request_index` の算出ロジック

TOML 文法上、`[[request]]` は `table_array_element` ノードとして解析され、後続の `[request.headers]` や `[request.body]` などのサブテーブルは同じ `[[request]]` ブロック（論理セクション）に論理上紐づきます（Treesitter の構文木上はルート `document` 直下に `table_array_element` と `table` が兄弟ノードとして並ぶ点に注意が必要です）。

そのため、以下のアルゴリズムで 0-based の `request_index` を一意に特定します。

1. `vim.treesitter.get_parser(bufnr, "toml"):parse()` で最新の構文木を取得します。
2. ルートノード（`document`）直下の子ノードを先頭から走査し、ヘッダ名が `request` である `table_array_element` ノード（すなわち `[[request]]`）の開始行をすべて収集してリスト化します（出現順にインデックス `0, 1, 2, ...`）。
   - 各 `[[request]]` ブロックの有効行範囲は、「自身の `[[request]]` の開始行」から「次の `[[request]]`、または別のトップレベルセクション（`[collection]` / `[[folder]]` 等、キー先頭が `request.` ではないテーブル）の開始行の直前」までとします。
3. 現在のカーソル行（0-based）が含まれる `[[request]]` ブロックを探索します。
   - **一致した場合**: その `request_index`（0-based）を確定します。
   - **どの `[[request]]` 範囲にも含まれない場合**（例: `[collection]` や `[[folder]]`、ファイル先頭のコメント行など）: 実行対象リクエストが特定できない旨を警告通知し、リクエストは送信しません。
4. 取得した `request_index` とバッファ全体のテキスト（`nvim_buf_get_lines`）を Go CLI へ渡します。

---

## 5. Go CLI サブコマンド・入出力契約（JSON over stdin/stdout）

Go CLI（`postoffice`）は単発実行のステートレスなコマンドラインツールとして設計し、Neovim からは `vim.system` で非同期に呼び出します。

### 5.1 共通入出力規約

- **正常時**: 終了コード `0` を返し、結果を指定フォーマット（JSON またはテキスト）で `stdout` に出力します。
- **エラー時**: 終了コード `1`（バリデーション/構文エラー等は `2` で区別可）を返し、`stderr` に以下の統一エラー JSON を出力します。

```json
{
  "error": {
    "code": "INVALID_TOML",
    "message": "TOML の解析に失敗しました: line 24: ...",
    "line": 24
  }
}
```

### 5.2 サブコマンド一覧

#### 1. `postoffice convert json-to-toml`
`collection.json` を TOML テキストへ変換します。

- **引数**:
  - `--source <path>`: 元 `collection.json` のパス（必須）
- **入力**: なし
- **出力 (`stdout`)**: 変換された TOML テキスト

#### 2. `postoffice convert toml-to-json`
TOML テキストを Postman Collection v2.1.0 JSON へ変換します。`--source` を指定した場合は元 `collection.json` との非破壊マージを行い、省略した場合は新規コレクション JSON を生成します。

- **引数**:
  - `--source <path>`: マージ基準となる元 `collection.json` のパス（任意）
  - `--input <path>`: 入力 TOML ファイルのパス（任意、省略時は `stdin`、上限 16 MB）
  - `--output <path>`: 出力 JSON ファイルのパス（任意、省略時は `stdout`）
  - `--force`: `--output` 指定時に既存ファイルの上書きを許可するフラグ（任意、未指定時は既存ファイルがあると `FILE_EXISTS` エラー・終了コード `1`）
  - `--name <name>`: `[collection].name` および `--source` の既存 `info.name` が未設定／空のときに使用する `info.name` フォールバック（任意）
- **入力**: `--input` ファイルまたは `stdin` の TOML テキスト（上限 16 MB）
- **出力**: `--output` ファイルまたは `stdout` の Postman Collection v2.1.0 JSON テキスト
- **エラーコード**: `FILE_EXISTS`（`--output` 既存かつ `--force` 未指定時、終了コード `1`）等

#### 3. `postoffice run`
指定インデックスの `[[request]]` を変数展開・認証解決した上で HTTP 実行し、レスポンスとトレース情報を返します。

- **引数**:
  - `--index <n>`: 実行対象 `[[request]]` の 0-based インデックス（必須）
  - `--env <path>`: アクティブな `*.postman_environment.json` パス（任意）
  - `--globals <path>`: `*.postman_globals.json` パス（任意）
  - `--source <path>`: 元 `collection.json` パス（ローカル状態キーの決定等に使用、任意）
  - `--state-dir <dir>`: `prerequest` / `test` スクリプトによる変数変更のローカル永続化ディレクトリ（任意）
  - `--base-dir <dir>`: `body.mode = "file"` や `formdata` の相対ファイルパス解決基準ディレクトリ（任意、デフォルトはカレントディレクトリ）
  - `--timeout <ms>`: リクエスト全体のタイムアウト（ミリ秒、デフォルト `30000`）
  - `--max-redirects <n>`: 許可する最大リダイレクト回数（`<= 0` で無効、上限 `50`、デフォルト `10`）
  - `--insecure`: TLS 証明書検証スキップフラグ（任意）
  - `--allow-collection-insecure`: コレクション側の `strict_ssl = false` による TLS 検証スキップを許可するフラグ（任意）
  - `--allow-external-files`: `base_dir` 外（絶対パス・`..`・外部 symlink）へのファイルボディ／`formdata` 参照を許可するフラグ（任意）
  - `--disable-scripts`: `prerequest` / `test` スクリプト実行をスキップするフラグ（任意）
  - `--max-inline-body-bytes <bytes>`: レスポンスボディを JSON/Verbose へインライン表示する上限バイト数（デフォルト `262144`、`<= 0` でインライン上限無効）
  - `--max-response-bytes <bytes>`: レスポンスボディ全体のストリーミング読み取り上限バイト数（デフォルト `52428800` = 50 MB、`<= 0` 指定時は既定 50 MB を適用）
  - `--response-body-dir <dir>`: バイナリまたはサイズ上限超過レスポンスボディの書き出し先ディレクトリ（任意、デフォルトはユーザー専用キャッシュディレクトリ配下の `postoffice/responses`、`0700`・シンボリックリンク／所有者検証あり）
  - `--response-body-cleanup`: `response-body-dir` 内の古いレスポンスファイルの自動クリーンアップを有効化（Lua 側はデフォルトキャッシュディレクトリ使用時のみ自動付与）
  - `--response-body-max-age-days <days>`: 自動クリーンアップの最大保持日数（デフォルト `7`、`<= 0` で日数制限無効）
  - `--response-body-max-files <count>`: 自動クリーンアップの最大保持件数（デフォルト `100`、`<= 0` で件数制限無効）
  - `--response-body-extra-extensions <exts>`: デフォルトの拡張子ホワイトリストに追加で許可する拡張子のカンマ区切りリスト（例: `.html,.svg`）
- **入力 (`stdin`)**: バッファ上の TOML テキスト
- **出力 (`stdout`)**: 以下のレスポンス JSON

```json
{
  "status_code": 200,
  "status_text": "200 OK",
  "proto": "HTTP/2.0",
  "duration_ms": 142,
  "timings": {
    "dns_ms": 12,
    "tcp_ms": 18,
    "tls_ms": 34,
    "ttfb_ms": 68,
    "total_ms": 142
  },
  "size_bytes": 512,
  "content_type": "application/json; charset=utf-8",
  "headers": [
    { "key": "Content-Type", "value": "application/json; charset=utf-8" }
  ],
  "body": "{\"ok\":true}",
  "body_file": "",
  "is_binary": false,
  "request": {
    "method": "POST",
    "url": "https://api.example.com/v1/users",
    "headers": [
      { "key": "Authorization", "value": "Bearer ********" },
      { "key": "Content-Type", "value": "application/json" }
    ],
    "body": "{\n  \"name\": \"alice\"\n}"
  },
  "verbose": "*   Trying 93.184.216.34:443...\n* Connected to api.example.com ...\n> POST /v1/users HTTP/2\n> Authorization: Bearer ********\n...",
  "verbose_body_range": {
    "start_line": 12,
    "end_line": 14
  },
  "warnings": [
    "未定義の変数があります: {{optional_flag}}"
  ],
  "tests": [
    { "name": "status is 200", "passed": true }
  ],
  "console_logs": [
    { "level": "log", "message": "hello" }
  ],
  "script_errors": []
}
```

#### 4. `postoffice curl`
指定インデックスの `[[request]]` から実行可能な `curl` コマンド文字列を生成します。

- **引数**:
  - `--index <n>`: 対象 `[[request]]` の 0-based インデックス（必須）
  - `--env <path>`: アクティブ環境 JSON パス（任意）
  - `--globals <path>`: Globals JSON パス（任意）
  - `--source <path>`: 元 `collection.json` パス（任意）
  - `--state-dir <dir>`: ローカル永続化ディレクトリ（任意）
  - `--base-dir <dir>`: ファイルボディ相対パス解決用ディレクトリ（任意）
  - `--insecure`: TLS 証明書検証スキップフラグ（`-k` 付与、任意）
  - `--allow-collection-insecure`: コレクション側の `strict_ssl = false` を許可するフラグ（任意）
  - `--allow-external-files`: `base_dir` 外へのファイル参照を許可するフラグ（任意）
  - `--allow-side-effects`: `curl` 生成時に `prerequest` スクリプト実行および OAuth2 トークン取得通信を許可するフラグ（任意、デフォルト無効）
  - `--shell <mode>`: 引用符エスケープの対象シェル（`auto` | `posix` | `powershell`、デフォルト `auto`）
  - `--mask-secrets`: `type: "secret"` の変数値を `********` にマスクして出力するフラグ（任意）
- **入力 (`stdin`)**: バッファ上の TOML テキスト
- **出力 (`stdout`)**: シェルエスケープ済みの `curl` コマンド文字列（複数行または整形済み）

#### 5. `postoffice responses`
`collection.json` 内の保存済みレスポンス（`item.response`）の取得・追記を行います。

- **サブコマンド**: `list` | `save`
- **共通引数**:
  - `--source <path>`: 対象 `collection.json` のパス（必須）
  - `--id <id>`: 対象リクエストアイテムの `id`（`--id` または `--index` のいずれか必須）
  - `--index <n>`: 対象リクエストの 0-based インデックス（`--id` 優先）
- **`responses list`**:
  - **入力**: なし
  - **出力 (`stdout`)**: Neovim `response.show()` 互換の保存済みレスポンス配列 JSON
- **`responses save`**:
  - **追加引数**: `--name <name>`（保存するレスポンス名、省略時は入力 JSON の `name` または `status_text`）
  - **入力 (`stdin`)**: 保存するレスポンス JSON オブジェクト（`status_code`, `status_text`, `proto`, `duration_ms`, `size_bytes`, `content_type`, `headers`, `body`, `is_binary`, `request` 等）
  - **出力 (`stdout`)**: 保存されたレスポンス JSON（機密ヘッダは自動マスクされ、マスク実施時は `warnings` に記録）

---

## 6. HTTP 実行エンジンおよび `curl -v` 相当 Verbose トレース設計

Go 標準の `net/http` に `net/http/httptrace.ClientTrace`、カスタム `http.RoundTripper`、および `http.Client.CheckRedirect` フックを組み合わせ、通信の詳細と実送受信データを記録します。

### 6.1 `verbose` ログの出力形式

`curl -v` に馴染みやすい接頭辞ルールでフォーマットします。

- `* ` 接頭辞: 接続・解決・TLS・タイミングメタ情報
  - DNS 解決開始・完了および解決された IP アドレス群
  - TCP 接続の試行先 `IP:Port` と接続結果
  - TLS ハンドシェイク情報（プロトコルバージョン、暗号スイート、ALPN ネゴシエーション結果、サーバ証明書の Subject CN と有効期限）
  - タイミングサマリ（DNS / TCP / TLS / TTFB / Total）およびリダイレクト追跡通知
- `> ` 接頭辞: 実際の送信リクエスト
  - リクエストライン（例: `> POST /v1/users HTTP/1.1` または HTTP/2 相当情報）
  - `Host` および送信リクエストヘッダ全行（`type: "secret"` に由来する値が含まれる場合はマスク済み）
  - 空行の後に送信リクエストボディ（テキストかつ一定サイズ以下の場合に出力。`file` / バイナリ / `formdata` のファイルパートや巨大ボディは `<binary data: N bytes>` のようにサイズ要約を出力）
- `< ` 接頭辞: 実際の受信レスポンス
  - ステータスライン（例: `< HTTP/2.0 200 OK`）
  - 受信レスポンスヘッダ全行（複数行の `Set-Cookie` 等も順序通りに記録）
  - 空行（`<`）の直後（`* Timings:` の直前）に、インライン表示対象テキストレスポンスの整形済みボディを `< ` 接頭辞**なし**で記録します（機密値はマスク済み）。Neovim 側では `verbose_body_range` で示される行区間を接頭辞ハイライトの対象外にします。
  - バイナリレスポンスまたはインライン上限超過レスポンスをファイルへ書き出した場合は、ボディ全文の代わりに `* Binary response (...)` / `* Response body (...) exceeded inline limit (...)` および `* Saved to: <filepath>` を記録します。
- **リダイレクト時の挙動**:
  - リダイレクトが発生した場合、各ホップの `>`（リクエスト）と `<`（3xx レスポンス）および `* Issue another request to this URL: ...` を時系列で記録します。

### 6.2 レスポンスボディの整形・バイナリ判定・ファイル書き出し

- レスポンスの `Content-Type` が `application/json` や `+json` の場合、またはテキストとして有効な JSON の場合は、インライン表示時（Body ビューおよび Verbose ビュー）にインデント整形（`size_bytes` は元の生バイト長を保持）を行います。
- レスポンスボディはサイズに関わらず常に 32 KB チャンクのストリーミングで読み取り、全体上限 `max_response_bytes`（デフォルト `52428800` bytes = 50 MB）を超過した場合は即座に読み取りを中断・不完全ファイルを削除してエラーを返します（`max_inline_bytes <= 0` 指定時も全体上限は常に適用されます）。
- 先頭最大 512 バイト（UTF-8 マルチバイト境界補正あり）でバイナリ判定を行い、バイナリコンテンツ（画像・PDF・ZIP 等、または非 UTF-8 制御文字を含むデータ）の場合は `is_binary: true` として即座にファイルストリーミング書き出しへ切り替え、`body_file` に保存先パスを返します。
- テキストコンテンツでも累計バイト数が `max_inline_bytes`（デフォルト `262144` bytes = 256 KB、`<= 0` でインライン上限無効）を超えた時点で、メモリに溜め込まずファイルへのストリーミング書き出しへ切り替え、`body` は空にして `body_file` に保存先パスを返します。Body / Verbose ビューではサイズ・Content-Type・`gf` で開ける保存先ファイルパスを案内します。
- `test` スクリプト実行時の `pm.response.text()` / `pm.response.json()` 用ボディ読み込み上限は 4 MB とし、4 MB 以下のテキストオフロード時のみファイルから読み込んで利用可能にします（バイナリまたは 4 MB 超では警告を出しつつ `code` / `status` / `headers` / `responseSize` は維持）。また CLI の標準入力読み込みは 16 MB、`body.mode = "file"` / `formdata` の送信ファイル読み込みは 50 MB を上限とします。
- **出力先・ファイル命名規則**:
  - 既定ディレクトリはユーザー専用キャッシュディレクトリ配下の `postoffice/responses`（Lua 側は `stdpath("cache")/postoffice/responses`、CLI 単体時は `os.UserCacheDir()` 配下、`setup({ response_body = { output_dir = ... } })` で変更可能、未存在時は `0700` で自動作成しシンボリックリンク・所有者・他ユーザー書き込み権限を検証）。
  - ファイル名は `<YYYYMMDD-HHMMSS>_<METHOD>_<リクエスト名(なければURLパス)>.<推定拡張子>`（サニタイズ済み、`Content-Disposition` または `Content-Type` から拡張子推定、安全なホワイトリスト + `extra_extensions` 外は `.bin` / `.txt` へフォールバック、同秒衝突時は `-1`, `-2` を付与）とします。デフォルトキャッシュディレクトリ使用時は既定で 7 日 / 100 件を超えた古いキャッシュファイルを自動削除します。

---

## 7. 環境変数・機密値管理

[Postman Environment JSON 仕様書](./environment-json.md) に完全準拠します。

### 7.1 環境ファイルの検出と選択

- **自動検出**: Lua 層で編集中ファイルの親ディレクトリからプロジェクトルート方向（または作業ディレクトリ配下）を検索し、`*.postman_environment.json` と `*.postman_globals.json` を検出します（`*.postman_environment.local.json` は単体候補には出さず、対応する本体ファイルのオーバーライドとして扱います）。
- **環境切替 UI**: `:PostofficeEnv` コマンドで `vim.ui.select` を開き、アクティブ環境（または「環境なし」）を選択します。選択状態はバッファ単位で保持し、未選択バッファ向けの既定値は同一 `.git` プロジェクトルート（Git 管理外では `base_dir`）単位で分離して保持します。

### 7.2 ローカルオーバーライドと変数解決

- Go CLI は指定された `--env <foo.postman_environment.json>` を読み込む際、同ディレクトリに `<foo>.postman_environment.local.json` が存在すれば自動で読み込み、`key` 単位で値を上書きマージします（`enabled: false` の扱いも仕様通り）。
- **スコープ優先順位**（低い順 -> 高い順）:
  1. Global（`*.postman_globals.json`）
  2. Collection（`[collection.variables]`）
  3. Folder（適用対象 `[[folder]]` 階層の `[folder.variables]`。外側から内側へ上書き）
  4. Environment（選択中の環境 JSON + `.local.json`）
  5. Path Variables（`[request.path_variables]` の `:param` 展開）
- **動的変数**: `{{$guid}}`, `{{$randomUUID}}`, `{{$timestamp}}`, `{{$isoTimestamp}}`, `{{$randomInt}}`, `{{$randomEmail}}` 等の `{{$...}}` 構文を実行のたびに評価します。
- **エッジケース**:
  - 未定義または `enabled: false` の変数は `{{var}}` リテラルのまま残し、`warnings` に記録します（Neovim 側で `vim.notify(..., vim.log.levels.WARN)` 表示）。
  - 変数値の再帰展開は最大深度（例: 10 回）と循環参照検知により無限ループを防止します。

### 7.3 機密値（`type: "secret"`）の保護

- Environment / Globals 内で `type: "secret"` とマークされた変数の解決値は「機密値」として追跡します。
- **マスク対象**: `postoffice run` 出力 JSON 内の `request`（送信詳細）、`verbose`（`curl -v` トレース）、およびエラーメッセージ・ログでは、該当する値（Basic 認証等でエンコードされた結果も含め、機密変数を含む認証ヘッダ値全体または該当文字列）を `********` に置換します。
- **`curl` コマンド生成**:
  - `:PostofficeCopyCurl`（`!` なし）: 手元ですぐ実行できるよう展開済みの実値を埋め込んだ `curl` コマンドをレジスタ（`+` および `""`）へコピーします。
  - `:PostofficeCopyCurl!`（`!` 付き）: 共有・貼り付け用途向けに `--mask-secrets` を付与し、`type: "secret"` の値を `********` にマスクした `curl` コマンドをコピーします。

---

## 8. レスポンス表示 UI 仕様

### 8.1 ウィンドウとバッファ管理

- 実行結果は分割ウィンドウ（設定により `vsplit` または `split`、デフォルト `vsplit`）に **単一の読み取り専用バッファ**（`buftype = "nofile"`, `bufhidden = "hide"`, `swapfile = false`, `modifiable = false`）として表示します。
- 2 回目以降の実行では新しい分割を増やさず、既存のレスポンスバッファを再利用して内容を更新します（ウィンドウが閉じられていれば再度開きます）。

### 8.2 `winbar` 表示

レスポンスウィンドウの `winbar` には、現在のレスポンス概要とアクティブビューを常時表示します。

- 表示要素:
  - **HTTP ステータス**: 例 `200 OK`（2xx / 3xx / 4xx / 5xx でハイライトグループを色分け）
  - **応答時間**: 例 `142 ms`
  - **レスポンスサイズ**: 例 `512 B` / `14.2 KB`
  - **アクティブビューと切替ヒント**: 例 `[Body]  Headers  Request  Verbose`

### 8.3 ビュー切替仕様

レスポンスバッファに保持された最新レスポンスデータを使い、API 再送信なしでバッファローカルキーマップにより以下ビューを瞬時に切り替えます（`Tests` ビューは `tests`, `console_logs`, `script_errors` のいずれかが存在する場合のみ `winbar` タブに表示）。

| ビュー名 | デフォルトキー | 内容 | `filetype` / ハイライト |
| :--- | :--- | :--- | :--- |
| **Body**（初期表示） | `1` | 整形済みレスポンスボディ | `Content-Type` に応じて `json`, `xml`, `html`, `yaml`, `javascript`, `text` 等を設定 |
| **Headers** | `2` | HTTP ステータスラインと受信ヘッダ一覧（`Key: Value`） | `http` |
| **Request** | `3` | 変数展開・認証解決後の送信リクエスト詳細（`secret` マスク済み） | `http` |
| **Verbose** | `4` | `curl -v` 相当の raw トレースログ（`*` / `>` / `<` 行） | `postoffice_verbose`（トレース行の接頭辞に応じた軽量ハイライト） |
| **Tests** | `5` | `pm.test` 結果・`console` ログ・スクリプトエラー（出力あり時） | `postoffice_tests` |

- その他共通のバッファローカル操作: `s` で最新レスポンスを `collection.json` へ保存、`q` でレスポンスウィンドウを閉じる、`Tab` / `S-Tab` でビューを巡回切替する。

---

## 9. コマンド・キーマップ・設定 (`setup(opts)`)

### 9.1 ユーザーコマンド一覧

| コマンド | 引数 / 修飾 | 動作 |
| :--- | :--- | :--- |
| `:PostofficeOpen [path]` | `[path]` 任意 | 指定 JSON（省略時は現在バッファの JSON）を `postoffice://` 仮想バッファとして TOML 透過編集で開く |
| `:PostofficeExport[!] [path]` | `[path]` 任意 / `!` 任意 | 現在の TOML バッファ（未保存編集含む）を Postman Collection v2.1.0 JSON へエクスポート（`!` 付きで既存ファイル上書き） |
| `:PostofficeRun` | なし | カーソル位置の `[[request]]` を特定し、非同期で HTTP リクエストを実行してレスポンスを表示 |
| `:PostofficeEnv` | なし | `vim.ui.select` でアクティブな `environment.json` を選択・切替 |
| `:PostofficeCopyCurl` | `!` 任意 | カーソル位置の `[[request]]` を `curl` コマンドとしてレジスタ（`+`, `""`）にコピー（`!` 付きで `secret` マスク） |
| `:PostofficeResponse` | なし | 直近のレスポンスバッファを再表示（開いていればトグル/フォーカス） |
| `:PostofficeHover` | なし | カーソル位置の `{{var}}` 変数解決情報をフローティングウィンドウで表示 |
| `:PostofficeRequests` | なし | バッファ内の `[[request]]` 一覧ピッカーを開き、選択したリクエスト行へジャンプ |
| `:PostofficeDiagnostics` | なし | 現在バッファの未定義・無効化 `{{var}}` 診断（`vim.diagnostic`）を手動再評価 |
| `:PostofficeSavedResponses` | なし | カーソル位置の `[[request]]` に保存された `item.response` 例を一覧選択して表示 |
| `:PostofficeSaveResponse [name]` | `[name]` 任意 | 直近の実行レスポンスを `collection.json` の `item.response` へ保存（機密ヘッダ自動マスク） |

### 9.2 `require("postoffice").setup(opts)` 設定構造

```lua
require("postoffice").setup({
  -- nil の場合は bin/postoffice（Windows は bin/postoffice.exe）または PATH 上から自動解決
  cli_path = nil,

  -- レスポンスウィンドウの分割方向: "vsplit" | "split"
  split_direction = "vsplit",

  -- HTTP リクエスト既定タイムアウト（ミリ秒）
  timeout_ms = 30000,

  -- 許可する最大リダイレクト回数 (0 で無効、上限 50)
  max_redirects = 10,

  -- TLS 検証スキップ（自己署名証明書開発環境向け）
  insecure = false,

  -- コレクション側の strict_ssl = false 許可
  allow_collection_insecure = false,

  -- base_dir 外のファイル参照許可
  allow_external_files = false,

  -- :PostofficeCopyCurl の対象シェル ("auto" | "posix" | "powershell")
  curl_shell = "auto",

  -- 未定義・無効化 {{var}} のリアルタイム診断設定
  diagnostics = {
    enabled = true,
  },

  -- インプロセス LSP サーバー設定 (textDocument/hover)
  lsp = {
    enabled = true,
    hover = true,
  },

  -- スクリプト実行ポリシー ("ask" | true | false)
  scripts = {
    enabled = "ask",
  },

  -- 環境ファイルを探索する追加ディレクトリ（nil 時は編集中ファイルから上位探索）
  env_search_dirs = nil,

  -- 大きいテキストレスポンスやバイナリレスポンスのファイル書き出し設定
  response_body = {
    max_inline_bytes = 262144,
    max_response_bytes = 52428800,
    output_dir = nil,
    max_age_days = 7,
    max_files = 100,
    extra_extensions = {},
  },

  -- レスポンスバッファ内のローカルキーマップ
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

---

## 10. ビルド・配布および段階的拡張ロードマップ

### 10.1 ビルド・バイナリ解決方針

- **配布方式（プリビルド自動ダウンロード＋ローカル Go ビルドフォールバック）**:
  ```lua
  {
    "kokardy/postoffice.nvim",
    build = "./scripts/install.sh", -- Windows: "powershell -NoProfile -ExecutionPolicy Bypass -File scripts/install.ps1"
    opts = {},
  }
  ```
  - `scripts/install.sh` / `scripts/install.ps1` は GitHub Releases（`POSTOFFICE_VERSION` 指定・HEAD タグ・`releases/latest` の順で解決）から対象 OS/アーキテクチャ向けアーカイブと `checksums.txt` を取得し、SHA256 検証およびアーカイブ内容検証を通過したバイナリのみ `bin/postoffice`（Windows は `bin/postoffice.exe`）へ原子的に配置します。
  - 取得失敗や非対応プラットフォーム時は `scripts/build.sh` / `scripts/build.ps1` によるローカル Go ビルドへフォールバックします（SHA256 不一致やアーカイブ異常時はフォールバックせず即エラー終了）。`POSTOFFICE_FROM_SOURCE=1` 指定時は直接ソースビルドを実行します。
- **バイナリ解決優先順位**:
  1. `setup({ cli_path = ... })` で明示指定されたパス
  2. プラグインルート配下の `bin/postoffice`（Windows では `bin/postoffice.exe`）
  3. システム `PATH` 上の `postoffice`（Windows では作業ディレクトリ配下の実行を拒否）
- **GitHub Releases 自動生成**: `.github/workflows/release.yml` により `v*` タグの push 時に linux/darwin/windows (`amd64`/`arm64`) 計 6 プラットフォームのアーカイブと `checksums.txt` を自動公開します。

### 10.2 段階的拡張ロードマップ

| フェーズ | 状態 | 対象機能 |
| :--- | :--- | :--- |
| **初期フェーズ** | 実装済み | `collection.json` (v2.0/v2.1) <-> TOML 非破壊変換、`postoffice://` 透過編集、Treesitter による `[[request]]` 特定と実行、認証（`noauth` / `bearer` / `basic` / `apikey` と継承）、ボディ全 5 モード（`raw` / `urlencoded` / `formdata` / `graphql` / `file`）、環境変数（`.local.json` / `globals` / 動的変数 / `secret` マスク）、4 ビューレスポンス表示（Body / Headers / Request / `curl -v` 相当 Verbose）、`:PostofficeCopyCurl` |
| **拡張フェーズ 1** | 実装済み | `prerequest` / `test` スクリプト実行（Go CLI 内 `goja` による `pm.*` 互換ランタイム、Collection -> Folder -> Request の実行順遵守、Current Value のローカル状態永続化、`Tests` ビュー） |
| **拡張フェーズ 2** | 実装済み | 高度な認証方式（`awsv4`, `oauth2`, `digest`, `oauth1`, `ntlm`, `hawk`, `edgegrid`）、保存済みレスポンス（`item.response`）の閲覧・保存、`protocolProfileBehavior`（`followRedirects` 等）の反映 |
| **拡張フェーズ 3** | 実装済み | `vim.diagnostic` による未定義/無効化 `{{var}}` のリアルタイム警告、変数名の補完（`omnifunc`）・ホバー表示（`:PostofficeHover`・インプロセス LSP `textDocument/hover`）、リクエストピッカー（`:PostofficeRequests`） |

### 10.3 インプロセス LSP 統合（`lua/postoffice/lsp.lua`）

- キーマップ（`K` 等）をプラグイン側で固定せず、Neovim 標準の `vim.lsp.buf.hover()` および外部 LSP ホバー UI プラグインと連携するため、`vim.lsp.start()` の Lua 関数 `cmd` でインプロセス LSP クライアント（名前: `"postoffice"`）を起動します。
- 公開 capability は `hoverProvider = true`, `textDocumentSync = 0`（インメモリバッファを直接参照）, `positionEncoding`（クライアントが `"utf-8"` に対応していれば `"utf-8"`、なければ `"utf-16"`）に限定します。
- 対象バッファは `postoffice://`（`postoffice://response` を除く）および `[collection]` / `[[folder]]` / `[[request]]` のいずれかを含む `.toml` バッファ（`vars.has_postoffice_sections()` 基準）。既存 `omnifunc` / `diagnostics` の条件（`[[request]]` 必須）は維持します。
- `{{var}}` 上では Markdown `contents` と `range` を返し（コメント行内を含む）、`{{var}}` 以外では `nil` を返して `taplo` 等の他 LSP に譲ります。
- `setup({ lsp = { enabled = false } })` / `hover = false` で停止・無効化でき、再度有効化するとロード済み対象バッファへ再アタッチします。
