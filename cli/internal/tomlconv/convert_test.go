package tomlconv

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONToTOMLAndNonDestructiveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	colPath := filepath.Join(dir, "sample.postman_collection.json")

	// v2.0.0 auth 形式、_postman_id、event、response、disabled ヘッダ/クエリ、未知プロパティを含む元 JSON
	origJSON := `{
  "info": {
    "_postman_id": "col-uuid-001",
    "name": "Sample API",
    "schema": "https://schema.getpostman.com/json/collection/v2.0.0/collection.json",
    "x_custom_info": "keep-me"
  },
  "x_root_ext": 42,
  "event": [
    {
      "listen": "prerequest",
      "script": { "exec": ["console.log('col pre')"] }
    }
  ],
  "auth": {
    "type": "bearer",
    "bearer": { "token": "{{col_token}}" }
  },
  "variable": [
    { "key": "base_url", "value": "https://api.example.com" },
    { "key": "old_var", "value": "unused", "disabled": true }
  ],
  "item": [
    {
      "name": "Users",
      "x_folder_ext": true,
      "auth": {
        "type": "basic",
        "basic": { "username": "u", "password": "p" }
      },
      "item": [
        {
          "id": "req-1",
          "name": "Get User",
          "x_item_ext": "preserve-item",
          "event": [
            {
              "listen": "test",
              "script": { "exec": ["pm.test('ok', () => {})"] }
            }
          ],
          "response": [
            { "name": "200 OK", "code": 200, "body": "{\"ok\":true}" }
          ],
          "protocolProfileBehavior": {
            "disableBodyPruning": true
          },
          "request": {
            "method": "GET",
            "header": [
              { "key": "Accept", "value": "application/json", "description": "JSON only" },
              { "key": "X-Disabled", "value": "off", "disabled": true }
            ],
            "url": {
              "raw": "{{base_url}}/users/:id?active=true",
              "host": ["{{base_url}}"],
              "path": ["users", ":id"],
              "query": [
                { "key": "active", "value": "true" },
                { "key": "debug", "value": "1", "disabled": true }
              ],
              "variable": [
                { "key": "id", "value": "42" }
              ]
            }
          }
        }
      ]
    }
  ]
}`

	if err := os.WriteFile(colPath, []byte(origJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlOut, err := JSONToTOML(colPath)
	if err != nil {
		t.Fatalf("JSONToTOML failed: %v", err)
	}

	if !strings.Contains(tomlOut, `id = "req-1"`) {
		t.Fatalf("expected id = req-1 in TOML:\n%s", tomlOut)
	}
	if !strings.Contains(tomlOut, `# X-Disabled = "off"`) {
		t.Fatalf("expected commented disabled header in TOML:\n%s", tomlOut)
	}
	if !strings.Contains(tomlOut, `# debug = "1"`) {
		t.Fatalf("expected commented disabled query in TOML:\n%s", tomlOut)
	}
	if !strings.Contains(tomlOut, `type = "basic"`) {
		t.Fatalf("expected v2.0.0 auth normalized in TOML:\n%s", tomlOut)
	}

	// TOML を編集: リネーム + フォルダ移動 + 自由記述コメント追加 + 新規リクエスト追加
	editedTOML := strings.Replace(tomlOut, `name = "Get User"`, `name = "Fetch User Renamed"`, 1)
	editedTOML = strings.Replace(editedTOML, `folder = "Users"`, `folder = "Users/V2"`, 1)
	editedTOML = strings.Replace(editedTOML, `[request.headers]`, "[request.headers]\n# これは自由記述のメモコメント", 1)
	editedTOML += `
[[request]]
name = "New Health"
method = "GET"
url = "{{base_url}}/health"
`

	mergedBytes, err := TOMLToJSON(editedTOML, colPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v", err)
	}

	var merged map[string]any
	if err := json.Unmarshal(mergedBytes, &merged); err != nil {
		t.Fatalf("merged JSON invalid: %v", err)
	}

	// ルート拡張フィールド・_postman_id・event が保持されているか
	if merged["x_root_ext"] != float64(42) {
		t.Fatalf("lost x_root_ext: %v", merged["x_root_ext"])
	}
	info := merged["info"].(map[string]any)
	if info["_postman_id"] != "col-uuid-001" || info["x_custom_info"] != "keep-me" {
		t.Fatalf("lost info metadata: %v", info)
	}
	if info["schema"] != "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" {
		t.Fatalf("expected v2.1.0 schema, got %v", info["schema"])
	}

	// v2.1.0 auth 配列形式への変換
	colAuth := merged["auth"].(map[string]any)
	if _, isArr := colAuth["bearer"].([]any); !isArr {
		t.Fatalf("expected v2.1.0 bearer array, got %T", colAuth["bearer"])
	}

	// フォルダ階層 Users -> V2 に移動した req-1 のメタデータ保持を確認
	rootItems := merged["item"].([]any)
	if len(rootItems) != 2 { // Users folder + New Health
		t.Fatalf("expected 2 root items, got %d", len(rootItems))
	}
	usersFolder := rootItems[0].(map[string]any)
	if usersFolder["x_folder_ext"] != true {
		t.Fatalf("lost x_folder_ext on Users folder")
	}
	v2Folder := usersFolder["item"].([]any)[0].(map[string]any)
	if v2Folder["name"] != "V2" {
		t.Fatalf("expected V2 folder, got %v", v2Folder["name"])
	}
	req1 := v2Folder["item"].([]any)[0].(map[string]any)
	if req1["name"] != "Fetch User Renamed" {
		t.Fatalf("expected renamed request, got %v", req1["name"])
	}
	if req1["x_item_ext"] != "preserve-item" {
		t.Fatalf("lost x_item_ext")
	}
	if len(req1["event"].([]any)) != 1 || len(req1["response"].([]any)) != 1 {
		t.Fatalf("lost event or response on req-1")
	}
	if ppb := req1["protocolProfileBehavior"].(map[string]any); ppb["disableBodyPruning"] != true {
		t.Fatalf("lost protocolProfileBehavior")
	}

	// disabled ヘッダ復元 & 自由記述コメント非混入の確認
	req1Req := req1["request"].(map[string]any)
	headers := req1Req["header"].([]any)
	if len(headers) != 2 {
		t.Fatalf("expected 2 headers (Accept + disabled X-Disabled), got %d: %v", len(headers), headers)
	}
	h0 := headers[0].(map[string]any)
	if h0["key"] != "Accept" || h0["description"] != "JSON only" {
		t.Fatalf("lost header description: %v", h0)
	}
	h1 := headers[1].(map[string]any)
	if h1["key"] != "X-Disabled" || h1["disabled"] != true {
		t.Fatalf("expected disabled X-Disabled restored, got %v", h1)
	}
}

func TestParseTOMLMutualExclusionBodyError(t *testing.T) {
	badTOML := `
[[request]]
url = "https://example.com"
body_type = "json"

[request.body]
mode = "graphql"
query = "{ hello }"
`
	if _, err := ParseTOML(badTOML); err == nil {
		t.Fatal("expected error when both body_type and [request.body] are specified")
	}
}

func TestFolderPathEscaping(t *testing.T) {
	parts := []string{"Auth/OAuth2", `Sub\Dir`, "Tokens"}
	joined := JoinFolderPath(parts)
	split := SplitFolderPath(joined)
	if len(split) != len(parts) {
		t.Fatalf("length mismatch: got %v, want %v", split, parts)
	}
	for i := range parts {
		if split[i] != parts[i] {
			t.Fatalf("part %d mismatch: got %q, want %q", i, split[i], parts[i])
		}
	}
}

func TestParseTOMLSyntaxErrorLine(t *testing.T) {
	cases := []struct {
		name     string
		tomlText string
		wantLine int
	}{
		{
			name: "invalid operator on line 4",
			tomlText: strings.Join([]string{
				"[collection]",
				`name = "Sample"`,
				"[[request]]",
				`method = = "GET"`,
				`url = "https://example.com"`,
			}, "\n"),
			wantLine: 4,
		},
		{
			name: "duplicate key on line 5",
			tomlText: strings.Join([]string{
				"[collection]",
				`name = "Sample"`,
				"[[request]]",
				`url = "https://example.com"`,
				`url = "https://example.org"`,
			}, "\n"),
			wantLine: 5,
		},
		{
			name: "unclosed string on line 3",
			tomlText: strings.Join([]string{
				"[[request]]",
				`method = "GET"`,
				`url = "https://example.com`,
			}, "\n"),
			wantLine: 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseTOML(tc.tomlText)
			if err == nil {
				t.Fatal("expected parse error for invalid TOML")
			}

			var parseErr *ParseError
			if !errors.As(err, &parseErr) {
				t.Fatalf("expected *ParseError, got %T: %v", err, err)
			}
			if parseErr.Line() != tc.wantLine {
				t.Fatalf("expected line %d, got %d (err=%v)", tc.wantLine, parseErr.Line(), err)
			}
		})
	}
}

