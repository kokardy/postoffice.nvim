package postman

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvironmentFromTestdata(t *testing.T) {
	envPath := filepath.Join("..", "..", "..", "testdata", "httpbin.postman_environment.json")
	env, err := LoadEnvironment(envPath)
	if err != nil {
		t.Fatalf("LoadEnvironment failed: %v", err)
	}
	if env.ID != "22222222-3333-4444-8555-666666666666" {
		t.Fatalf("unexpected ID: %q", env.ID)
	}
	if env.Name != "Httpbin Public" || env.Scope != "environment" {
		t.Fatalf("unexpected metadata: name=%q scope=%q", env.Name, env.Scope)
	}
	if len(env.Values) != 5 {
		t.Fatalf("expected 5 raw values including disabled, got %d", len(env.Values))
	}

	eff := env.EffectiveVars()
	if len(eff) != 4 {
		t.Fatalf("expected 4 effective vars, got %d: %+v", len(eff), eff)
	}
	if _, exists := eff["disabled_flag"]; exists {
		t.Fatal("disabled_flag should be excluded from EffectiveVars")
	}
	if eff["api_token"].Type != "secret" || eff["api_token"].Value != "demo-bearer-token-12345" {
		t.Fatalf("unexpected api_token: %+v", eff["api_token"])
	}
}

