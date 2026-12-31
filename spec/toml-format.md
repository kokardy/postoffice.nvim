# TOML フォーマットおよび非破壊変換仕様書 (`toml-format.md`)

本ドキュメントは、`postoffice.nvim` で編集・実行対象となる **TOML バッファのスキーマ仕様** および **[Postman Collection JSON](./collection-json.md) との双方向・非破壊変換仕様** を定義します。変数展開や環境ファイルについては [Postman Environment JSON 仕様書](./environment-json.md) を参照してください。

---

## 1. 概要・設計方針

- **人間向けフラット寄り構造**: TOML バッファは直接テキスト編集しやすいよう、`[collection]`・`[[folder]]`・`[[request]]` をルート直下にフラットに並べる構造を採用します。フォルダ階層は深いテーブルネストではなく、`folder = "Users/Admin"` のようなパス文字列で表現します。
- **2 つの利用形態の両立**:
  1. **スタンドアロン `.toml` ファイル**: 手書きのリクエスト定義ファイルをそのまま Neovim で編集・実行できます。最小構成では `[[request]]` のみで動作します。
  2. **`collection.json` の透過編集**: `:PostofficeOpen` または `postoffice://` URI で既存の `*.postman_collection.json` を開くと、内部で TOML へ変換して表示します。保存時には元の JSON に含まれていたメタデータやスクリプト、サンプルレスポンスを保持したまま非破壊マージで書き戻します。
- **TUI フォーム不使用**: すべての編集は通常の Neovim テキストバッファ上で行い、標準的な編集操作・検索・ヤンク・Git 差分管理と両立させます。

---

## 2. ルート構造

TOML ファイルのルートには以下の 3 種類のセクションを配置できます。

| セクション | TOML 形式 | 必須/任意 | 説明 |
| :--- | :--- | :--- | :--- |
| `[collection]` | 単一テーブル | 任意 | コレクション全体の名前・説明・変数・デフォルト認証。スタンドアロン最小構成では省略可 |
| `[[folder]]` | テーブル配列 | 任意 | フォルダ固有の `auth`・`variables`・`description` を持つフォルダのみ定義 |
| `[[request]]` | テーブル配列 | 実行時は 1 つ以上 | 個別の HTTP リクエスト定義（空のコレクションファイル時は 0 個も許容） |

---

## 3. `[collection]` セクション定義

コレクション全体のメタデータ、共有変数、既定の認証設定を保持します。

| キー | 型 | 必須/任意 | デフォルト | 説明 |
| :--- | :--- | :--- | :--- | :--- |
| `name` | `string` | 任意 | `""` | コレクション表示名（`info.name` に対応） |
| `description` | `string` | 任意 | なし | コレクションの説明文（`info.description` に対応） |
| `version` | `string` | 任意 | なし | バージョン文字列（`info.version` に対応） |

### 3.1 `[collection.variables]`

コレクションスコープの変数（`collection.variable` に対応）を `key = "value"` のマップ形式で定義します。

```toml
[collection.variables]
base_url = "https://api.example.com"
api_version = "v1"
```

- 値は原則として文字列で記述します（数値や真偽値が記載された場合は文字列として正規化します）。
- Postman の `disabled: true` 変数は、JSON -> TOML 変換時に `# key = "value"` としてコメントアウト出力します（コメント復元ルールは「5.2 マップ記法と `disabled` コメントの扱い」を参照）。

### 3.2 `[collection.auth]`

コレクション全体に適用されるデフォルト認証設定です。各リクエストまたはフォルダで上書き・解除（`type = "noauth"`）されない限り継承されます。設定項目は「5.3 認証 `[request.auth]`」と同一です。

### 3.3 `[collection.scripts]` と `[collection.protocol_profile_behavior]`

- `[collection.scripts]`: コレクション単位の `prerequest` / `test` JavaScript 文字列を定義します（形式は「5.5 スクリプト `[request.scripts]`」と同一）。
- `[collection.protocol_profile_behavior]`: コレクション単位の HTTP 動作設定を定義します（形式は「5.6 `[request.protocol_profile_behavior]`」と同一）。