func TestProtocolProfileBehaviorRoundTripAndPreservation(t *testing.T) {
	colJSON := `{
  "info": {
    "name": "PPB Collection",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "protocolProfileBehavior": {
    "followRedirects": false,
    "maxRedirects": 3,
    "strictSSL": false,
    "disabledSystemHeaders": {
      "user-agent": true
    },
    "customCollectionFlag": "keep-me"
  },
  "item": [
    {
      "name": "FolderOnlyPPB",
      "protocolProfileBehavior": {
        "followAuthorizationHeader": true
      },
      "item": [
        {
          "id": "req-ppb-1",
          "name": "GetWithBody",
          "protocolProfileBehavior": {
            "disableBodyPruning": true,
            "followOriginalHttpMethod": true,
            "disabledSystemHeaders": {
              "accept-encoding": true
            },
            "unknownNested": {
              "nestedKey": "v1"
            }
          },
          "request": {
            "method": "GET",
            "url": "https://example.com/get"
          }
        }
      ]
    }
  ]
}`

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "ppb.postman_collection.json")
	if err := os.WriteFile(srcPath, []byte(colJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlOut, err := JSONToTOML(srcPath)
	if err != nil {
		t.Fatalf("JSONToTOML failed: %v", err)
	}

	// canonical snake_case キーで出力されていること
	for _, want := range []string{
		"[collection.protocol_profile_behavior]",
		"follow_redirects = false",
		"max_redirects = 3",
		"strict_ssl = false",
		`customCollectionFlag = "keep-me"`,
		"[collection.protocol_profile_behavior.disabled_system_headers]",
		"user-agent = true",
		"[[folder]]",
		`path = "FolderOnlyPPB"`,
		"[folder.protocol_profile_behavior]",
		"follow_authorization_header = true",
		"[request.protocol_profile_behavior]",
		"disable_body_pruning = true",
		"follow_original_http_method = true",
		"[request.protocol_profile_behavior.disabled_system_headers]",
		"accept-encoding = true",
		"[request.protocol_profile_behavior.unknownNested]",
		`nestedKey = "v1"`,
	} {
		if !strings.Contains(tomlOut, want) {
			t.Fatalf("expected %q in TOML output:\n%s", want, tomlOut)
		}
	}

	// TOML -> JSON round-trip
	mergedBytes, err := TOMLToJSON(tomlOut, srcPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v", err)
	}
	var merged map[string]any
	if err := json.Unmarshal(mergedBytes, &merged); err != nil {
		t.Fatal(err)
	}

	colPPB, ok := merged["protocolProfileBehavior"].(map[string]any)
	if !ok {
		t.Fatalf("missing collection protocolProfileBehavior: %v", merged)
	}
	if colPPB["followRedirects"] != false || colPPB["maxRedirects"] != float64(3) || colPPB["strictSSL"] != false {
		t.Fatalf("unexpected collection PPB fields: %v", colPPB)
	}
	if colPPB["customCollectionFlag"] != "keep-me" {
		t.Fatalf("lost unknown collection PPB field: %v", colPPB)
	}

	items := merged["item"].([]any)
	folder := items[0].(map[string]any)
	folderPPB := folder["protocolProfileBehavior"].(map[string]any)
	if folderPPB["followAuthorizationHeader"] != true {
		t.Fatalf("unexpected folder PPB: %v", folderPPB)
	}

	reqItem := folder["item"].([]any)[0].(map[string]any)
	reqPPB := reqItem["protocolProfileBehavior"].(map[string]any)
	if reqPPB["disableBodyPruning"] != true || reqPPB["followOriginalHttpMethod"] != true {
		t.Fatalf("unexpected request PPB: %v", reqPPB)
	}
	unknownNested, ok := reqPPB["unknownNested"].(map[string]any)
	if !ok || unknownNested["nestedKey"] != "v1" {
		t.Fatalf("lost unknownNested in request PPB: %v", reqPPB)
	}
}

func TestParseTOMLProtocolProfileBehaviorCamelCaseAndDelete(t *testing.T) {
	camelTOML := `
[collection]
name = "Camel PPB"

[collection.protocol_profile_behavior]
followRedirects = false
maxRedirects = 5
followOriginalHttpMethod = true
followAuthorizationHeader = true
disableBodyPruning = true
strictSSL = false
extraProp = 42

[collection.protocol_profile_behavior.disabledSystemHeaders]
"user-agent" = true

[[request]]
id = "r1"
method = "GET"
url = "https://example.com"

[request.protocol_profile_behavior]
follow_redirects = false
`
	doc, err := ParseTOML(camelTOML)
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}
	ppb := doc.Collection.ProtocolProfileBehavior
	if ppb == nil {
		t.Fatal("expected collection ProtocolProfileBehavior")
	}
	if ppb.FollowRedirects == nil || *ppb.FollowRedirects != false {
		t.Fatalf("FollowRedirects = %v, want false", ppb.FollowRedirects)
	}
	if ppb.MaxRedirects == nil || *ppb.MaxRedirects != 5 {
		t.Fatalf("MaxRedirects = %v, want 5", ppb.MaxRedirects)
	}
	if ppb.FollowOriginalHttpMethod == nil || !*ppb.FollowOriginalHttpMethod {
		t.Fatalf("FollowOriginalHttpMethod = %v, want true", ppb.FollowOriginalHttpMethod)
	}
	if ppb.FollowAuthorizationHeader == nil || !*ppb.FollowAuthorizationHeader {
		t.Fatalf("FollowAuthorizationHeader = %v, want true", ppb.FollowAuthorizationHeader)
	}
	if ppb.DisableBodyPruning == nil || !*ppb.DisableBodyPruning {
		t.Fatalf("DisableBodyPruning = %v, want true", ppb.DisableBodyPruning)
	}
	if ppb.StrictSSL == nil || *ppb.StrictSSL != false {
		t.Fatalf("StrictSSL = %v, want false", ppb.StrictSSL)
	}
	if !ppb.DisabledSystemHeaders["user-agent"] {
		t.Fatalf("DisabledSystemHeaders = %v", ppb.DisabledSystemHeaders)
	}
	if ppb.Extra["extraProp"] != int64(42) {
		t.Fatalf("Extra = %v", ppb.Extra)
	}

	// 元 JSON に未知キーがない状態で TOML 側から protocol_profile_behavior を削除すると JSON からも削除される
	baseRaw := map[string]any{
		"info": map[string]any{"name": "Test"},
		"item": []any{
			map[string]any{
				"id": "r1",
				"protocolProfileBehavior": map[string]any{
					"followRedirects": false,
				},
				"request": map[string]any{"method": "GET", "url": "https://example.com"},
			},
		},
	}
	docNoPPB, err := ParseTOML(`
[[request]]
id = "r1"
method = "GET"
url = "https://example.com"
`)
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeDocumentIntoCollection(docNoPPB, baseRaw)
	req0 := merged["item"].([]any)[0].(map[string]any)
	if _, exists := req0["protocolProfileBehavior"]; exists {
		t.Fatalf("expected protocolProfileBehavior to be deleted when removed in TOML, got %v", req0["protocolProfileBehavior"])
	}
}
