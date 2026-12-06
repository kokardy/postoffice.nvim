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
