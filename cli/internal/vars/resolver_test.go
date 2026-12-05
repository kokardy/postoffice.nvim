package vars

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

func TestScopePriorityAndLocalOverride(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "dev.postman_environment.json")
	localPath := filepath.Join(dir, "dev.postman_environment.local.json")
	globalsPath := filepath.Join(dir, "team.postman_globals.json")

	if err := os.WriteFile(globalsPath, []byte(`{
  "name": "Globals",
  "values": [
    { "key": "host", "value": "global.example.com" },
    { "key": "only_global", "value": "gval" },
    { "key": "disabled_g", "value": "no", "enabled": false }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(envPath, []byte(`{
  "name": "Dev",
  "values": [
    { "key": "host", "value": "env.example.com" },
    { "key": "api_key", "value": "placeholder", "type": "secret" },
    { "key": "dup", "value": "first" },
    { "key": "dup", "value": "second" },
    { "key": "dup", "value": "third_disabled", "enabled": false }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(localPath, []byte(`{
  "name": "Dev Local",
  "values": [
    { "key": "api_key", "value": "real-local-secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	globals, err := postman.LoadGlobals(globalsPath)
	if err != nil {
		t.Fatal(err)
	}
	env, err := postman.LoadEnvironment(envPath)
	if err != nil {
		t.Fatal(err)
	}

	colVars := map[string]string{
		"host":     "col.example.com",
		"col_only": "cval",
		"nested":   "https://{{host}}/{{folder_var}}",
	}
	folderVars := []map[string]string{
		{"folder_var": "outer", "host": "folder1.example.com"},
		{"folder_var": "inner"},
	}

	r := NewResolver(globals, colVars, folderVars, env)

	// Environment が最優先になる
	if got, _ := r.Expand("{{nested}}"); got != "https://env.example.com/inner" {
		t.Fatalf("unexpected nested expansion: %q", got)
	}
	if got, _ := r.Expand("{{only_global}}"); got != "gval" {
		t.Fatalf("unexpected global expansion: %q", got)
	}
	// 後勝ち（有効エントリのみ）
	if got, _ := r.Expand("{{dup}}"); got != "second" {
		t.Fatalf("expected 'second' for duplicate key, got %q", got)
	}

	// Secret 引き継ぎ & マスク
	secVal, isSec := r.Expand("Bearer {{api_key}}")
	if !isSec || secVal != "Bearer real-local-secret" {
		t.Fatalf("unexpected secret expand: val=%q isSec=%v", secVal, isSec)
	}
	if masked := r.Mask(secVal); masked != "Bearer ********" {
		t.Fatalf("unexpected mask result: %q", masked)
	}

	// 未定義・無効化変数はリテラル残置 + warnings
	undef, _ := r.Expand("{{missing_var}}/{{disabled_g}}")
	if undef != "{{missing_var}}/{{disabled_g}}" {
		t.Fatalf("expected literals retained, got %q", undef)
	}
	if len(r.Warnings()) != 2 {
		t.Fatalf("expected 2 warnings, got %v", r.Warnings())
	}
}

func TestCycleDetectionAndDynamicVarsAndPathVars(t *testing.T) {
	r := NewResolver(nil, map[string]string{
		"a": "{{b}}",
		"b": "{{a}}",
		"v": "42",
	}, nil, nil)

	out, _ := r.Expand("{{a}}")
	if out == "" || len(r.Warnings()) == 0 {
		t.Fatalf("expected cycle warning, got out=%q warnings=%v", out, r.Warnings())
	}

	guid, _ := r.Expand("{{$guid}}")
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuidRe.MatchString(guid) {
		t.Fatalf("invalid $guid: %q", guid)
	}

	ts, _ := r.Expand("{{$timestamp}}")
	if ts == "" || ts == "{{$timestamp}}" {
		t.Fatalf("expected $timestamp expanded, got %q", ts)
	}

	resolvedURL := r.ExpandURLPathVars("https://example.com:8443/users/:userId/items/:itemId?a=1", map[string]string{
		"userId": "{{v}}",
		"itemId": "99",
	})
	if resolvedURL != "https://example.com:8443/users/42/items/99?a=1" {
		t.Fatalf("unexpected path var expansion: %q", resolvedURL)
	}
}
