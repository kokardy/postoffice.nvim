# Postman Collection JSON 仕様書 (`collection.json`)

本ドキュメントは、`postoffice.nvim` が互換対応する **Postman Collection Format** の JSON 仕様をまとめたものです。主に **v2.1.0** を標準ターゲットとし、**v2.0.0** との差異および Neovim プラグイン実装時の正規化・互換性方針を定義します。

---

## 1. 概要・対象スキーマ

- **対象バージョン**: Postman Collection Format **v2.1.0**（主対象）および **v2.0.0**
- **公式 JSON Schema URL**:
  - v2.1.0 (Draft-04): `https://schema.getpostman.com/json/collection/v2.1.0/collection.json`
  - v2.1.0 (Draft-07): `https://schema.postman.com/collection/json/v2.1.0/draft-07/collection.json`
  - v2.0.0: `https://schema.getpostman.com/json/collection/v2.0.0/collection.json`
- **一般的なファイル命名**: `*.postman_collection.json`

---

## 2. ルートオブジェクト構造

コレクション JSON のルートは単一の JSON オブジェクトであり、`info` と `item` が必須です。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `info` | `object` (`info`) | 必須 | コレクションの名前・ID・バージョン・スキーマ等のメタデータ |
| `item` | `array<item \| item-group>` | 必須 | リクエスト (`item`) またはフォルダ (`item-group`) の配列 |
| `event` | `array<event>` | 任意 | コレクション全体に適用されるイベントスクリプト (`prerequest`, `test`) |
| `variable` | `array<variable>` | 任意 | コレクションスコープの変数一覧 |
| `auth` | `auth \| null` | 任意 | コレクション全体のデフォルト認証設定 |
| `protocolProfileBehavior` | `object` | 任意 | リダイレクトやボディ送信などプロトコル挙動の上書き設定 |

### 最小構成の例

```json
{
  "info": {
    "_postman_id": "12345678-abcd-1234-abcd-123456789abc",
    "name": "Example API",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "item": []
}
```

---

## 3. 主要オブジェクト定義

### 3.1 `info`

コレクションのメタデータを保持します。`name` と `schema` が必須です。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `name` | `string` | 必須 | コレクションの表示名 |
| `schema` | `string` | 必須 | 準拠する Postman Collection Schema の URL |
| `_postman_id` | `string` | 任意 | コレクションの一意識別子（UUID 形式が一般的） |
| `description` | `description` | 任意 | コレクションの説明文 |
| `version` | `version` | 任意 | コレクションのバージョン情報 |

---

### 3.2 `version`

文字列またはセマンティックバージョン構造を表すオブジェクトです。

- **文字列形式**: 例 `"1.0.0"`
- **オブジェクト形式**（`major`, `minor`, `patch` が必須）:

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `major` | `integer` | 必須 | メジャーバージョン |
| `minor` | `integer` | 必須 | マイナーバージョン |
| `patch` | `integer` | 必須 | パッチバージョン |
| `identifier` | `string` | 任意 | プレリリース識別子（例: `"beta.1"`） |
| `meta` | `any` | 任意 | 任意のメタデータ |

---

### 3.3 `description`

説明文を表すユニオン型で、`string`、`null`、または以下のオブジェクトを取ります。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `content` | `string` | 任意 | 説明文の本体 |
| `type` | `string` | 任意 | メディアタイプ（例: `"text/plain"`, `"text/markdown"`, `"text/html"`） |
| `version` | `any` | 任意 | 説明フォーマットのバージョン |

---

### 3.4 `item`（単一リクエスト）と `item-group`（フォルダ）

`item` 配列の要素は、**`item`（単一リクエスト）** または **`item-group`（フォルダ）** のいずれかです。

#### 判別方法
- `item` 配列プロパティを持つオブジェクト: **`item-group`（フォルダ）**。内部に `item` や `item-group` を再帰的にネストできます。
- `request` プロパティを持つオブジェクト: **`item`（単一リクエスト）**。

#### `item-group`（フォルダ）のプロパティ

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `item` | `array<item \| item-group>` | 必須 | 子リクエストおよびサブフォルダの配列 |
| `name` | `string` | 任意 | フォルダ名 |
| `description` | `description` | 任意 | フォルダの説明 |
| `variable` | `array<variable>` | 任意 | フォルダ関連変数（スキーマ定義上存在するが UI ではコレクション変数が主流） |
| `event` | `array<event>` | 任意 | フォルダレベルの `prerequest` / `test` スクリプト |
| `auth` | `auth \| null` | 任意 | フォルダレベルのデフォルト認証設定 |
| `protocolProfileBehavior` | `object` | 任意 | フォルダ配下のプロトコル挙動上書き |