---

## 4. `[[folder]]` セクション定義

`[[folder]]` は、**フォルダ固有の `auth`・`variables`・`description`（または `id`）を持つフォルダのみ** 記述します。リクエストのグループ分けだけを行う通常のフォルダは、`[[request]]` の `folder` フィールドで暗黙的に表現されるため、`[[folder]]` エントリを書く必要はありません。

| キー | 型 | 必須/任意 | 説明 |
| :--- | :--- | :--- | :--- |
| `path` | `string` | 必須 | `/` 区切りのフォルダ階層パス（例: `"Users/Admin"`） |
| `id` | `string` | 任意 | フォルダの一意識別子（非破壊マージ用） |
| `description` | `string` | 任意 | フォルダの説明文 |

### 4.1 フォルダパスのエスケープ規則

フォルダ名自体に `/` が含まれる場合は、パス区切りと区別するためにバックスラッシュでエスケープします（例: `"Auth\\/OAuth2/Tokens"` は親フォルダ `"Auth/OAuth2"` 配下の `"Tokens"` を表します）。同様にバックスラッシュ自体は `\\` で表します。

### 4.2 `[folder.auth]` / `[folder.variables]` / `[folder.scripts]` / `[folder.protocol_profile_behavior]`

- `[folder.auth]`: そのフォルダ配下のサブフォルダおよびリクエストに継承される認証設定です。形式は「5.3 認証 `[request.auth]`」と同一です。
- `[folder.variables]`: フォルダスコープ変数（`key = "value"` マップ）を定義できます。
- `[folder.scripts]`: フォルダ単位の `prerequest` / `test` スクリプトを定義できます（形式は「5.5 スクリプト `[request.scripts]`」と同一）。
- `[folder.protocol_profile_behavior]`: フォルダ配下へ継承される HTTP 動作設定を定義できます（形式は「5.6 `[request.protocol_profile_behavior]`」と同一）。

```toml
[[folder]]
path = "Users/Admin"
description = "管理者向けエンドポイント"

[folder.auth]
type = "apikey"
key = "X-Admin-Key"
value = "{{admin_key}}"
in = "header"
```

---

## 5. `[[request]]` セクション定義

1 つの HTTP リクエストを表します。

### 5.1 基本フィールド

| キー | 型 | 必須/任意 | デフォルト | 説明 |
| :--- | :--- | :--- | :--- | :--- |
| `id` | `string` | 任意 | なし | 非破壊マージ用の識別子。`collection.json` からの変換時に自動付与（手書き時は省略可） |
| `name` | `string` | 任意 | `""` | リクエストの表示名（`item.name` に対応） |
| `folder` | `string` | 任意 | `""` | 所属フォルダの階層パス（例: `"Users/Admin"`）。ルート直下の場合は省略 |
| `description` | `string` | 任意 | なし | リクエストの説明文 |
| `method` | `string` | 任意 | `"GET"` | HTTP メソッド（`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS` 等） |
| `url` | `string` | 必須 | なし | リクエスト先 URL（`{{var}}` テンプレートおよび `:param` パス変数を記述可能） |

### 5.2 `[request.headers]` / `[request.query]` / `[request.path_variables]`

すべて `key = "value"` のマップ記法のみを採用します（`[[request.header]]` のような配列テーブルやインラインテーブルは使用しません）。

```toml
[request.path_variables]
userId = "42"

[request.headers]
Accept = "application/json"
# X-Debug = "true"

[request.query]
status = "active"
# include_deleted = "true"
```

#### `disabled: true` とコメント行の扱い

