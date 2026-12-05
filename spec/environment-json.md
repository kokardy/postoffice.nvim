# Postman Environment JSON 仕様書 (`environment.json`)

本ドキュメントは、`postoffice.nvim` が互換対応する **Postman Environment JSON**（および関連する **Globals JSON**・変数解決仕様）をまとめたものです。

---

## 1. 概要

- **役割**: 開発（local）・検証（staging）・本番（production）など環境ごとに切り替える変数セット（ベース URL、認証トークン、API キーなど）を JSON ファイルとして保持・交換するための形式です。
- **一般的なファイル命名**:
  - Environment: `*.postman_environment.json`
  - ローカル上書き用（本リポジトリ `.gitignore` 対象）: `*.postman_environment.local.json`
  - Globals: `*.postman_globals.json`
- **仕様の位置づけ**: Postman Collection v2.1.0 のような独立した公式 JSON Schema URL は公開されていませんが、`postman-collection` SDK の `VariableScope` クラスおよび Postman アプリのエクスポート形式が事実上の標準仕様として機能しています。

---

## 2. ルートオブジェクト構造

エクスポートされた Postman Environment JSON のルートはフラットな JSON オブジェクトです。

| プロパティ | 型 | 必須/任意 | 説明 |
| :--- | :--- | :--- | :--- |
| `id` | `string` | 推奨（UUID 等） | 環境の一意識別子 |
| `name` | `string` | 必須相当 | 環境の表示名（UI の環境セレクタに表示） |
| `values` | `array<EnvironmentVariable>` | 必須 | 環境変数エントリの配列 |
| `_postman_variable_scope` | `string` | 任意（出力時付与） | スコープ種別。Environment では `"environment"`、Globals では `"globals"` |
| `_postman_exported_at` | `string` | 任意（出力時付与） | ISO 8601 形式のエクスポート日時（例: `"2026-12-04T00:00:00.000Z"`） |
| `_postman_exported_using` | `string` | 任意（出力時付与） | エクスポート元のツール・バージョン文字列（例: `"Postman/11.0.0"`） |

### 完全な JSON サンプル

```json
{
  "id": "e532a611-3728-4903-8d07-2fa7847b3192",
  "name": "Production Environment",
  "values": [
    {
      "key": "base_url",
      "value": "https://api.example.com",
      "type": "default",
      "enabled": true
    },
    {
      "key": "api_secret_token",
      "value": "sk_live_example_token",
      "type": "secret",
      "enabled": true
    },
    {
      "key": "legacy_flag",
      "value": "false",
      "type": "default",
      "enabled": false
    }
  ],
  "_postman_variable_scope": "environment",
  "_postman_exported_at": "2026-12-04T00:00:00.000Z",
  "_postman_exported_using": "Postman/11.0.0"
}
```

---

## 3. `values` 配列（変数オブジェクト）の仕様

`values` 配列の各要素が 1 つの環境変数を表します。

| プロパティ | 型 | 必須/任意 | デフォルト | 説明 |
| :--- | :--- | :--- | :--- | :--- |
| `key` | `string` | 必須 | なし | 変数名。リクエスト内で `{{key}}` として参照される |
| `value` | `string` | 必須相当 | `""` | 変数の値（文字列）。数値等も基本的には文字列として格納される |
| `type` | `string` | 任意 | `"default"` | 表示および機密区分（`"default"` または `"secret"`） |
| `enabled` | `boolean` | 任意 | `true` | `false` の場合、変数解決の対象から除外される |

### `type` の取り得る値と扱い
- `"default"`: 通常の平文変数。UI 上でも値がそのまま表示されます。
- `"secret"`: 機密情報向けの変数。Postman UI 上ではマスク表示（伏せ字）されますが、**エクスポート JSON ファイル内には平文文字列として出力される**点に注意が必要です（秘密情報をリポジトリへコミットしない運用が前提となります）。
- `"any"` 等のレガシー値: 古いエクスポートや SDK 出力では `"any"` や未設定が見られることがあります。読み込み時は `"default"` 相当として許容するのが安全です。

補足: 実データでは `description` 等の任意フィールドが要素に含まれる場合があります。

---

## 4. Globals JSON および Postman API レスポンスとの違い

### 4.1 Globals JSON (`*.postman_globals.json`)
- ルート構造と `values` 要素の形式は Environment JSON と同一です。
- `_postman_variable_scope` の値が `"globals"` になります。

### 4.2 Postman REST API (`GET /environments/{id}`) との違い
- エクスポートファイルはルート直下に `id`, `name`, `values` を持ちます。
- 一方、Postman Cloud REST API のレスポンスは `{ "environment": { "id": "...", "name": "...", "values": [...] } }` のように `environment` ラッパーオブジェクトで包まれています。
- ローカルファイル読み込みを主とする場合も、必要に応じてラッパーの有無を判別できると API 取得データの取り込みが容易になります。

---

## 5. Initial Value と Current Value の挙動

Postman 内部では変数ごとに **Initial Value（初期値）** と **Current Value（現在値）** の 2 つが管理されています。