#### `item`（単一リクエスト）のプロパティ

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `request` | `request` | 必須 | HTTP リクエスト定義 |
| `id` | `string` | 任意 | アイテムの一意識別子 |
| `name` | `string` | 任意 | リクエストの表示名 |
| `description` | `description` | 任意 | リクエストの説明 |
| `variable` | `array<variable>` | 任意 | アイテム単位の変数 |
| `event` | `array<event>` | 任意 | リクエストレベルの `prerequest` / `test` スクリプト |
| `response` | `array<response>` | 任意 | 保存されたサンプルレスポンス一覧 |
| `protocolProfileBehavior` | `object` | 任意 | リクエスト単位のプロトコル挙動上書き |

---

### 3.5 `request`

`request` は **`string`（URL のみの短縮形。暗黙的に `GET`）** または **オブジェクト** です。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `url` | `url` | 任意 | リクエスト先 URL（文字列または構造化オブジェクト） |
| `method` | `string` | 任意 | HTTP メソッド。標準 15 メソッドまたはカスタムメソッド文字列 |
| `header` | `array<header> \| string` | 任意 | リクエストヘッダ一覧、または改行区切り文字列 |
| `body` | `body \| null` | 任意 | リクエストボディ |
| `auth` | `auth \| null` | 任意 | リクエスト固有の認証設定 |
| `proxy` | `proxy-config` | 任意 | リクエスト単位のプロキシ設定 |
| `certificate` | `certificate` | 任意 | クライアント証明書設定 |
| `description` | `description` | 任意 | リクエストの説明 |

`method` に定義されている標準 15 メソッド（`anyOf` により任意のカスタム文字列も許容）:
`GET`, `PUT`, `POST`, `PATCH`, `DELETE`, `COPY`, `HEAD`, `OPTIONS`, `LINK`, `UNLINK`, `PURGE`, `LOCK`, `UNLOCK`, `PROPFIND`, `VIEW`

---

### 3.6 `url`

`url` は **`string`**（リテラル URL）または **構造化オブジェクト** です。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `raw` | `string` | 任意 | プロトコル・ホスト・パス・クエリ・フラグメントを含む URL 全体文字列 |
| `protocol` | `string` | 任意 | スキーム（例: `"https"`, `"http"`） |
| `host` | `string \| array<string>` | 任意 | ホスト部（サブドメイン分割配列 `["api", "example", "com"]` または `"{{baseUrl}}"` 等） |
| `port` | `string` | 任意 | ポート番号の文字列（空の場合はプロトコルに応じた既定ポート 80 / 443） |
| `path` | `string \| array<string \| { type?: string, value?: string }>` | 任意 | パスセグメント配列または文字列（`:id` 形式のパス変数を含み得る） |
| `query` | `array<QueryParam>` | 任意 | クエリパラメータ配列 |
| `hash` | `string` | 任意 | URL フラグメント（通常ネットワーク送信されない） |
| `variable` | `array<variable>` | 任意 | `/users/:id` の `:id` に対応するパス変数定義 |

#### `QueryParam` オブジェクト

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `key` | `string \| null` | 任意 | パラメータ名 |
| `value` | `string \| null` | 任意 | パラメータ値 |
| `disabled` | `boolean` | 任意 | `true` の場合は送信しない（デフォルト: `false`） |
| `description` | `description` | 任意 | パラメータの説明 |

#### 構造化 `url` の例

```json
{
  "raw": "https://api.example.com:8443/v1/users/:userId?status=active",
  "protocol": "https",
  "host": ["api", "example", "com"],
  "port": "8443",
  "path": ["v1", "users", ":userId"],
  "query": [
    {
      "key": "status",
      "value": "active",
      "disabled": false
    }
  ],
  "variable": [
    {
      "key": "userId",
      "value": "42"
    }
  ]
}
```

---

### 3.7 `header`

`request.header` は **`array<header>`** または **改行区切り `string`** を取ります。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `key` | `string` | 必須 | ヘッダ名 |
| `value` | `string` | 必須 | ヘッダ値 |
| `disabled` | `boolean` | 任意 | `true` の場合は送信しない（デフォルト: `false`） |
| `description` | `description` | 任意 | ヘッダの説明 |