- **JSON -> TOML 変換時**: `disabled: true` のヘッダ・クエリパラメータ・変数は、該当セクション内に `# key = "value"` としてコメントアウト出力します（キーや値に特殊文字を含む場合は TOML 文字列リテラルとしてクォート・エスケープして出力）。
- **TOML -> JSON 書き戻し時**: `[request.headers]`, `[request.query]`, `[collection.variables]`, `[folder.variables]`, `[request.body.fields]`（`urlencoded` 時）の各セクション直下に存在する `# ...` 行のうち、`#` と空白を除いた文字列が **単一行の有効な TOML `key = "value"` 代入文** としてパースできる行に限り、`disabled: true` のエントリとして JSON へ復元します。
  - 通常の自由記述コメント（例: `# TODO: 認証ヘッダを見直す`）は有効な `key = "value"` ではないためコメントのまま無視され、誤って送信項目として復元されません。
- **HTTP 実行 / `curl` 生成時**: コメント行は TOML パーサーにより無視されるため、送信対象には含まれません。

#### URL と `[request.query]` の整合性ルール

- **JSON -> TOML 変換時**: `url.query` が存在する場合、クエリパラメータは `[request.query]` へ展開し、`[[request]]` の `url` からはクエリ文字列（`?以降`）を除去したベース URL + パスを出力します（フラグメント `#...` がある場合は除去し、メタデータ側で管理または任意に保持します）。
- **手書き `.toml` および実行時**: `url` に `?foo=1` が直接書かれており、同時に `[request.query]` にもエントリがある場合、実行時・`curl` 生成時は **`url` 内のクエリパラメータの後ろに `[request.query]` のエントリを追記・マージ** します。`:param` 形式のパス変数は `[request.path_variables]` から置換され、その値内の `{{var}}` も変数スコープに従って展開されます。

### 5.3 認証 `[request.auth]`

Postman Collection v2.0 / v2.1 互換の全 11 方式をサポートします。

| `type` | 主要パラメータ | 説明・送信動作 |
| :--- | :--- | :--- |
| `"noauth"` | なし | 親フォルダやコレクションの `auth` 継承を明示的に解除し、認証を付与しない |
| `"bearer"` | `token` | `Authorization: Bearer <token>` ヘッダを付与 |
| `"basic"` | `username`, `password` | `<username>:<password>` を Base64 エンコードし `Authorization: Basic ...` を付与 |
| `"apikey"` | `key`, `value`, `in` (`"header"` \| `"query"`) | `in = "header"`（デフォルト）ならヘッダ `<key>: <value>`、`in = "query"` ならクエリ `?<key>=<value>` を付与 |
| `"oauth2"` | `accessToken` (`token`), `headerPrefix` (`tokenType`), `addTokenTo`, `queryParamKey`, `grant_type` (`grantType`), `accessTokenUrl` (`tokenUrl`), `clientId`, `clientSecret`, `scope`, `audience`, `client_authentication` (`clientAuthentication`) | 静的トークン付与または `client_credentials` フローによるトークン取得・付与 |
| `"awsv4"` | `accessKey` (`accessKeyId`), `secretKey` (`secretAccessKey`), `region`, `service`, `sessionToken`, `addAuthDataToQuery`, `expires` (`X-Amz-Expires`) | AWS Signature Version 4 署名ヘッダまたは署名付きクエリを付与 |
| `"digest"` | `username`, `password`, `realm`, `nonce`, `algorithm`, `qop`, `nc`, `cnonce`, `opaque` | HTTP Digest 認証（チャレンジ応答・事前指定パラメータ対応、MD5 / SHA-256、`auth` / `auth-int`） |
| `"oauth1"` | `consumerKey`, `consumerSecret`, `token`, `tokenSecret`, `signatureMethod`, `timestamp`, `nonce`, `version`, `realm`, `callback`, `verifier`, `addParamsToHeader`, `encodeOAuthSign`, `addEmptyParamsToSign` | OAuth 1.0 署名ヘッダまたはクエリパラメータを付与 |
| `"ntlm"` | `username`, `password`, `domain`, `workstation` | NTLM 認証（ネゴシエーション応答） |
| `"hawk"` | `authId`, `authKey`, `algorithm`, `user`, `nonce`, `timestamp`, `extraData` (`ext`), `app`, `dlg` (`delegation`), `includePayloadHash` | Hawk MAC 認証ヘッダを生成・付与 |
| `"edgegrid"` | `accessToken`, `clientToken`, `clientSecret`, `baseUri`, `nonce`, `timestamp`, `headersToSign`, `maxBody` | Akamai EdgeGrid 署名ヘッダを生成・付与 |