| 観点 | Initial Value | Current Value |
| :--- | :--- | :--- |
| チーム同期 / Cloud 保存 | 同期される | 同期されない（ローカルのみ） |
| JSON エクスポート出力 | **含まれる**（`values[].value` に出力） | **含まれない** |
| リクエスト実行時の参照値 | Current Value 未設定時などに参照 | ローカル実行時は優先使用 |
| スクリプト (`pm.environment.set`) による変更 | 変更されない | 更新される |

### エクスポート・CI 実行時の注意点
- Postman アプリ上で Current Value のみを入力し Initial Value を空のままエクスポートすると、JSON の `"value"` は `""` になります。
- Newman 等の CLI ランナーはエクスポート JSON 内の `"value"` のみを参照するため、Initial Value が空だと変数が空文字として扱われます。

### `postoffice.nvim` における推奨運用
- チーム共有用のテンプレート環境ファイル（`*.postman_environment.json`）には秘密情報を含めない、またはダミー・プレースホルダのみを記載します。
- ローカル専用の秘密値や実行中の動的変更（Current Value 相当）は、`.gitignore` 対象の `*.postman_environment.local.json` やプラグインローカルの状態ストアへ分離して上書きマージできるようにすると安全です。

---

## 6. 変数構文・スコープ優先順位・解決仕様

### 6.1 テンプレート参照構文と展開対象
- **参照構文**: `{{variableName}}`
- **主な展開対象箇所**:
  - URL（`raw`, `protocol`, `host`, `port`, `path`, `query` のキー・値）
  - パス変数（`url.variable` の値）
  - ヘッダ（`key`, `value`）
  - 認証パラメータ（`auth[type]` 内の各 `auth-attribute.value`）
  - リクエストボディ（`raw`, `urlencoded` のキー・値、`formdata` のキー・値、`graphql.query` / `graphql.variables`）

### 6.2 変数スコープの優先順位

同名の変数が複数スコープに存在する場合、**狭いスコープ（下位ほど高優先）** が勝ちます。優先順位は以下の通りです（低い順から高い順）。

1. **Global**（最も広い・最低優先）
2. **Collection**（コレクション JSON の `variable`）
3. **Environment**（選択中の環境 JSON の `values`）
4. **Data**（Collection Runner 等の反復実行時に渡される外部 CSV/JSON データ）
5. **Local**（スクリプト内の `pm.variables.set()` 等で設定された一時変数・最高優先）

加えて、`request.url.variable`（`:id` 形式のパス変数）が定義されている場合、URL パス内の `:id` は `url.variable` から解決され、その値の中に `{{...}}` が含まれる場合は上記の変数スコープで展開されます。

### 6.3 動的変数（Dynamic Variables）
Postman には実行時に値を自動生成する組み込み動的変数（`{{$...}}` 形式）があります。

- 代表例: `{{$guid}}`, `{{$randomUUID}}`, `{{$timestamp}}`, `{{$isoTimestamp}}`, `{{$randomInt}}`, `{{$randomEmail}}`
- リクエスト実行のたびに評価・生成されます。
- ユーザー定義スコープにまったく同じキーが存在する場合はユーザー変数が優先され得るため、ユーザー変数名には `$` プレフィックスを付けないのが原則です。

### 6.4 解決時のエッジケース
- **未定義または `enabled: false` の変数**: 空文字に置換せず、**`{{variableName}}` リテラルのまま残す**のが Postman 互換の標準挙動です。
- **同一 `key` の重複定義**: `values` 配列内に同じ `key` が複数ある場合、有効 (`enabled != false`) なエントリのうち後方に出現する要素を優先（後勝ち）します。
- **ネストした変数展開**: 変数の値にさらに別の `{{other_var}}` が含まれる場合は再帰的に展開します。循環参照（`a -> {{b}} -> {{a}}`）による無限ループを防ぐため、最大展開深度（例: 10 回）または参照済みキーの追跡を実装してください。

---

## 7. `postoffice.nvim` 実装上のガイドライン

1. **ラウンドトリップ互換性**
   - Environment JSON を読み書きする際は、未知のフィールドや `_postman_variable_scope` / `_postman_exported_at` / `_postman_exported_using` 等のメタデータを保持すること。
2. **機密値 (`type: "secret"`) の保護**
   - バッファ表示・補完候補・ステータスライン・フローティングウィンドウ等では `"secret"` 型の値をマスク表示（例: `********`）に切り替えられるようにし、ログやリクエスト履歴ファイルへの平文保存を避けること。
3. **未解決変数の可視化**
   - リクエスト送信前またはバッファ編集時に、未定義または `enabled: false` の `{{...}}` がある場合はハイライトや診断（`vim.diagnostic`）で警告表示すると開発体験が向上します。
4. **ローカルオーバーライド対応**
   - 共有用 `*.postman_environment.json` を読み込んだ上で、同名のローカルファイル（`*.postman_environment.local.json`）が存在すれば `key` 単位で値を上書きマージする仕組みを推奨します。
