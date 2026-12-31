package postman

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadCollectionRaw(t *testing.T) {
	t.Run("load valid v2.1.0 testdata collection", func(t *testing.T) {
		colPath := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")
		root, err := LoadCollectionRaw(colPath)
		if err != nil {
			t.Fatalf("LoadCollectionRaw failed: %v", err)
		}
		info, ok := AsMap(root["info"])
		if !ok {
			t.Fatalf("expected info map, got %T", root["info"])
		}
		if info["name"] != "Httpbin Test Collection" {
			t.Fatalf("unexpected info.name: %v", info["name"])
		}
		if info["schema"] != CollectionV21Schema {
			t.Fatalf("unexpected info.schema: %v", info["schema"])
		}
		items, ok := AsSlice(root["item"])
		if !ok || len(items) == 0 {
			t.Fatalf("expected non-empty item slice, got %v", root["item"])
		}
		events, ok := AsSlice(root["event"])
		if !ok || len(events) != 1 {
			t.Fatalf("expected collection event slice, got %v", root["event"])
		}
	})

	t.Run("load v2.0.0 collection", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "v20.postman_collection.json")
		content := `{
  "info": {
    "name": "Legacy v2.0",
    "schema": "https://schema.getpostman.com/json/collection/v2.0.0/collection.json",
    "version": { "major": 2, "minor": 0, "patch": 1 }
  },
  "auth": {
    "type": "bearer",
    "bearer": { "token": "legacy-tok" }
  },
  "item": []
}`
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		root, err := LoadCollectionRaw(p)
		if err != nil {
			t.Fatalf("LoadCollectionRaw v2.0 failed: %v", err)
		}
		info, _ := AsMap(root["info"])
		if ver := ExtractVersion(info["version"]); ver != "2.0.1" {
			t.Fatalf("expected version 2.0.1, got %q", ver)
		}
		a := NormalizeAuth(root["auth"])
		if a == nil || a.Type != "bearer" || a.Params["token"] != "legacy-tok" {
			t.Fatalf("unexpected v2.0 auth: %+v", a)
		}
	})

	t.Run("validation and error cases", func(t *testing.T) {
		dir := t.TempDir()

		if _, err := LoadCollectionRaw(filepath.Join(dir, "missing.json")); err == nil {
			t.Fatal("expected error for missing file")
		}

		badJSON := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(badJSON, []byte(`{"info":`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCollectionRaw(badJSON); err == nil {
			t.Fatal("expected error for malformed JSON")
		}

		nullJSON := filepath.Join(dir, "null.json")
		if err := os.WriteFile(nullJSON, []byte(`null`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCollectionRaw(nullJSON); err == nil {
			t.Fatal("expected error for null JSON root")
		}

		arrJSON := filepath.Join(dir, "array.json")
		if err := os.WriteFile(arrJSON, []byte(`[]`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCollectionRaw(arrJSON); err == nil {
			t.Fatal("expected error for non-object JSON root")
		}
	})
}

func TestExtractUnionsAndPrimitives(t *testing.T) {
	if got := ExtractString(nil); got != "" {
		t.Fatalf("ExtractString(nil) = %q, want empty", got)
	}
	if got := ExtractString("hello"); got != "hello" {
		t.Fatalf("ExtractString(string) = %q", got)
	}
	if got := ExtractString(float64(42)); got != "42" {
		t.Fatalf("ExtractString(42) = %q", got)
	}
	if got := ExtractString(float64(3.5)); got != "3.5" {
		t.Fatalf("ExtractString(3.5) = %q", got)
	}
	if got := ExtractString(true); got != "true" {
		t.Fatalf("ExtractString(true) = %q", got)
	}
	if got := ExtractString(false); got != "false" {
		t.Fatalf("ExtractString(false) = %q", got)
	}
	if got := ExtractString(map[string]any{"k": "v"}); got != `{"k":"v"}` {
		t.Fatalf("ExtractString(map) = %q", got)
	}

	if !ExtractBool(true) || ExtractBool(false) || ExtractBool("true") || ExtractBool(nil) {
		t.Fatal("ExtractBool returned unexpected result")
	}

	// description union: string | {content, type} | null
	if got := ExtractDescription(nil); got != "" {
		t.Fatalf("ExtractDescription(nil) = %q", got)
	}
	if got := ExtractDescription("plain text"); got != "plain text" {
		t.Fatalf("ExtractDescription(string) = %q", got)
	}
	if got := ExtractDescription(map[string]any{"content": "# Markdown", "type": "text/markdown"}); got != "# Markdown" {
		t.Fatalf("ExtractDescription(object) = %q", got)
	}
	if got := ExtractDescription(123); got != "" {
		t.Fatalf("ExtractDescription(int) = %q, want empty", got)
	}

	// version union: string | {major, minor, patch, identifier}
	if got := ExtractVersion(nil); got != "" {
		t.Fatalf("ExtractVersion(nil) = %q", got)
	}
	if got := ExtractVersion("1.2.3"); got != "1.2.3" {
		t.Fatalf("ExtractVersion(string) = %q", got)
	}
	if got := ExtractVersion(map[string]any{"major": float64(1), "minor": float64(2), "patch": float64(0)}); got != "1.2.0" {
		t.Fatalf("ExtractVersion(object) = %q", got)
	}
	if got := ExtractVersion(map[string]any{"major": float64(2), "minor": float64(1), "patch": float64(0), "identifier": "rc1"}); got != "2.1.0-rc1" {
		t.Fatalf("ExtractVersion(object with identifier) = %q", got)
	}
	if got := ExtractVersion(map[string]any{}); got != "" {
		t.Fatalf("ExtractVersion(empty map) = %q", got)
	}
}

func TestNormalizeAuthAndEncodeAuthV21(t *testing.T) {
	t.Run("v2.0 flat object normalization", func(t *testing.T) {
		raw := map[string]any{
			"type": "basic",
			"basic": map[string]any{
				"username": "u1",
				"password": "p1",
			},
		}
		got := NormalizeAuth(raw)
		if got == nil || got.Type != "basic" {
			t.Fatalf("unexpected auth: %+v", got)
		}
		if got.Params["username"] != "u1" || got.Params["password"] != "p1" {
			t.Fatalf("unexpected params: %+v", got.Params)
		}
	})

	t.Run("v2.1 array normalization", func(t *testing.T) {
		raw := map[string]any{
			"type": "apikey",
			"apikey": []any{
				map[string]any{"key": "key", "value": "X-API-Key", "type": "string"},
				map[string]any{"key": "value", "value": "secret", "type": "string"},
				map[string]any{"key": "in", "value": "header", "type": "string"},
				"ignored-non-map",
				map[string]any{"key": "", "value": "ignored"},
			},
		}
		got := NormalizeAuth(raw)
		if got == nil || got.Type != "apikey" {
			t.Fatalf("unexpected auth: %+v", got)
		}
		wantParams := map[string]string{
			"key":   "X-API-Key",
			"value": "secret",
			"in":    "header",
		}
		if !reflect.DeepEqual(got.Params, wantParams) {
			t.Fatalf("params = %+v, want %+v", got.Params, wantParams)
		}
	})

	t.Run("noauth and invalid auth inputs", func(t *testing.T) {
		noauth := NormalizeAuth(map[string]any{"type": "noauth"})
		if noauth == nil || noauth.Type != "noauth" || len(noauth.Params) != 0 {
			t.Fatalf("unexpected noauth: %+v", noauth)
		}
		if NormalizeAuth(nil) != nil {
			t.Fatal("expected nil for nil input")
		}
		if NormalizeAuth(map[string]any{}) != nil {
			t.Fatal("expected nil for empty map")
		}
		if NormalizeAuth(map[string]any{"bearer": []any{}}) != nil {
			t.Fatal("expected nil when type is missing")
		}
	})

	t.Run("EncodeAuthV21 and round trip", func(t *testing.T) {
		if EncodeAuthV21(nil) != nil {
			t.Fatal("expected nil for nil Auth")
		}
		if EncodeAuthV21(&Auth{Type: ""}) != nil {
			t.Fatal("expected nil for empty Type")
		}
		noauthMap := EncodeAuthV21(&Auth{Type: "noauth"})
		if noauthMap["type"] != "noauth" || len(noauthMap) != 1 {
			t.Fatalf("unexpected encoded noauth: %+v", noauthMap)
		}

		orig := &Auth{
			Type: "basic",
			Params: map[string]string{
				"username": "alice",
				"password": "pw",
			},
		}
		encoded := EncodeAuthV21(orig)
		arr, ok := AsSlice(encoded["basic"])
		if !ok || len(arr) != 2 {
			t.Fatalf("expected sorted v2.1 array of length 2, got %+v", encoded["basic"])
		}
		// キーが昇順 ("password", "username") でエンコードされていること
		first, _ := AsMap(arr[0])
		second, _ := AsMap(arr[1])
		if first["key"] != "password" || second["key"] != "username" {
			t.Fatalf("expected keys sorted, got %v, %v", first["key"], second["key"])
		}
		roundTripped := NormalizeAuth(encoded)
		if !reflect.DeepEqual(roundTripped, orig) {
			t.Fatalf("round trip mismatch: got %+v, want %+v", roundTripped, orig)
		}
	})

	t.Run("non-string auth attributes (bool and number) round trip", func(t *testing.T) {
		rawV21 := map[string]any{
			"type": "oauth1",
			"oauth1": []any{
				map[string]any{"key": "consumerKey", "value": "ck", "type": "string"},
				map[string]any{"key": "addParamsToHeader", "value": true, "type": "boolean"},
				map[string]any{"key": "addEmptyParamsToSign", "value": false, "type": "boolean"},
				map[string]any{"key": "maxBody", "value": float64(131072), "type": "number"},
			},
		}
		got := NormalizeAuth(rawV21)
		if got == nil || got.Type != "oauth1" {
			t.Fatalf("unexpected auth: %+v", got)
		}
		wantParams := map[string]string{
			"consumerKey":          "ck",
			"addParamsToHeader":    "true",
			"addEmptyParamsToSign": "false",
			"maxBody":              "131072",
		}
		if !reflect.DeepEqual(got.Params, wantParams) {
			t.Fatalf("params = %+v, want %+v", got.Params, wantParams)
		}
		reEncoded := EncodeAuthV21(got)
		reNormalized := NormalizeAuth(reEncoded)
		if !reflect.DeepEqual(reNormalized, got) {
			t.Fatalf("round trip mismatch: got %+v, want %+v", reNormalized, got)
		}

		// v2.0 flat object with bool/number
		rawV20 := map[string]any{
			"type": "edgegrid",
			"edgegrid": map[string]any{
				"accessToken": "at",
				"maxBody":     float64(65536),
				"extraFlag":   true,
			},
		}
		got20 := NormalizeAuth(rawV20)
		if got20 == nil || got20.Params["maxBody"] != "65536" || got20.Params["extraFlag"] != "true" {
			t.Fatalf("unexpected v2.0 non-string auth: %+v", got20)
		}
	})
}

func TestNormalizeHeaders(t *testing.T) {
	t.Run("string format headers", func(t *testing.T) {
		raw := "Accept: application/json\n  X-Custom: foo:bar  \n\nmalformed-line\n:missing-key\n"
		got := NormalizeHeaders(raw)
		if len(got) != 2 {
			t.Fatalf("expected 2 headers, got %d: %+v", len(got), got)
		}
		if got[0].Key != "Accept" || got[0].Value != "application/json" {
			t.Fatalf("unexpected header[0]: %+v", got[0])
		}
		if got[1].Key != "X-Custom" || got[1].Value != "foo:bar" {
			t.Fatalf("unexpected header[1]: %+v", got[1])
		}
	})

	t.Run("array format headers preserve raw and disabled", func(t *testing.T) {
		raw := []any{
			map[string]any{
				"key":         "Authorization",
				"value":       "Bearer tok",
				"description": map[string]any{"content": "Auth header"},
				"x_extra":     "keep-me",
			},
			map[string]any{
				"key":      "X-Trace",
				"value":    "1",
				"disabled": true,
			},
			map[string]any{"key": "", "value": "ignored"},
			"not-a-map",
		}
		got := NormalizeHeaders(raw)
		if len(got) != 2 {
			t.Fatalf("expected 2 headers, got %d: %+v", len(got), got)
		}
		if got[0].Key != "Authorization" || got[0].Disabled || got[0].Raw["x_extra"] != "keep-me" {
			t.Fatalf("unexpected header[0]: %+v", got[0])
		}
		if ExtractDescription(got[0].Description) != "Auth header" {
			t.Fatalf("unexpected header[0] description: %v", got[0].Description)
		}
		if got[1].Key != "X-Trace" || !got[1].Disabled {
			t.Fatalf("unexpected header[1]: %+v", got[1])
		}
	})

	t.Run("nil and invalid types", func(t *testing.T) {
		if NormalizeHeaders(nil) != nil {
			t.Fatal("expected nil for nil headers")
		}
		if NormalizeHeaders(12345) != nil {
			t.Fatal("expected nil for non-string/non-slice headers")
		}
	})
}

func TestNormalizeURLAndBuildPostmanURLObject(t *testing.T) {
	t.Run("string URL with query and fragment", func(t *testing.T) {
		got := NormalizeURL("https://api.example.com/items?q=hello%20world&flag&empty=#section")
		if got.BaseURL != "https://api.example.com/items" {
			t.Fatalf("BaseURL = %q", got.BaseURL)
		}
		if len(got.Query) != 3 {
			t.Fatalf("expected 3 query entries, got %d: %+v", len(got.Query), got.Query)
		}
		if got.Query[0].Key != "q" || got.Query[0].Value != "hello world" {
			t.Fatalf("unexpected query[0]: %+v", got.Query[0])
		}
		if got.Query[1].Key != "flag" || got.Query[1].Value != "" {
			t.Fatalf("unexpected query[1]: %+v", got.Query[1])
		}
		if got.Query[2].Key != "empty" || got.Query[2].Value != "" {
			t.Fatalf("unexpected query[2]: %+v", got.Query[2])
		}
	})

	t.Run("structured URL object without raw", func(t *testing.T) {
		rawObj := map[string]any{
			"protocol": "https",
			"host":     []any{"api", "example", "com"},
			"port":     "8443",
			"path": []any{
				"v1",
				map[string]any{"value": "users"},
				":id",
			},
			"query": []any{
				map[string]any{"key": "active", "value": "true", "x_q_ext": "keep"},
				map[string]any{"key": "debug", "value": "1", "disabled": true},
			},
			"variable": []any{
				map[string]any{"key": "id", "value": "99", "description": "user id", "x_v_ext": 7},
			},
		}
		got := NormalizeURL(rawObj)
		if got.BaseURL != "https://api.example.com:8443/v1/users/:id" {
			t.Fatalf("BaseURL = %q", got.BaseURL)
		}
		if len(got.Query) != 2 || got.Query[0].Raw["x_q_ext"] != "keep" || !got.Query[1].Disabled {
			t.Fatalf("unexpected Query: %+v", got.Query)
		}
		if len(got.PathVar) != 1 || got.PathVar[0].Key != "id" || got.PathVar[0].Value != "99" || got.PathVar[0].Raw["x_v_ext"] != 7 {
			t.Fatalf("unexpected PathVar: %+v", got.PathVar)
		}
	})

	t.Run("structured URL object with string host and path fallback to raw query", func(t *testing.T) {
		rawObj := map[string]any{
			"protocol": "http",
			"host":     "localhost",
			"path":     "items/list",
		}
		got := NormalizeURL(rawObj)
		if got.BaseURL != "http://localhost/items/list" {
			t.Fatalf("BaseURL = %q", got.BaseURL)
		}

		rawWithQuery := map[string]any{
			"raw": "{{base_url}}/search?k=v",
		}
		got2 := NormalizeURL(rawWithQuery)
		if got2.BaseURL != "{{base_url}}/search" || len(got2.Query) != 1 || got2.Query[0].Key != "k" {
			t.Fatalf("unexpected NormalizeURL result: %+v", got2)
		}
	})

	t.Run("BuildPostmanURLObject preserves raw metadata and avoids template colon split", func(t *testing.T) {
		queries := []QueryEntry{
			{Key: "a", Value: "1", Raw: map[string]any{"description": "alpha"}},
			{Key: "b", Value: "2", Disabled: true, Raw: map[string]any{"description": "beta"}},
		}
		pathVars := []VariableEntry{
			{Key: "id", Value: "42", Raw: map[string]any{"description": "id desc"}},
		}

		obj := BuildPostmanURLObject("https://api.example.com:8443/users/:id", queries, pathVars)
		if obj["raw"] != "https://api.example.com:8443/users/:id?a=1" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if obj["protocol"] != "https" || obj["port"] != "8443" {
			t.Fatalf("unexpected protocol/port: %v / %v", obj["protocol"], obj["port"])
		}
		if !reflect.DeepEqual(obj["host"], []any{"api", "example", "com"}) {
			t.Fatalf("unexpected host: %v", obj["host"])
		}
		if !reflect.DeepEqual(obj["path"], []any{"users", ":id"}) {
			t.Fatalf("unexpected path: %v", obj["path"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 2 || qArr[0].(map[string]any)["description"] != "alpha" || qArr[1].(map[string]any)["disabled"] != true {
			t.Fatalf("unexpected query array: %v", qArr)
		}
		vArr := obj["variable"].([]any)
		if len(vArr) != 1 || vArr[0].(map[string]any)["description"] != "id desc" {
			t.Fatalf("unexpected variable array: %v", vArr)
		}

		// {{host:port}} 形式のテンプレート変数内コロンをポート分割しないこと
		tmplObj := BuildPostmanURLObject("{{base_url}}/ping", nil, nil)
		if _, hasPort := tmplObj["port"]; hasPort {
			t.Fatalf("unexpected port extracted from template host: %v", tmplObj["port"])
		}
		if !reflect.DeepEqual(tmplObj["host"], []any{"{{base_url}}"}) {
			t.Fatalf("unexpected template host: %v", tmplObj["host"])
		}

		colonTmplObj := BuildPostmanURLObject("{{host:port}}/ping", nil, nil)
		if _, hasPort := colonTmplObj["port"]; hasPort {
			t.Fatalf("unexpected port extracted from colon-bearing template host: %v", colonTmplObj["port"])
		}
		if !reflect.DeepEqual(colonTmplObj["host"], []any{"{{host:port}}"}) {
			t.Fatalf("unexpected colon-bearing template host: %v", colonTmplObj["host"])
		}
	})

	t.Run("BuildPostmanURLObject extracts inline query and fragment", func(t *testing.T) {
		obj := BuildPostmanURLObject("https://api.example.com/search?q=go&empty=#results", nil, nil)
		if obj["raw"] != "https://api.example.com/search?q=go&empty=#results" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if obj["hash"] != "results" {
			t.Fatalf("unexpected hash: %v", obj["hash"])
		}
		if !reflect.DeepEqual(obj["path"], []any{"search"}) {
			t.Fatalf("expected clean path without query/hash, got: %v", obj["path"])
		}
		qArr, ok := obj["query"].([]any)
		if !ok || len(qArr) != 2 {
			t.Fatalf("expected 2 inline query entries, got: %v", obj["query"])
		}
		if qArr[0].(map[string]any)["key"] != "q" || qArr[0].(map[string]any)["value"] != "go" {
			t.Fatalf("unexpected query[0]: %v", qArr[0])
		}
		if qArr[1].(map[string]any)["key"] != "empty" || qArr[1].(map[string]any)["value"] != "" {
			t.Fatalf("unexpected query[1]: %v", qArr[1])
		}
	})

	t.Run("BuildPostmanURLObject merges inline query with explicit queries and preserves metadata", func(t *testing.T) {
		explicit := []QueryEntry{
			{Key: "limit", Value: "10", Raw: map[string]any{"description": "page size"}},
			{Key: "debug", Value: "1", Disabled: true, Raw: map[string]any{"description": "debug flag"}},
		}
		obj := BuildPostmanURLObject("https://api.example.com/items?inline=yes#top", explicit, nil)
		if obj["raw"] != "https://api.example.com/items?inline=yes&limit=10#top" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if obj["hash"] != "top" {
			t.Fatalf("unexpected hash: %v", obj["hash"])
		}
		if !reflect.DeepEqual(obj["path"], []any{"items"}) {
			t.Fatalf("unexpected path: %v", obj["path"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 3 {
			t.Fatalf("expected 3 merged queries (inline first + explicit), got %d: %v", len(qArr), qArr)
		}
		if qArr[0].(map[string]any)["key"] != "inline" || qArr[0].(map[string]any)["value"] != "yes" {
			t.Fatalf("expected inline query first, got: %v", qArr[0])
		}
		if qArr[1].(map[string]any)["key"] != "limit" || qArr[1].(map[string]any)["description"] != "page size" {
			t.Fatalf("expected explicit metadata preserved on query[1], got: %v", qArr[1])
		}
		if qArr[2].(map[string]any)["key"] != "debug" || qArr[2].(map[string]any)["disabled"] != true {
			t.Fatalf("expected disabled query[2], got: %v", qArr[2])
		}
	})

	t.Run("BuildPostmanURLObject preserves template variables in host path query and hash", func(t *testing.T) {
		explicit := []QueryEntry{
			{Key: "env", Value: "{{target_env}}"},
		}
		obj := BuildPostmanURLObject("{{base_url}}/users/{{user_id}}?token={{api_token}}&tag=v1#sec-{{section}}", explicit, nil)
		if obj["raw"] != "{{base_url}}/users/{{user_id}}?token={{api_token}}&tag=v1&env={{target_env}}#sec-{{section}}" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if obj["hash"] != "sec-{{section}}" {
			t.Fatalf("unexpected hash: %v", obj["hash"])
		}
		if !reflect.DeepEqual(obj["host"], []any{"{{base_url}}"}) {
			t.Fatalf("unexpected host: %v", obj["host"])
		}
		if !reflect.DeepEqual(obj["path"], []any{"users", "{{user_id}}"}) {
			t.Fatalf("unexpected path: %v", obj["path"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 3 {
			t.Fatalf("expected 3 queries, got %d: %v", len(qArr), qArr)
		}
		if qArr[0].(map[string]any)["value"] != "{{api_token}}" {
			t.Fatalf("template variable altered in inline query: %v", qArr[0])
		}
		if qArr[2].(map[string]any)["value"] != "{{target_env}}" {
			t.Fatalf("template variable altered in explicit query: %v", qArr[2])
		}
	})

	t.Run("BuildPostmanURLObject preserves percent-encoded inline queries and encodes explicit queries outside templates", func(t *testing.T) {
		explicit := []QueryEntry{
			{Key: "expr", Value: "a&b=c#d {{tok}}"},
		}
		obj := BuildPostmanURLObject("https://api.example.com/search?filter=a%26b&q=hello+world&tag=1%23frag&k=v", explicit, nil)
		wantRaw := "https://api.example.com/search?filter=a%26b&q=hello+world&tag=1%23frag&k=v&expr=a%26b%3Dc%23d%20{{tok}}"
		if obj["raw"] != wantRaw {
			t.Fatalf("raw URL = %v, want %v", obj["raw"], wantRaw)
		}
		if _, hasHash := obj["hash"]; hasHash {
			t.Fatalf("expected encoded %%23 not to be treated as fragment: %v", obj["hash"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 5 {
			t.Fatalf("expected 5 query entries, got %d: %v", len(qArr), qArr)
		}
		if qArr[0].(map[string]any)["value"] != "a&b" || qArr[1].(map[string]any)["value"] != "hello world" || qArr[2].(map[string]any)["value"] != "1#frag" {
			t.Fatalf("unexpected decoded query values: %v", qArr[:3])
		}
	})

	t.Run("BuildPostmanURLObject ignores # and ? inside template expressions", func(t *testing.T) {
		obj := BuildPostmanURLObject("https://api.example.com/{{section#1}}/{{path?a}}?x=1#real", nil, nil)
		if obj["raw"] != "https://api.example.com/{{section#1}}/{{path?a}}?x=1#real" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if obj["hash"] != "real" {
			t.Fatalf("hash = %v, want real", obj["hash"])
		}
		if !reflect.DeepEqual(obj["path"], []any{"{{section#1}}", "{{path?a}}"}) {
			t.Fatalf("unexpected path: %v", obj["path"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 1 || qArr[0].(map[string]any)["key"] != "x" || qArr[0].(map[string]any)["value"] != "1" {
			t.Fatalf("unexpected query: %v", qArr)
		}
	})

	t.Run("BuildPostmanURLObject handles duplicate query keys and scheme-less URLs", func(t *testing.T) {
		obj := BuildPostmanURLObject("api.example.com/items?tag=a&tag=b", []QueryEntry{{Key: "tag", Value: "c"}}, nil)
		if obj["raw"] != "api.example.com/items?tag=a&tag=b&tag=c" {
			t.Fatalf("unexpected raw URL: %v", obj["raw"])
		}
		if _, hasProto := obj["protocol"]; hasProto {
			t.Fatalf("expected no protocol for scheme-less URL, got %v", obj["protocol"])
		}
		qArr := obj["query"].([]any)
		if len(qArr) != 3 {
			t.Fatalf("expected 3 duplicate query entries, got %d: %v", len(qArr), qArr)
		}
	})
}

func TestNormalizeVariables(t *testing.T) {
	if NormalizeVariables("not-a-slice") != nil {
		t.Fatal("expected nil for non-slice variables")
	}
	vars := NormalizeVariables([]any{
		map[string]any{"key": "base_url", "value": "https://example.com", "x_var": "meta"},
		map[string]any{"name": "legacy_name", "value": "val", "disabled": true, "description": "legacy"},
		map[string]any{"value": "missing-key"},
		"invalid-elem",
	})
	if len(vars) != 2 {
		t.Fatalf("expected 2 variables, got %d: %+v", len(vars), vars)
	}
	if vars[0].Key != "base_url" || vars[0].Raw["x_var"] != "meta" {
		t.Fatalf("unexpected var[0]: %+v", vars[0])
	}
	if vars[1].Key != "legacy_name" || !vars[1].Disabled || vars[1].Description != "legacy" {
		t.Fatalf("unexpected var[1]: %+v", vars[1])
	}
}

func TestNormalizeBody(t *testing.T) {
	if NormalizeBody(nil) != nil || NormalizeBody(map[string]any{}) != nil {
		t.Fatal("expected nil for empty body")
	}
	if nb := NormalizeBody(map[string]any{"mode": "raw", "disabled": true}); nb == nil || !nb.Disabled {
		t.Fatalf("expected disabled body, got %+v", nb)
	}
	if NormalizeBody(map[string]any{"raw": "no-mode"}) != nil {
		t.Fatal("expected nil when mode is empty")
	}

	rawBody := NormalizeBody(map[string]any{
		"mode": "raw",
		"raw":  `{"ok":true}`,
		"options": map[string]any{
			"raw": map[string]any{"language": "json"},
		},
	})
	if rawBody == nil || rawBody.Mode != "raw" || rawBody.Raw != `{"ok":true}` || rawBody.Language != "json" {
		t.Fatalf("unexpected raw body: %+v", rawBody)
	}

	urlBody := NormalizeBody(map[string]any{
		"mode": "urlencoded",
		"urlencoded": []any{
			map[string]any{"key": "k1", "value": "v1"},
			map[string]any{"key": "k2", "value": "v2", "disabled": true},
			map[string]any{"key": "", "value": "skip"},
		},
	})
	if urlBody == nil || len(urlBody.URLEncoded) != 2 || !urlBody.URLEncoded[1].Disabled {
		t.Fatalf("unexpected urlencoded body: %+v", urlBody)
	}

	formBody := NormalizeBody(map[string]any{
		"mode": "formdata",
		"formdata": []any{
			map[string]any{"key": "title", "value": "hello"},
			map[string]any{"key": "doc1", "type": "file", "src": "/tmp/a.txt", "contentType": "text/plain"},
			map[string]any{"key": "doc2", "type": "file", "src": []any{"/tmp/b.bin"}, "disabled": true},
		},
	})
	if formBody == nil || len(formBody.FormData) != 3 {
		t.Fatalf("unexpected formdata body: %+v", formBody)
	}
	if formBody.FormData[0].Type != "text" || formBody.FormData[0].Value != "hello" {
		t.Fatalf("unexpected formdata[0]: %+v", formBody.FormData[0])
	}
	if formBody.FormData[1].Src != "/tmp/a.txt" || formBody.FormData[1].ContentType != "text/plain" {
		t.Fatalf("unexpected formdata[1]: %+v", formBody.FormData[1])
	}
	if formBody.FormData[2].Src != "/tmp/b.bin" || !formBody.FormData[2].Disabled {
		t.Fatalf("unexpected formdata[2]: %+v", formBody.FormData[2])
	}

	gqlBody := NormalizeBody(map[string]any{
		"mode": "graphql",
		"graphql": map[string]any{
			"query":     "{ user { id } }",
			"variables": `{"id":1}`,
		},
	})
	if gqlBody == nil || gqlBody.GraphQL.Query != "{ user { id } }" || gqlBody.GraphQL.Variables != `{"id":1}` {
		t.Fatalf("unexpected graphql body: %+v", gqlBody)
	}

	fileBody := NormalizeBody(map[string]any{
		"mode": "file",
		"file": map[string]any{"src": "payload.bin"},
	})
	if fileBody == nil || fileBody.FileSrc != "payload.bin" {
		t.Fatalf("unexpected file body: %+v", fileBody)
	}
}

func TestNonDestructivePreservation(t *testing.T) {
	if DeepCopyMap(nil) != nil {
		t.Fatal("DeepCopyMap(nil) should return nil")
	}

	colPath := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")
	orig, err := LoadCollectionRaw(colPath)
	if err != nil {
		t.Fatalf("LoadCollectionRaw failed: %v", err)
	}
	// 未知フィールドとアイテム内 event / response を含む構造でディープコピーの独立性を検証
	orig["x_unknown_root"] = map[string]any{"nested": []any{"a", "b"}}
	copied := DeepCopyMap(orig)

	// コピー側を書き換えても元データに影響しないこと
	copied["x_unknown_root"].(map[string]any)["nested"].([]any)[0] = "mutated"
	copiedEvents := copied["event"].([]any)
	copiedEvents[0].(map[string]any)["listen"] = "test"

	if orig["x_unknown_root"].(map[string]any)["nested"].([]any)[0] != "a" {
		t.Fatal("mutation on DeepCopyMap leaked to original map")
	}
	origEvents := orig["event"].([]any)
	if origEvents[0].(map[string]any)["listen"] != "prerequest" {
		t.Fatal("event mutation on DeepCopyMap leaked to original collection")
	}

	// testdata の Basics フォルダ内 item[0] が持つ event / response がコピー後にも保持されていること
	items := copied["item"].([]any)
	basicsFolder := items[1].(map[string]any)
	req0 := basicsFolder["item"].([]any)[0].(map[string]any)
	if ev, ok := AsSlice(req0["event"]); !ok || len(ev) != 1 {
		t.Fatalf("expected item event preserved, got %v", req0["event"])
	}
	if resp, ok := AsSlice(req0["response"]); !ok || len(resp) != 1 {
		t.Fatalf("expected item response preserved, got %v", req0["response"])
	}
}