実運用上のエクスポートファイルでは `type: "text"` が併記されることもあります。

---

### 3.8 `body`

`request.body` は `object` または `null` です。`mode` によって利用するフィールドが切り替わります。

| プロパティ | 型 | 説明 |
| :--- | :--- | :--- |
| `mode` | `"raw" \| "urlencoded" \| "formdata" \| "file" \| "graphql"` | ボディの形式 |
| `raw` | `string` | `mode == "raw"` 時の本文テキスト |
| `urlencoded` | `array<UrlEncodedParameter>` | `mode == "urlencoded"` 時のフォーム要素配列 |
| `formdata` | `array<FormParameter>` | `mode == "formdata"` 時のマルチパート要素配列 |
| `file` | `{ src?: string \| null, content?: string }` | `mode == "file"` 時のバイナリファイル参照または内容 |
| `graphql` | `object` | `mode == "graphql"` 時の設定（実運用では `{ "query": "...", "variables": "..." }`） |
| `options` | `object` | 各モード固有の追加オプション（例: `options.raw.language` に `"json"`, `"text"`, `"javascript"`, `"html"`, `"xml"`） |
| `disabled` | `boolean` | `true` の場合はリクエストボディを送信しない（デフォルト: `false`） |

#### `UrlEncodedParameter` (`urlencoded` 配列要素)

- `key` (`string`, 必須)
- `value` (`string`, 任意)
- `disabled` (`boolean`, デフォルト: `false`)
- `description` (`description`, 任意)

#### `FormParameter` (`formdata` 配列要素)

`type` によりテキスト型とファイル型の 2 種類があります。

- 共通プロパティ: `key` (`string`, 必須), `disabled` (`boolean`, デフォルト: `false`), `contentType` (`string`, パートの Content-Type 上書き), `description` (`description`)
- `type: "text"` の場合: `value` (`string`)
- `type: "file"` の場合: `src` (`string | null | array` — ファイルパス、複数ファイル時は配列、`null` は未選択)

#### 各モードの例

```json
{
  "mode": "raw",
  "raw": "{\"name\":\"alice\"}",
  "options": {
    "raw": {
      "language": "json"
    }
  }
}
```

```json
{
  "mode": "urlencoded",
  "urlencoded": [
    {
      "key": "grant_type",
      "value": "client_credentials",
      "disabled": false
    }
  ]
}
```

```json
{
  "mode": "formdata",
  "formdata": [
    {
      "key": "title",
      "value": "avatar",
      "type": "text"
    },
    {
      "key": "file",
      "src": "/path/to/avatar.png",
      "type": "file"
    }
  ]
}
```

```json
{
  "mode": "graphql",
  "graphql": {
    "query": "query GetUser($id: ID!) { user(id: $id) { name } }",
    "variables": "{\"id\": \"1\"}"
  }
}
```

---

### 3.9 `auth`（認証）および継承ルール

`auth` はコレクション、フォルダ (`item-group`)、リクエスト (`request`) の各階層に設定できます。

#### スキーマ構造（v2.1.0）
- `type` (`string`, 必須): 認証方式を表す識別子
- `[type]` (`array<auth-attribute>`): 方式名をキーとし、属性オブジェクト `{ key: string, value?: any, type?: string }` の配列を保持（`noauth` は任意/値不要）

#### サポートされる全 11 方式 (`auth.type`) と主な属性キー

| `type` | 説明 | 主な `auth-attribute` の `key` |
| :--- | :--- | :--- |
| `noauth` | 認証なし（親からの継承を明示解除） | なし |
| `apikey` | API Key をヘッダまたはクエリで送信 | `key`, `value`, `in` (`"header"` または `"query"`) |
| `basic` | HTTP Basic 認証 | `username`, `password` |
| `bearer` | Bearer トークン認証 (`Authorization: Bearer ...`) | `token` |
| `digest` | HTTP Digest 認証 | `username`, `password`, `realm`, `nonce`, `algorithm`, `qop`, `nc`, `cnonce`, `opaque` |
| `awsv4` | AWS Signature Version 4 署名 | `accessKey`, `secretKey`, `region`, `service`, `sessionToken`, `addHeaderToCanonicalRequest` |
| `oauth1` | OAuth 1.0a 署名 | `consumerKey`, `consumerSecret`, `token`, `tokenSecret`, `signatureMethod`, `timestamp`, `nonce`, `version`, `realm`, `addParamsToHeader` |
| `oauth2` | OAuth 2.0 トークン認証 | `accessToken`, `addTokenTo` (`"header"` / `"query"`), `tokenType`, 各種グラント設定 |
| `ntlm` | Windows NTLM チャレンジレスポンス認証 | `username`, `password`, `domain`, `workstation` |
| `hawk` | Hawk HTTP MAC 認証 | `authId`, `authKey`, `algorithm`, `user`, `nonce`, `extraData` |
| `edgegrid` | Akamai EdgeGrid 署名 | `accessToken`, `clientToken`, `clientSecret`, `baseUri`, `nonce`, `timestamp`, `headersToSign` |