#### 認証の継承優先順位

1. `[request.auth]`
2. 最も近い親の `[[folder]]` の `[folder.auth]`（パスを末尾から親へ辿る）
3. 上位の `[[folder]]` の `[folder.auth]`
4. `[collection.auth]`

いずれかの階層で有効な `auth` が見つかった時点で解決を確定します（`type = "noauth"` が見つかった場合は継承を打ち切り「認証なし」で確定します）。リクエストの `[request.headers]` に `Authorization` 等が明示されている場合の重複制御は、明示ヘッダ優先（`auth` による自動付与を上書き）を基本とします。

### 5.4 リクエストボディ（2 種類の記法と排他ルール）

利用頻度の高いテキスト/JSON ボディを簡潔に書ける **簡潔記法** と、マルチパートやフォーム・GraphQL などを構造化して書く **サブテーブル記法** の 2 通りを用意します。

#### 簡潔記法（raw / JSON 用）

`[[request]]` 直下に `body`（および任意で `body_type`）を記述します。

| キー | 型 | 必須/任意 | 説明 |
| :--- | :--- | :--- | :--- |
| `body` | `string` | 任意 | 送信する本文文字列（複数行 JSON 等は `'''...'''` のリテラル複数行文字列を推奨） |
| `body_type` | `string` | 任意 | `"json"` \| `"text"` \| `"xml"` \| `"html"` \| `"javascript"`。省略時は `Content-Type` を自動推定・付与しない |

- `body_type = "json"` が指定されており、かつ `[request.headers]` に `Content-Type`（大文字小文字不問）が明示されていない場合、実行時・`curl` 生成時に `Content-Type: application/json` を自動付与します。同様に `"xml"` は `application/xml`、`"html"` は `text/html`、`"javascript"` は `application/javascript`、`"text"` は `text/plain` を自動付与します。`body_type` を省略した場合は `Content-Type` を自動付与しません。

```toml
[[request]]
name = "Create User"
method = "POST"
url = "{{base_url}}/users"
body_type = "json"
body = '''
{
  "name": "alice",
  "role": "admin"
}
'''
```

#### サブテーブル記法（`[request.body]`）

構造化ボディやファイル送信には `[request.body]` サブテーブルを使用します。

1. **`mode = "urlencoded"`**（`application/x-www-form-urlencoded`）
   ```toml
   [request.body]
   mode = "urlencoded"

   [request.body.fields]
   grant_type = "client_credentials"
   # scope = "read"
   ```
   `# key = "value"` による `disabled: true` 復元に対応します。

2. **`mode = "formdata"`**（`multipart/form-data`）
   テキスト項目とファイル項目の両方およびパート単位の `content_type` を扱うため、`[[request.body.fields]]` 配列テーブルを使用します。
   ```toml
   [request.body]
   mode = "formdata"

   [[request.body.fields]]
   key = "title"
   value = "avatar"

   [[request.body.fields]]
   key = "file"
   file = "./assets/avatar.png"
   content_type = "image/png"
   ```
   - `value` を指定した場合はテキストパート（Postman `type: "text"`）、`file` を指定した場合はファイルパート（Postman `type: "file"`、`src` に対応）として扱います。
   - 無効化したいパートは `disabled = true` を指定できます（JSON 変換時も `disabled: true` 要素は `disabled = true` として出力します）。

