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
    "customCollectionFlag": "keep-me",
    "customRules": [
      { "host": "example.com", "enabled": true }
    ]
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

	// canonical snake_case キーおよびオブジェクト配列インラインテーブルが出力されていること
	for _, want := range []string{
		"[collection.protocol_profile_behavior]",
		"follow_redirects = false",
		"max_redirects = 3",
		"strict_ssl = false",
		`customCollectionFlag = "keep-me"`,
		`customRules = [{ enabled = true, host = "example.com" }]`,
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
	rules, ok := colPPB["customRules"].([]any)
	if !ok || len(rules) != 1 {
		t.Fatalf("expected customRules object array preserved, got %#v", colPPB["customRules"])
	}
	rule0, ok := rules[0].(map[string]any)
	if !ok || rule0["host"] != "example.com" || rule0["enabled"] != true {
		t.Fatalf("expected customRules[0] object preserved, got %#v", rules[0])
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

func TestParseTOMLProtocolProfileBehaviorCamelCaseDeleteAndStrictValidation(t *testing.T) {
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
followRedirects = true
follow_redirects = false
max_redirects = 0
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

	// snake_case と camelCase 混在時は決定的に snake_case が優先され、max_redirects = 0 も許容される
	reqPPB := doc.Requests[0].ProtocolProfileBehavior
	if reqPPB == nil || reqPPB.FollowRedirects == nil || *reqPPB.FollowRedirects != false {
		t.Fatalf("expected deterministic snake_case precedence (false), got %+v", reqPPB)
	}
	if reqPPB.MaxRedirects == nil || *reqPPB.MaxRedirects != 0 {
		t.Fatalf("expected max_redirects = 0 preserved, got %+v", reqPPB.MaxRedirects)
	}

	// 未知キーや request.protocolProfileBehavior を含んでいても TOML 側で削除すれば JSON からも削除されること
	baseRaw := map[string]any{
		"info": map[string]any{"name": "Test"},
		"item": []any{
			map[string]any{
				"id": "r1",
				"protocolProfileBehavior": map[string]any{
					"followRedirects": false,
					"customFlag":      "remove-me",
				},
				"request": map[string]any{
					"method": "GET",
					"url":    "https://example.com",
					"protocolProfileBehavior": map[string]any{
						"disableBodyPruning": true,
					},
				},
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
		t.Fatalf("expected item.protocolProfileBehavior to be deleted when removed in TOML, got %v", req0["protocolProfileBehavior"])
	}
	req0Inner := req0["request"].(map[string]any)
	if _, exists := req0Inner["protocolProfileBehavior"]; exists {
		t.Fatalf("expected request.protocolProfileBehavior to be cleaned up, got %v", req0Inner["protocolProfileBehavior"])
	}

	// 型不正・小数・負数の max_redirects は明確にエラーになること
	for _, badTOML := range []string{
		"[collection.protocol_profile_behavior]\nfollow_redirects = \"false\"\n",
		"[collection.protocol_profile_behavior]\nmax_redirects = 3.9\n",
		"[collection.protocol_profile_behavior]\nmax_redirects = -1\n",
		"[collection.protocol_profile_behavior]\ndisabled_system_headers = \"user-agent\"\n",
	} {
		if _, err := ParseTOML(badTOML); err == nil {
			t.Fatalf("expected ParseTOML error for invalid PPB TOML:\n%s", badTOML)
		}
	}
}

func TestAdvancedAuthRoundTrip(t *testing.T) {
	dir := t.TempDir()
	colPath := filepath.Join(dir, "adv_auth.postman_collection.json")

	origJSON := `{
  "info": {
    "name": "Advanced Auth",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "item": [
    {
      "id": "r-awsv4",
      "name": "AWSv4",
      "request": {
        "method": "GET",
        "url": "https://s3.amazonaws.com/bucket",
        "auth": {
          "type": "awsv4",
          "awsv4": [
            { "key": "accessKey", "value": "AKIA123", "type": "string" },
            { "key": "secretKey", "value": "{{aws_secret}}", "type": "string" },
            { "key": "addAuthDataToQuery", "value": true, "type": "boolean" }
          ]
        }
      }
    },
    {
      "id": "r-oauth2",
      "name": "OAuth2",
      "request": {
        "method": "GET",
        "url": "https://api.example.com/oauth2",
        "auth": {
          "type": "oauth2",
          "oauth2": [
            { "key": "accessToken", "value": "{{oauth2_tok}}", "type": "string" },
            { "key": "addTokenTo", "value": "header", "type": "string" }
          ]
        }
      }
    },
    {
      "id": "r-oauth1",
      "name": "OAuth1",
      "request": {
        "method": "POST",
        "url": "https://api.example.com/oauth1",
        "auth": {
          "type": "oauth1",
          "oauth1": [
            { "key": "consumerKey", "value": "ck", "type": "string" },
            { "key": "addParamsToHeader", "value": true, "type": "boolean" },
            { "key": "encodeOAuthSign", "value": false, "type": "boolean" }
          ]
        }
      }
    },
    {
      "id": "r-digest",
      "name": "Digest",
      "request": {
        "method": "GET",
        "url": "https://api.example.com/digest",
        "auth": {
          "type": "digest",
          "digest": [
            { "key": "username", "value": "u", "type": "string" },
            { "key": "algorithm", "value": "SHA-256", "type": "string" }
          ]
        }
      }
    },
    {
      "id": "r-ntlm",
      "name": "NTLM",
      "request": {
        "method": "GET",
        "url": "https://intranet.example.com/ntlm",
        "auth": {
          "type": "ntlm",
          "ntlm": [
            { "key": "username", "value": "jdoe", "type": "string" },
            { "key": "domain", "value": "CORP", "type": "string" }
          ]
        }
      }
    },
    {
      "id": "r-hawk",
      "name": "Hawk",
      "request": {
        "method": "GET",
        "url": "https://api.example.com/hawk",
        "auth": {
          "type": "hawk",
          "hawk": [
            { "key": "authId", "value": "id1", "type": "string" },
            { "key": "includePayloadHash", "value": true, "type": "boolean" }
          ]
        }
      }
    },
    {
      "id": "r-edgegrid",
      "name": "EdgeGrid",
      "request": {
        "method": "POST",
        "url": "https://akaa.example.com/edge",
        "auth": {
          "type": "edgegrid",
          "edgegrid": [
            { "key": "accessToken", "value": "at1", "type": "string" },
            { "key": "maxBody", "value": 131072, "type": "number" }
          ]
        }
      }
    }
  ]
}`
	if err := os.WriteFile(colPath, []byte(origJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText, err := JSONToTOML(colPath)
	if err != nil {
		t.Fatalf("JSONToTOML failed: %v", err)
	}
	for _, want := range []string{
		`type = "awsv4"`,
		`addAuthDataToQuery = "true"`,
		`type = "oauth2"`,
		`type = "oauth1"`,
		`addParamsToHeader = "true"`,
		`encodeOAuthSign = "false"`,
		`type = "digest"`,
		`type = "ntlm"`,
		`type = "hawk"`,
		`includePayloadHash = "true"`,
		`type = "edgegrid"`,
		`maxBody = "131072"`,
	} {
		if !strings.Contains(tomlText, want) {
			t.Fatalf("expected %q in TOML:\n%s", want, tomlText)
		}
	}

	mergedBytes, err := TOMLToJSON(tomlText, colPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v", err)
	}

	var merged map[string]any
	if err := json.Unmarshal(mergedBytes, &merged); err != nil {
		t.Fatalf("invalid merged JSON: %v", err)
	}
	items := merged["item"].([]any)
	if len(items) != 7 {
		t.Fatalf("expected 7 items, got %d", len(items))
	}
	// EdgeGrid maxBody と OAuth1 addParamsToHeader が保持されていること
	oauth1Req := items[2].(map[string]any)["request"].(map[string]any)
	oauth1Auth := oauth1Req["auth"].(map[string]any)
	if oauth1Auth["type"] != "oauth1" {
		t.Fatalf("unexpected oauth1 auth: %v", oauth1Auth)
	}
	edgeReq := items[6].(map[string]any)["request"].(map[string]any)
	edgeAuth := edgeReq["auth"].(map[string]any)
	edgeAttrs := edgeAuth["edgegrid"].([]any)
	foundMaxBody := false
	for _, elem := range edgeAttrs {
		m := elem.(map[string]any)
		if m["key"] == "maxBody" && m["value"] == "131072" {
			foundMaxBody = true
		}
	}
	if !foundMaxBody {
		t.Fatalf("expected maxBody=131072 preserved in edgegrid attrs: %v", edgeAttrs)
	}
}

func TestScriptsRoundTripAndNonDestructiveEvents(t *testing.T) {
	dir := t.TempDir()
	colPath := filepath.Join(dir, "scripts.postman_collection.json")

	origJSON := `{
  "info": {
    "name": "Scripted API",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "event": [
    {
      "id": "col-pre-id",
      "listen": "prerequest",
      "script": {
        "id": "col-sc-id",
        "type": "text/javascript",
        "exec": ["pm.collectionVariables.set('from_col', '1');", "console.log('col');"]
      }
    },
    {
      "listen": "test",
      "disabled": true,
      "script": { "exec": ["// disabled col test"] }
    }
  ],
  "item": [
    {
      "name": "FolderOnlyScript",
      "event": [
        {
          "listen": "prerequest",
          "script": { "exec": ["pm.variables.set('from_folder', '2');"] }
        }
      ],
      "item": [
        {
          "id": "r1",
          "name": "Run",
          "event": [
            {
              "listen": "test",
              "script": { "exec": ["pm.test('ok', function() {", "  pm.response.to.be.ok;", "});"] }
            },
            {
              "listen": "custom_hook",
              "script": { "exec": ["// keep me"] }
            }
          ],
          "request": {
            "method": "GET",
            "url": "https://example.com/ping"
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
	for _, want := range []string{"[collection.scripts]", "[folder.scripts]", "[request.scripts]", "FolderOnlyScript"} {
		if !strings.Contains(tomlOut, want) {
			t.Fatalf("expected %q in TOML:\n%s", want, tomlOut)
		}
	}

	// スクリプト編集 & 検証
	edited := strings.Replace(tomlOut, "console.log('col');", "console.log('col-edited');", 1)
	mergedBytes, err := TOMLToJSON(edited, colPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v", err)
	}

	var merged map[string]any
	if err := json.Unmarshal(mergedBytes, &merged); err != nil {
		t.Fatal(err)
	}

	colEvents := merged["event"].([]any)
	if len(colEvents) != 2 {
		t.Fatalf("expected 2 col events (updated prerequest + disabled test), got %d", len(colEvents))
	}
	colPre := colEvents[0].(map[string]any)
	if colPre["id"] != "col-pre-id" || colPre["script"].(map[string]any)["id"] != "col-sc-id" {
		t.Fatalf("lost col event metadata: %+v", colPre)
	}
	colExec := colPre["script"].(map[string]any)["exec"].([]any)
	if len(colExec) != 2 || colExec[1] != "console.log('col-edited');" {
		t.Fatalf("unexpected col exec lines: %+v", colExec)
	}

	folder := merged["item"].([]any)[0].(map[string]any)
	if len(folder["event"].([]any)) != 1 {
		t.Fatalf("expected folder event preserved")
	}
	reqItem := folder["item"].([]any)[0].(map[string]any)
	reqEvents := reqItem["event"].([]any)
	if len(reqEvents) != 2 {
		t.Fatalf("expected custom_hook + test preserved, got %d", len(reqEvents))
	}
}

func TestTOMLToJSONStandalone(t *testing.T) {
	t.Run("standalone.toml fixture", func(t *testing.T) {
		tomlBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "standalone.toml"))
		if err != nil {
			t.Fatal(err)
		}

		outBytes, err := TOMLToJSONWithOptions(string(tomlBytes), ConvertOptions{})
		if err != nil {
			t.Fatalf("TOMLToJSONWithOptions failed: %v", err)
		}

		var col map[string]any
		if err := json.Unmarshal(outBytes, &col); err != nil {
			t.Fatalf("invalid JSON output: %v\n%s", err, outBytes)
		}

		info := col["info"].(map[string]any)
		if info["name"] != "Standalone Test Requests" {
			t.Fatalf("info.name = %v, want Standalone Test Requests", info["name"])
		}
		if info["schema"] != "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" {
			t.Fatalf("unexpected info.schema: %v", info["schema"])
		}
		if _, hasID := info["_postman_id"]; hasID {
			t.Fatalf("standalone export must not generate _postman_id, got %v", info["_postman_id"])
		}

		// variables / auth
		vars := col["variable"].([]any)
		if len(vars) != 1 || vars[0].(map[string]any)["key"] != "base_url" {
			t.Fatalf("unexpected collection variables: %v", vars)
		}
		colAuth := col["auth"].(map[string]any)
		if colAuth["type"] != "bearer" {
			t.Fatalf("unexpected collection auth: %v", colAuth)
		}

		items := col["item"].([]any)
		if len(items) != 3 {
			t.Fatalf("expected 3 items, got %d", len(items))
		}

		// item[0]: unexpanded {{var}}, disabled header/query comments restored
		req0 := items[0].(map[string]any)["request"].(map[string]any)
		url0 := req0["url"].(map[string]any)
		if !strings.Contains(url0["raw"].(string), "{{base_url}}/status/:code?source=standalone-toml") {
			t.Fatalf("unexpected item[0] url.raw: %v", url0["raw"])
		}
		headers0 := req0["header"].([]any)
		if len(headers0) != 3 || headers0[2].(map[string]any)["key"] != "X-Disabled-Header" || headers0[2].(map[string]any)["disabled"] != true {
			t.Fatalf("expected disabled header restored, got: %v", headers0)
		}
		queries0 := url0["query"].([]any)
		if len(queries0) != 2 || queries0[1].(map[string]any)["key"] != "debug" || queries0[1].(map[string]any)["disabled"] != true {
			t.Fatalf("expected disabled query restored, got: %v", queries0)
		}

		// item[1]: raw JSON body preserves {{$guid}}
		req1 := items[1].(map[string]any)["request"].(map[string]any)
		body1 := req1["body"].(map[string]any)
		if body1["mode"] != "raw" || !strings.Contains(body1["raw"].(string), "{{$guid}}") {
			t.Fatalf("unexpected item[1] body: %v", body1)
		}

		// item[2]: noauth
		req2 := items[2].(map[string]any)["request"].(map[string]any)
		if req2["auth"].(map[string]any)["type"] != "noauth" {
			t.Fatalf("expected noauth on item[2], got: %v", req2["auth"])
		}
	})

	t.Run("rich standalone TOML with folders auth bodies scripts PPB inline query and hash", func(t *testing.T) {
		richTOML := `
[collection.variables]
base_url = "https://api.example.com"
# unused = "off"

[collection.protocol_profile_behavior]
follow_redirects = false

[collection.scripts]
prerequest = "console.log('col-pre');"

[[folder]]
path = "Admin"
description = "Admin endpoints"

[folder.auth]
type = "apikey"
key = "X-Admin-Key"
value = "{{admin_key}}"
in = "header"

[folder.scripts]
test = "pm.test('folder', () => {});"

[[request]]
id = "po-item-0-0"
name = "List Users"
folder = "Admin"
method = "GET"
url = "{{base_url}}/users?active=true#list"

[request.query]
role = "editor"
# verbose = "1"

[request.headers]
Accept = "application/json"
# X-Old = "disabled"

[request.protocol_profile_behavior]
disable_body_pruning = true

[request.scripts]
test = "pm.test('ok', () => {});"

[[request]]
id = "custom-req-id"
name = "Create User"
folder = "Admin"
method = "POST"
url = "{{base_url}}/users"
body_type = "json"
body = '{"name":"{{user_name}}"}'
`
		outBytes, err := TOMLToJSONWithOptions(richTOML, ConvertOptions{DefaultName: "Fallback API"})
		if err != nil {
			t.Fatalf("TOMLToJSONWithOptions failed: %v", err)
		}

		var col map[string]any
		if err := json.Unmarshal(outBytes, &col); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		info := col["info"].(map[string]any)
		if info["name"] != "Fallback API" {
			t.Fatalf("expected DefaultName fallback, got %v", info["name"])
		}
		if _, hasID := info["_postman_id"]; hasID {
			t.Fatalf("must omit _postman_id for standalone export")
		}
		if col["protocolProfileBehavior"].(map[string]any)["followRedirects"] != false {
			t.Fatalf("unexpected collection PPB: %v", col["protocolProfileBehavior"])
		}
		if len(col["event"].([]any)) != 1 {
			t.Fatalf("expected collection prerequest event, got %v", col["event"])
		}
		colVars := col["variable"].([]any)
		if len(colVars) != 2 || colVars[1].(map[string]any)["disabled"] != true {
			t.Fatalf("expected disabled collection var restored, got %v", colVars)
		}

		folder := col["item"].([]any)[0].(map[string]any)
		if folder["name"] != "Admin" || folder["description"] != "Admin endpoints" {
			t.Fatalf("unexpected folder: %v", folder)
		}
		if folder["auth"].(map[string]any)["type"] != "apikey" {
			t.Fatalf("unexpected folder auth: %v", folder["auth"])
		}
		if len(folder["event"].([]any)) != 1 {
			t.Fatalf("expected folder test event, got %v", folder["event"])
		}

		folderItems := folder["item"].([]any)
		item0 := folderItems[0].(map[string]any)
		if _, hasID := item0["id"]; hasID {
			t.Fatalf("expected po-item-* placeholder stripped on standalone export, got %v", item0["id"])
		}
		req0 := item0["request"].(map[string]any)
		url0 := req0["url"].(map[string]any)
		if url0["raw"] != "{{base_url}}/users?active=true&role=editor#list" {
			t.Fatalf("unexpected merged raw url: %v", url0["raw"])
		}
		if url0["hash"] != "list" {
			t.Fatalf("expected url.hash = list, got %v", url0["hash"])
		}
		if len(url0["query"].([]any)) != 3 || url0["query"].([]any)[2].(map[string]any)["disabled"] != true {
			t.Fatalf("expected inline + explicit + disabled queries, got %v", url0["query"])
		}
		if item0["protocolProfileBehavior"].(map[string]any)["disableBodyPruning"] != true {
			t.Fatalf("expected item PPB preserved")
		}

		item1 := folderItems[1].(map[string]any)
		if item1["id"] != "custom-req-id" {
			t.Fatalf("expected explicit non-placeholder id kept, got %v", item1["id"])
		}
		body1 := item1["request"].(map[string]any)["body"].(map[string]any)
		if body1["raw"] != `{"name":"{{user_name}}"}` {
			t.Fatalf("unexpected body1: %v", body1)
		}

		// JSON -> TOML -> JSON round-trip check
		tmpCol := filepath.Join(t.TempDir(), "exported.postman_collection.json")
		if err := os.WriteFile(tmpCol, outBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		roundTOML, err := JSONToTOML(tmpCol)
		if err != nil {
			t.Fatalf("JSONToTOML on exported JSON failed: %v", err)
		}
		roundBytes, err := TOMLToJSON(roundTOML, tmpCol)
		if err != nil {
			t.Fatalf("TOMLToJSON round-trip failed: %v", err)
		}
		var roundCol map[string]any
		if err := json.Unmarshal(roundBytes, &roundCol); err != nil {
			t.Fatal(err)
		}
		if roundCol["info"].(map[string]any)["name"] != "Fallback API" {
			t.Fatalf("round-trip lost info.name: %v", roundCol["info"])
		}
		roundFolder := roundCol["item"].([]any)[0].(map[string]any)
		roundFolderItems := roundFolder["item"].([]any)
		roundItem0 := roundFolderItems[0].(map[string]any)
		roundURL0 := roundItem0["request"].(map[string]any)["url"].(map[string]any)
		if len(roundURL0["query"].([]any)) != 3 || roundURL0["query"].([]any)[2].(map[string]any)["disabled"] != true {
			t.Fatalf("round-trip lost queries: %v", roundURL0["query"])
		}
		if roundItem0["protocolProfileBehavior"].(map[string]any)["disableBodyPruning"] != true {
			t.Fatalf("round-trip lost item PPB")
		}
		roundItem1 := roundFolderItems[1].(map[string]any)
		if roundItem1["id"] != "custom-req-id" {
			t.Fatalf("round-trip lost explicit id: %v", roundItem1["id"])
		}
		if roundItem1["request"].(map[string]any)["body"].(map[string]any)["raw"] != `{"name":"{{user_name}}"}` {
			t.Fatalf("round-trip lost body1: %v", roundItem1["request"])
		}
	})

	t.Run("info.name fallback rules", func(t *testing.T) {
		minimalTOML := "[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n"

		// standalone with no DefaultName -> "Untitled Collection"
		out1, err := TOMLToJSONWithOptions(minimalTOML, ConvertOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var c1 map[string]any
		if err := json.Unmarshal(out1, &c1); err != nil {
			t.Fatal(err)
		}
		if c1["info"].(map[string]any)["name"] != "Untitled Collection" {
			t.Fatalf("expected Untitled Collection, got %v", c1["info"])
		}

		// baseRaw with existing non-empty name keeps existing name over DefaultName
		doc, err := ParseTOML(minimalTOML)
		if err != nil {
			t.Fatal(err)
		}
		mergedKeep := MergeDocumentIntoCollectionWithOptions(doc, map[string]any{
			"info": map[string]any{"name": "Original Name", "_postman_id": "keep-id"},
		}, "Fallback Name")
		keepInfo := mergedKeep["info"].(map[string]any)
		if keepInfo["name"] != "Original Name" || keepInfo["_postman_id"] != "keep-id" {
			t.Fatalf("unexpected merged info: %v", keepInfo)
		}

		// baseRaw with empty name uses DefaultName
		mergedFill := MergeDocumentIntoCollectionWithOptions(doc, map[string]any{
			"info": map[string]any{"name": ""},
		}, "Filled Name")
		if mergedFill["info"].(map[string]any)["name"] != "Filled Name" {
			t.Fatalf("expected Filled Name, got %v", mergedFill["info"])
		}
	})
}