#### `bearer` の例

```json
{
  "type": "bearer",
  "bearer": [
    {
      "key": "token",
      "value": "{{access_token}}",
      "type": "string"
    }
  ]
}
```

#### 認証の継承ルール
1. **解決順序**: `request.auth` -> 直近の親 `item-group.auth` -> さらに上位の親 `item-group.auth` -> コレクションルートの `auth` の順に探索し、最初に見つかった有効な `auth` を適用します。
2. **未指定または `null`**: 親階層の `auth` を継承します。
3. **`{ "type": "noauth" }`**: 親の `auth` を継承せず、この階層・リクエストでは認証を送信しません。

---

### 3.10 `event` と `script`

リクエスト前後に実行するスクリプトフックを定義します。

#### `event` オブジェクト

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `listen` | `string` | 必須 | トリガ種別。通常 `"prerequest"` または `"test"` |
| `id` | `string` | 任意 | イベント識別子 |
| `script` | `script` | 任意 | 実行スクリプト定義 |
| `disabled` | `boolean` | 任意 | `true` の場合はスキップ |

#### `script` オブジェクト

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `id` | `string` | 任意 | スクリプト識別子 |
| `type` | `string` | 任意 | スクリプト言語（通常 `"text/javascript"`） |
| `exec` | `array<string> \| string` | 任意 | 行単位のコード文字列配列、または単一文字列 |
| `src` | `url` | 任意 | 外部スクリプト参照 URL |
| `name` | `string` | 任意 | スクリプト名 |

#### 実行順序
1. Collection の `prerequest`
2. 親 Folder の `prerequest`（外側から内側へ）
3. Request の `prerequest`
4. HTTP リクエストの送信とレスポンス受信
5. Collection の `test`
6. 親 Folder の `test`（外側から内側へ）
7. Request の `test`

---

### 3.11 `variable`

コレクションやパス変数等で使用される変数オブジェクトです。

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `id` | `string` | 任意 | 変数の一意識別子 |
| `key` | `string` | 任意 | 変数名（`{{key}}` で参照） |
| `value` | `any` | 任意 | 変数の値 |
| `type` | `"string" \| "boolean" \| "any" \| "number"` | 任意 | 値の型ヒント |
| `name` | `string` | 任意 | 変数の表示名 |
| `description` | `description` | 任意 | 説明 |
| `system` | `boolean` | 任意 | システム管理変数フラグ |
| `disabled` | `boolean` | 任意 | `true` の場合は変数解決で無効化 |

---

### 3.12 `response` と `cookie`

`item.response` は保存済みレスポンスやモックレスポンスの例を保持します。

#### `response` オブジェクト

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `id` | `string` | 任意 | レスポンス ID |
| `originalRequest` | `request` | 任意 | レスポンス取得時のリクエスト内容 |
| `responseTime` | `null \| string \| number` | 任意 | 応答時間（ミリ秒等） |
| `timings` | `object \| null` | 任意 | DNS/TLS/TTFB などの詳細タイミング |
| `header` | `array<header \| string> \| string \| null` | 任意 | レスポンスヘッダ |
| `cookie` | `array<cookie>` | 任意 | レスポンス Cookie 一覧 |
| `body` | `string \| null` | 任意 | レスポンスボディ文字列 |
| `status` | `string` | 任意 | HTTP ステータステキスト（例: `"OK"`） |
| `code` | `integer` | 任意 | HTTP ステータスコード（例: `200`） |

補足: Postman アプリのエクスポート JSON には、スキーマ定義外ながら `name`（例題名）や `_postman_previewlanguage`（`"json"` 等）が付与されることが一般的です。