3. **`mode = "graphql"`**
   ```toml
   [request.body]
   mode = "graphql"
   query = '''
   query GetUser($id: ID!) {
     user(id: $id) {
       name
     }
   }
   '''
   variables = '''
   {
     "id": "1"
   }
   '''
   ```
   実行時は `{ "query": ..., "variables": ... }` の JSON として送信し、`Content-Type` 未指定時は `application/json` を自動付与します。

4. **`mode = "file"`**（単一バイナリファイル送信）
   ```toml
   [request.body]
   mode = "file"
   src = "./payload.bin"
   ```
   相対パスは編集中ファイルのディレクトリ（`--base-dir`）基準で解決します。

5. **`mode = "raw"`**（サブテーブル互換形式）
   `[request.body]` 内で `mode = "raw"`, `raw = '''...'''`, `language = "json"` と記述することも許容します（ただし JSON -> TOML 変換時は簡潔記法を優先出力します）。

#### 排他ルール

同一の `[[request]]` 内で **簡潔記法（`body` / `body_type`）とサブテーブル記法（`[request.body]`）を同時に指定することは禁止** とし、変換・実行・`curl` 生成時に明確なバリデーションエラーを返します。

### 5.5 スクリプト `[request.scripts]`

`[collection.scripts]`, `[folder.scripts]`, `[request.scripts]` の各セクションに `prerequest` および `test` フィールド（JavaScript 文字列、複数行は `'''...'''` 推奨）を定義できます。

```toml
[request.scripts]
prerequest = '''
pm.variables.set("ts", String(Date.now()));
'''
test = '''
pm.test("ok", function () {
  pm.response.to.have.status(200);
});
'''
```

### 5.6 `[request.protocol_profile_behavior]`

`[collection.protocol_profile_behavior]`, `[folder.protocol_profile_behavior]`, `[request.protocol_profile_behavior]` の各セクションで HTTP 動作を設定できます（`Request -> Folder -> Collection` でマージ・継承、未知プロパティも round-trip 保持）。

| キー | 型 | 説明 |
| :--- | :--- | :--- |
| `follow_redirects` | `boolean` | 3xx リダイレクトの自動追跡可否 |
| `max_redirects` | `integer` | 最大リダイレクト回数（CLI の `--max-redirects` 上限でクランプ） |
| `follow_original_http_method` | `boolean` | リダイレクト時に元の HTTP メソッドを維持するか |
| `follow_authorization_header` | `boolean` | 同一オリジン以外を含むリダイレクト時の `Authorization` ヘッダ扱い制御 |
| `disable_body_pruning` | `boolean` | GET/HEAD 等でのボディ保持制御 |
| `strict_ssl` | `boolean` | `false` 指定かつ `--allow-collection-insecure` 有効時に TLS 検証をスキップ |
| `disabled_system_headers` | サブテーブル | `[*.protocol_profile_behavior.disabled_system_headers]` 内の `<HeaderName> = true` で既定ヘッダ付与を抑止 |

---

## 6. `collection.json` <-> TOML 変換および非破壊マージ仕様

[Postman Collection JSON 仕様書](./collection-json.md) に準拠し、**v2.0.0** および **v2.1.0** の読み込みに対応し、書き出し時は **v2.1.0** 形式を標準とします。

### 6.1 JSON -> TOML 変換ルール

1. **ユニオン型の正規化**:
   - `request` が文字列（URL 短縮形）の場合は `method = "GET"`, `url = <文字列>` へ正規化。
   - `url` が構造化オブジェクトの場合は `protocol`, `host`, `port`, `path` または `raw` からクエリ部を除いた URL 文字列を組み立て、`query` 配列は `[request.query]`、`variable` 配列は `[request.path_variables]` へ展開。
   - `header` が改行区切り文字列の場合は行ごとに `Key: Value` へ分割して `[request.headers]` へ展開。
   - `description` がオブジェクト（`{ content, type }`）の場合は `content` 文字列を抽出。
   - `auth` が v2.0.0 のオブジェクト形式または v2.1.0 の配列形式のいずれであっても、共通の `[*.auth]` マップ形式へ正規化。