func TestLoadEnvironmentLocalOverride(t *testing.T) {
	t.Run("postman_environment.json overridden by .local.json", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "dev.postman_environment.json")
		localPath := filepath.Join(dir, "dev.postman_environment.local.json")

		baseJSON := `{
  "id": "env-1",
  "name": "Dev",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "base_url", "value": "https://dev.example.com", "type": "default", "enabled": true },
    { "key": "api_secret", "value": "base-secret", "type": "secret", "enabled": true },
    { "key": "only_base", "value": "keep-me", "enabled": true },
    { "key": "to_disable", "value": "enabled-in-base", "enabled": true }
  ]
}`
		localJSON := `{
  "name": "Dev Local",
  "values": [
    { "key": "base_url", "value": "http://127.0.0.1:8080" },
    { "key": "api_secret", "value": "local-secret" },
    { "key": "to_disable", "value": "ignored", "enabled": false },
    { "key": "local_only", "value": "added", "type": "secret" },
    { "key": "dup_local", "value": "first" },
    { "key": "dup_local", "value": "second" }
  ]
}`
		if err := os.WriteFile(basePath, []byte(baseJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(localJSON), 0o644); err != nil {
			t.Fatal(err)
		}

		env, err := LoadEnvironment(basePath)
		if err != nil {
			t.Fatalf("LoadEnvironment with local override failed: %v", err)
		}
		if env.ID != "env-1" || env.Name != "Dev" {
			t.Fatalf("base metadata should be preserved: id=%q name=%q", env.ID, env.Name)
		}

		eff := env.EffectiveVars()
		if eff["base_url"].Value != "http://127.0.0.1:8080" {
			t.Fatalf("base_url not overridden: %+v", eff["base_url"])
		}
		// ベースが secret の場合、local で type 未指定でも secret 属性が引き継がれる
		if eff["api_secret"].Value != "local-secret" || eff["api_secret"].Type != "secret" {
			t.Fatalf("api_secret should inherit secret type: %+v", eff["api_secret"])
		}
		if eff["only_base"].Value != "keep-me" {
			t.Fatalf("only_base should be preserved: %+v", eff["only_base"])
		}
		if _, exists := eff["to_disable"]; exists {
			t.Fatal("to_disable should be removed when local sets enabled: false")
		}
		if eff["local_only"].Value != "added" || eff["local_only"].Type != "secret" {
			t.Fatalf("unexpected local_only: %+v", eff["local_only"])
		}
		if eff["dup_local"].Value != "second" {
			t.Fatalf("dup_local should follow last-wins in local override: %+v", eff["dup_local"])
		}
	})

	t.Run("generic .json overridden by .local.json", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "custom.json")
		localPath := filepath.Join(dir, "custom.local.json")

		if err := os.WriteFile(basePath, []byte(`{"values":[{"key":"host","value":"remote"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(`{"values":[{"key":"host","value":"local"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}

		env, err := LoadEnvironment(basePath)
		if err != nil {
			t.Fatalf("LoadEnvironment failed: %v", err)
		}
		if got := env.EffectiveVars()["host"].Value; got != "local" {
			t.Fatalf("host = %q, want local", got)
		}
	})

	t.Run("invalid local json returns error", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "broken.postman_environment.json")
		localPath := filepath.Join(dir, "broken.postman_environment.local.json")

		if err := os.WriteFile(basePath, []byte(`{"values":[]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(`{invalid`), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := LoadEnvironment(basePath); err == nil {
			t.Fatal("expected error for malformed local override JSON")
		}
	})
}

func TestLoadEnvironmentAPIWrapperAndEdgeCases(t *testing.T) {
	t.Run("Postman REST API wrapper format for base and local", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "api.postman_environment.json")
		localPath := filepath.Join(dir, "api.postman_environment.local.json")

		baseWrapped := `{
  "environment": {
    "id": "wrapped-id",
    "name": "Wrapped Env",
    "_postman_variable_scope": "environment",
    "values": [
      { "key": "", "value": "ignored-empty-key" },
      { "key": "port", "value": 8080 },
      { "key": "debug", "value": true },
      { "key": "token", "value": "base-tok", "type": "secret" }
    ]
  }
}`
		localWrapped := `{
  "environment": {
    "values": [
      { "key": "token", "value": "local-tok" }
    ]
  }
}`
		if err := os.WriteFile(basePath, []byte(baseWrapped), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(localWrapped), 0o644); err != nil {
			t.Fatal(err)
		}

		env, err := LoadEnvironment(basePath)
		if err != nil {
			t.Fatalf("LoadEnvironment wrapper failed: %v", err)
		}
		if env.ID != "wrapped-id" || env.Name != "Wrapped Env" || env.Scope != "environment" {
			t.Fatalf("unexpected wrapper metadata: %+v", env)
		}
		eff := env.EffectiveVars()
		if len(eff) != 3 {
			t.Fatalf("expected 3 vars (empty key skipped), got %d: %+v", len(eff), eff)
		}
		if eff["port"].Value != "8080" || !eff["port"].Enabled {
			t.Fatalf("unexpected port var: %+v", eff["port"])
		}
		if eff["debug"].Value != "true" {
			t.Fatalf("unexpected debug var: %+v", eff["debug"])
		}
		if eff["token"].Value != "local-tok" || eff["token"].Type != "secret" {
			t.Fatalf("unexpected token var: %+v", eff["token"])
		}
	})

	t.Run("missing and malformed environment files return error", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := LoadEnvironment(filepath.Join(dir, "missing.json")); err == nil {
			t.Fatal("expected error for missing file")
		}
		badPath := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(badPath, []byte(`not-json`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEnvironment(badPath); err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})
}

func TestLoadGlobals(t *testing.T) {
	t.Run("load testdata globals", func(t *testing.T) {
		globalsPath := filepath.Join("..", "..", "..", "testdata", "httpbin.postman_globals.json")
		g, err := LoadGlobals(globalsPath)
		if err != nil {
			t.Fatalf("LoadGlobals failed: %v", err)
		}
		if g.ID != "44444444-5555-4666-8777-888888888888" || g.Name != "Postoffice Globals" || g.Scope != "globals" {
			t.Fatalf("unexpected globals metadata: %+v", g)
		}
		eff := g.EffectiveVars()
		if eff["user_agent"].Value != "postoffice.nvim/dev" || eff["base_url"].Value != "https://global-fallback.example.com" {
			t.Fatalf("unexpected globals effective vars: %+v", eff)
		}
	})

	t.Run("globals wrapper format and local override", func(t *testing.T) {
		dir := t.TempDir()
		gPath := filepath.Join(dir, "g.postman_globals.json")
		localPath := filepath.Join(dir, "g.postman_globals.local.json")

		if err := os.WriteFile(gPath, []byte(`{
  "globals": {
    "id": "g-wrap",
    "name": "Wrapped Globals",
    "_postman_variable_scope": "globals",
    "values": [
      { "key": "ua", "value": "v1" },
      { "key": "keep", "value": "base" },
      { "key": "off", "value": "no", "enabled": false }
    ]
  }
}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(`{"values":[{"key":"ua","value":"local-override"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}

		g, err := LoadGlobals(gPath)
		if err != nil {
			t.Fatalf("LoadGlobals wrapper failed: %v", err)
		}
		if g.ID != "g-wrap" || g.Name != "Wrapped Globals" {
			t.Fatalf("unexpected globals wrapper metadata: %+v", g)
		}
		eff := g.EffectiveVars()
		if eff["ua"].Value != "local-override" {
			t.Fatalf("LoadGlobals should apply .local.json override, got %q", eff["ua"].Value)
		}
		if eff["keep"].Value != "base" {
			t.Fatalf("non-overridden global var should be preserved, got %q", eff["keep"].Value)
		}
		if _, exists := eff["off"]; exists {
			t.Fatal("disabled global variable should not be in EffectiveVars")
		}
	})
}

func TestEffectiveVarsAndLocalOverridePath(t *testing.T) {
	var nilEnv *Environment
	if got := nilEnv.EffectiveVars(); len(got) != 0 {
		t.Fatalf("nil Environment EffectiveVars should be empty, got %+v", got)
	}

	env := &Environment{
		Values: []EnvVar{
			{Key: "dup", Value: "first", Enabled: true},
			{Key: "dup", Value: "disabled-second", Enabled: false},
			{Key: "win", Value: "one", Enabled: true},
			{Key: "win", Value: "two", Enabled: true},
		},
	}
	eff := env.EffectiveVars()
	if eff["dup"].Value != "first" {
		t.Fatalf("disabled entry should be skipped, keeping first enabled value, got %+v", eff["dup"])
	}
	if eff["win"].Value != "two" {
		t.Fatalf("later enabled entry should win, got %+v", eff["win"])
	}

	pathTests := []struct {
		in   string
		want string
	}{
		{"/tmp/dev.postman_environment.json", "/tmp/dev.postman_environment.local.json"},
		{"/tmp/custom.json", "/tmp/custom.local.json"},
		{"/tmp/dev.postman_environment.local.json", ""},
		{"/tmp/collection.toml", ""},
		{"/tmp/noext", ""},
	}
	for _, tc := range pathTests {
		if got := LocalOverridePath(tc.in); got != tc.want {
			t.Fatalf("LocalOverridePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMergeEnvironmentOverridePreservesSecretMetadata(t *testing.T) {
	t.Run("disabled secret key in local override preserves secret metadata in Values", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "env.postman_environment.json")
		localPath := filepath.Join(dir, "env.postman_environment.local.json")

		if err := os.WriteFile(basePath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "api_secret", "value": "init-secret", "type": "secret", "enabled": true },
    { "key": "plain", "value": "v1", "type": "default", "enabled": true }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(`{
  "values": [
    { "key": "api_secret", "value": "", "type": "secret", "enabled": false }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		env, err := LoadEnvironment(basePath)
		if err != nil {
			t.Fatalf("LoadEnvironment failed: %v", err)
		}
		if _, exists := env.EffectiveVars()["api_secret"]; exists {
			t.Fatal("disabled api_secret must not appear in EffectiveVars")
		}
		var foundSecret bool
		for _, v := range env.Values {
			if v.Key == "api_secret" {
				foundSecret = true
				if v.Type != "secret" || v.Enabled {
					t.Fatalf("expected disabled secret metadata preserved, got %+v", v)
				}
			}
		}
		if !foundSecret {
			t.Fatalf("expected disabled secret key retained in env.Values, got %+v", env.Values)
		}
	})

	t.Run("base disabled secret enabled in local override inherits secret type", func(t *testing.T) {
		dir := t.TempDir()
		basePath := filepath.Join(dir, "env.postman_environment.json")
		localPath := filepath.Join(dir, "env.postman_environment.local.json")

		if err := os.WriteFile(basePath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "disabled_secret", "value": "base-val", "type": "secret", "enabled": false }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localPath, []byte(`{
  "values": [
    { "key": "disabled_secret", "value": "override-val", "enabled": true }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		env, err := LoadEnvironment(basePath)
		if err != nil {
			t.Fatalf("LoadEnvironment failed: %v", err)
		}
		eff := env.EffectiveVars()
		got, exists := eff["disabled_secret"]
		if !exists {
			t.Fatal("expected disabled_secret to be enabled by local override")
		}
		if got.Value != "override-val" || got.Type != "secret" {
			t.Fatalf("expected secret type inherited for base disabled secret, got %+v", got)
		}
	})
}