#### `cookie` オブジェクト（`domain`, `path` が必須）

| プロパティ | 型 | 必須 | 説明 |
| :--- | :--- | :--- | :--- |
| `domain` | `string` | 必須 | 対象ドメイン |
| `path` | `string` | 必須 | 対象パス |
| `name` | `string` | 任意 | Cookie 名 |
| `value` | `string` | 任意 | Cookie 値 |
| `expires` | `string \| number` | 任意 | 有効期限 |
| `maxAge` | `string` | 任意 | Max-Age |
| `hostOnly` | `boolean` | 任意 | HostOnly フラグ |
| `httpOnly` | `boolean` | 任意 | HttpOnly フラグ |
| `secure` | `boolean` | 任意 | Secure フラグ |
| `session` | `boolean` | 任意 | セッション Cookie フラグ |
| `extensions` | `array` | 任意 | 拡張属性 |

---

### 3.13 `protocolProfileBehavior` / `proxy-config` / `certificate`

- **`protocolProfileBehavior`** (`object`): スキーマ上は任意のキー・値を持つオブジェクトです。代表的な設定に `disableBodyPruning`（GET 等でボディ送信を許可する等）、`followRedirects`、`disabledSystemHeaders` などがあります。
- **`proxy-config`** (`object`): `match` (`string`), `host` (`string`), `port` (`integer`), `tunnel` (`boolean`), `disabled` (`boolean`)
- **`certificate`** (`object`): `name` (`string`), `matches` (`array<string>`), `key` (`{ src?: string }`), `cert` (`{ src?: string }`), `passphrase` (`string`)

---

## 4. v2.0.0 と v2.1.0 の主な差分

`v2.0.0` と `v2.1.0` の公式 JSON Schema を比較すると、構造上の最大の破壊的変更は **`auth` の属性表現** にあります。

| 項目 | v2.0.0 | v2.1.0 |
| :--- | :--- | :--- |
| `info.schema` | `.../json/collection/v2.0.0/collection.json` | `.../json/collection/v2.1.0/collection.json` |
| `auth[type]` の型 | フラットな JSON `object`（例: `{"username": "u", "password": "p"}`） | `auth-attribute` 配列 `array<{ key, value, type }>` |
| `definitions` の追加 | `auth-attribute` 定義なし | `auth-attribute` 定義あり |

### `auth` フォーマットの違いの例

v2.0.0:

```json
{
  "type": "basic",
  "basic": {
    "username": "alice",
    "password": "secret"
  }
}
```

v2.1.0:

```json
{
  "type": "basic",
  "basic": [
    { "key": "username", "value": "alice", "type": "string" },
    { "key": "password", "value": "secret", "type": "string" }
  ]
}
```

パーサー側では、読み込み時に `auth[type]` が配列かオブジェクトかを判定し、内部モデルでは統一された形式へ正規化することで v2.0.0 / v2.1.0 の両方を透過的に扱えます。書き出し時は v2.1.0 形式をデフォルトとします。

---

## 5. `postoffice.nvim` 実装上のガイドライン

1. **ユニオン型の正規化**
   - `request`（`string` vs `object`）、`url`（`string` vs `object`）、`url.host` / `url.path`（`string` vs `array`）、`header`（`string` vs `array`）、`description`（`string` vs `object` vs `null`）、`script.exec`（`string` vs `array`）を内部表現へ正規化するパーサーを用意すること。
2. **`url.raw` と構造化フィールドの整合性**
   - `url` がオブジェクトの場合、`raw` だけ存在するケースや `protocol`/`host`/`path`/`query` のみ存在するケースの双方に対応すること。
   - 送信 URL の組み立て時は `disabled: true` の `query` エントリを除外し、`url.variable`（`:param`）および `{{var}}` テンプレートを展開すること。
3. **ラウンドトリップ互換性（非破壊編集）**
   - コレクション編集・保存時に、Postman 固有フィールド（`_postman_id`, `protocolProfileBehavior`, `event`, `response`, `_postman_previewlanguage` や未知の拡張プロパティ）を破棄せず保持すること。
4. **`disabled: true` の尊重**
   - `header`, `url.query`, `body.urlencoded`, `body.formdata`, `body`, `event`, `variable` の各レベルで `disabled == true` の要素を実行対象から除外すること。