2. **ツリー構造のフラット化**:
   - 再帰的な `item-group` を深さ優先で走査し、パスを `folder = "親/子"` として各 `[[request]]` に設定して元の出現順に出力。
   - `auth`, `variable`, `description`, `id` のいずれかを持つ `item-group` のみを `[[folder]]` として出力。
3. **安定した `id` の付与**:
   - `item.id` が既に存在する場合はその値をそのまま出力。
   - 存在しない場合は決定論的ルール（例: JSON 内の位置パスから生成した安定 ID、または新規 UUID）を付与します。ただし、**初回読み込み時に元 `collection.json` ファイル自体は書き換えず**、同一セッション内の書き戻し（`toml-to-json`）時に照合できるよう、TOML 出力または内部マッピング規則により元 `item` と一対一で対応付けます。
   - 具体的には、元 JSON の `item` に `id` が無い場合、`postoffice-idx-<ツリー位置ハッシュまたは連番>` のような一時 ID を TOML 上に出力し、書き戻し時には既存 `item` と照合したうえで元 JSON に元々 `id` が無かった場合は無用な `id` フィールドの増減を抑えるか、もしくは一意な ID として保持する方針とします（元 JSON の `item` に `id` が無い場合でも、TOML 上の並び替え・リネーム時に照合できるよう、セッション開始時の `item` インデックスまたは生成 ID で追跡できるようにします）。

### 6.2 TOML -> JSON 書き戻し（非破壊マージ）ルール

保存時（`toml-to-json`）は、現在の TOML テキストとディスク上の元 `collection.json` を突き合わせて新しい JSON を構築します。

1. **ベースコレクションの読み込み**:
   - 元 `collection.json` を汎用 JSON ツリー（未知のキー・拡張プロパティを保持できるマップ/構造体）として読み込みます。
   - コレクションルートの `_postman_id`, `event`, `protocolProfileBehavior`, `info.schema`, その他未知プロパティをそのまま維持します。
2. **フォルダツリーの再構築とメタデータ保持**:
   - TOML 内の各 `[[request]]` の `folder` パスおよび `[[folder]]` の出現順から、`item-group` のネスト構造を再構築します。
   - 元 JSON に同パス（または同 `id`）の `item-group` が存在した場合、その `event`（`scripts` 未編集分）, `protocolProfileBehavior`（TOML 側マージ）, `description`（TOML 側で未編集の場合）, 未知フィールドを保持してマージします。
3. **リクエスト `item` の照合とマージ**:
   - `[[request]]` に `id` がある場合、元 JSON 内の該当 `item` を特定し、以下を保持したまま `name`, `request`（`method`, `url`, `header`, `body`, `auth`）, `event`（`prerequest` / `test`）, `protocolProfileBehavior`, `description` を TOML 側の最新内容で更新します。
     - 保持対象: `event` 内の未知プロパティ・他イベント、 `response`（保存済みサンプルレスポンス）、`protocolProfileBehavior` 内の未知プロパティ、`variable`, `request.proxy`, `request.certificate`, `_postman_previewlanguage`, およびスキーマ外の未知プロパティ。
   - `[[request]]` に `id` が無い場合（手書きで新規追加された場合）は、新しい `item` オブジェクトを生成して該当フォルダへ追加します。
   - 元 JSON に存在したが TOML から削除された `id` の `item` は、出力 JSON からも削除します。
4. **`disabled: true` エントリのマージ**:
   - TOML 側で `# key = "value"` としてコメント化されていたエントリは、`{ key = "...", value = "...", disabled = true }` として復元します。その際、元 JSON の同キーに `description` や `type` が付与されていた場合は可能な限り引き継ぎます。
5. **フォーマット正規化**:
   - 出力時は Postman Collection v2.1.0 形式（`auth` は `auth-attribute` 配列形式、`info.schema` 未設定時は v2.1.0 スキーマ URL を補完）で整形 JSON を出力します。

### 6.3 スタンドアロン `.toml` -> 新規 Postman Collection v2.1.0 JSON エクスポート

`--source` を指定せずに `postoffice convert toml-to-json` を実行した場合（`:PostofficeExport` によるスタンドアロン `.toml` エクスポート等）、元 JSON とのマージは行わず新規の Postman Collection v2.1.0 JSON を生成します。

1. **`info.name` のフォールバック優先順位**:
   - `[collection]` の `name` が非空文字列の場合はその値を使用
   - `--source` 指定時は元 JSON の既存 `info.name` を維持
   - 上記が未設定または空の場合は CLI `--name` オプションの値を使用（`:PostofficeExport` ではスタンドアロン時に `.toml` 等の拡張子を除いたファイル名または出力先ファイル名のステムを自動付与）
   - `--input` ファイル名の拡張子除去ステム
   - `--output` ファイル名の `.postman_collection.json` / `.json` 除去ステム（`.` / `..` は除外）
   - `--source` 省略時は既定値 `"Untitled Collection"`（`--source` 指定時は `""`）
2. **`info._postman_id` の省略**:
   - スタンドアロン新規エクスポート時は `_postman_id` を生成せず省略し、差分ノイズや意図しないランダム ID 付与を避けます（`info.schema` は v2.1.0 スキーマ URL を設定）。
3. **インライン URL クエリ・フラグメントの正規化**:
   - `[[request]]` の `url` に `?query` や `#hash` が直接含まれる場合、構造化 `url` オブジェクト（`raw`, `protocol`, `host`, `port`, `path`, `query`, `hash`）へ分解し、`[request.query]` や `[request.path_variables]` の定義と整合させて出力します。

---

## 7. TOML サンプル集

### 7.1 最小手書き構成（スタンドアロン `.toml`）

```toml
[[request]]
url = "https://httpbin.org/get"
```

### 7.2 フル機能サンプル

```toml
[collection]
name = "Example Service API"
description = "ユーザー管理およびデータ取得用コレクション"
version = "1.2.0"

[collection.variables]
base_url = "https://api.example.com"
api_version = "v1"
# legacy_token = "deprecated"

[collection.auth]
type = "bearer"
token = "{{access_token}}"

[[folder]]
path = "Admin"
description = "管理者専用 API"

[folder.auth]
type = "apikey"
key = "X-Admin-Secret"
value = "{{admin_secret}}"
in = "header"

[[request]]
id = "req-get-user"
name = "Get User Profile"
folder = "Users"
method = "GET"
url = "{{base_url}}/{{api_version}}/users/:userId"

[request.path_variables]
userId = "42"

[request.headers]
Accept = "application/json"
# X-Trace = "1"

[request.query]
expand = "roles"
# include_inactive = "true"

[[request]]
id = "req-create-user"
name = "Create User"
folder = "Users"
method = "POST"
url = "{{base_url}}/{{api_version}}/users"
body_type = "json"
body = '''
{
  "name": "alice",
  "email": "alice@example.com"
}
'''

[request.headers]
X-Request-Id = "{{$guid}}"

[[request]]
id = "req-public-health"
name = "Health Check"
method = "GET"
url = "{{base_url}}/health"

[request.auth]
type = "noauth"

[[request]]
id = "req-upload-avatar"
name = "Upload Avatar"
folder = "Users"
method = "POST"
url = "{{base_url}}/{{api_version}}/users/:userId/avatar"

[request.path_variables]
userId = "42"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "caption"
value = "Profile photo"

[[request.body.fields]]
key = "file"
file = "./fixtures/avatar.png"
content_type = "image/png"

[[request]]
id = "req-graphql-query"
name = "Fetch User GraphQL"
folder = "Admin"
method = "POST"
url = "{{base_url}}/graphql"

[request.body]
mode = "graphql"
query = '''
query GetUser($id: ID!) {
  user(id: $id) {
    id
    name
  }
}
'''
variables = '''
{
  "id": "42"
}
'''
```
