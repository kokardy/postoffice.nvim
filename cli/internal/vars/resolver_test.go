package vars

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

func TestScopesMutationDirtyAndCollectionState(t *testing.T) {
	globals := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "g_var", Value: "g0", Enabled: true},
			{Key: "shared", Value: "from_global", Enabled: true},
		},
	}
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "e_var", Value: "e0", Enabled: true},
			{Key: "e_secret", Value: "init-sec", Type: "secret", Enabled: true},
		},
	}
	r := NewResolver(globals, map[string]string{
		"c_var":  "c0",
		"c_drop": "bye",
		"shared": "from_col",
	}, []map[string]string{
		{"shared": "from_folder"},
	}, env)

	// ApplyCollectionState does not mark dirtyCollection
	r.ApplyCollectionState(map[string]postman.StateEntry{
		"c_var":  {Value: "c_state"},
		"c_drop": {Unset: true},
	})
	if dirty := r.DirtyCollection(); len(dirty) != 0 {
		t.Fatalf("ApplyCollectionState should not mark dirty, got %+v", dirty)
	}
	if v, ok := r.GetScope("collection", "c_var"); !ok || v != "c_state" {
		t.Fatalf("expected c_state, got %q (%v)", v, ok)
	}
	if _, ok := r.GetScope("collection", "c_drop"); ok {
		t.Fatal("c_drop should be unset by collection state")
	}

	// Local scope overrides all
	r.SetScope("local", "shared", "from_local")
	if got, _ := r.Expand("{{shared}}"); got != "from_local" {
		t.Fatalf("local scope should win, got %q", got)
	}
	r.UnsetScope("local", "shared")
	if got, _ := r.Expand("{{shared}}"); got != "from_folder" {
		t.Fatalf("folder scope should win after local unset, got %q", got)
	}

	// Environment & Global mutations reflect immediately in Expand and Dirty*
	r.SetScope("environment", "e_var", "e1")
	r.SetScope("environment", "e_secret", "new-sec")
	if got, _ := r.Expand("{{e_var}}"); got != "e1" {
		t.Fatalf("expected e1, got %q", got)
	}
	if masked := r.Mask("tok=new-sec"); masked != "tok=********" {
		t.Fatalf("updated secret should be masked, got %q", masked)
	}

	r.UnsetScope("global", "g_var")
	if r.Has("g_var") {
		t.Fatal("g_var should be unset")
	}

	dirtyEnv := r.DirtyEnv()
	if dirtyEnv["e_var"] == nil || *dirtyEnv["e_var"] != "e1" {
		t.Fatalf("unexpected dirtyEnv: %+v", dirtyEnv)
	}
	dirtyGlobals := r.DirtyGlobals()
	if val, exists := dirtyGlobals["g_var"]; !exists || val != nil {
		t.Fatalf("expected nil entry for unset g_var, got %+v", dirtyGlobals)
	}

	// ClearScope marks all existing keys nil
	r.ClearScope("collection")
	dirtyCol := r.DirtyCollection()
	if val, exists := dirtyCol["c_var"]; !exists || val != nil {
		t.Fatalf("expected c_var cleared in dirtyCol: %+v", dirtyCol)
	}
	if m := r.ToMap("collection"); len(m) != 0 {
		t.Fatalf("expected empty collection map after clear, got %+v", m)
	}
}

func TestSecretMetadataPreservedAfterUnsetAndClear(t *testing.T) {
	globals := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "g_sec", Value: "g-init-secret", Type: "secret", Enabled: true},
		},
	}
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "api_key", Value: "env-init-secret", Type: "secret", Enabled: true},
		},
	}
	r := NewResolver(globals, nil, nil, env)

	// Unset -> Set でも secret 属性とマスキングが維持されること
	r.UnsetScope("environment", "api_key")
	if r.Has("api_key") {
		t.Fatal("api_key should be unset")
	}
	r.SetScope("environment", "api_key", "rotated-env-secret")
	val, isSec := r.Expand("{{api_key}}")
	if !isSec || val != "rotated-env-secret" {
		t.Fatalf("expected rotated secret with Secret=true, got val=%q isSec=%v", val, isSec)
	}
	if masked := r.Mask("Authorization: Bearer rotated-env-secret"); masked != "Authorization: Bearer ********" {
		t.Fatalf("re-set secret was not masked: %q", masked)
	}

	// Clear -> Set でも secret 属性とマスキングが維持されること
	r.ClearScope("global")
	r.SetScope("global", "g_sec", "rotated-global-secret")
	gVal, gSec := r.Expand("{{g_sec}}")
	if !gSec || gVal != "rotated-global-secret" {
		t.Fatalf("expected rotated global secret with Secret=true, got val=%q isSec=%v", gVal, gSec)
	}
	if masked := r.Mask("X-Global: rotated-global-secret"); masked != "X-Global: ********" {
		t.Fatalf("re-set global secret after clear was not masked: %q", masked)
	}
}

func TestSecretMetadataPreservedAcrossSaveAndReloadAfterUnset(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "dev.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Dev",
  "values": [
    { "key": "api_key", "value": "init-secret", "type": "secret", "enabled": true }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	env1, err := postman.LoadEnvironment(envPath)
	if err != nil {
		t.Fatalf("LoadEnvironment 1 failed: %v", err)
	}
	r1 := NewResolver(nil, nil, nil, env1)
	r1.UnsetScope("environment", "api_key")
	if err := postman.SaveLocalOverride(envPath, r1.DirtyEnv()); err != nil {
		t.Fatalf("SaveLocalOverride failed: %v", err)
	}

	env2, err := postman.LoadEnvironment(envPath)
	if err != nil {
		t.Fatalf("LoadEnvironment 2 failed: %v", err)
	}
	r2 := NewResolver(nil, nil, nil, env2)
	r2.SetScope("environment", "api_key", "reloaded-secret-val")

	val, isSec := r2.Expand("{{api_key}}")
	if !isSec || val != "reloaded-secret-val" {
		t.Fatalf("expected secret preserved across reload, got val=%q isSec=%v", val, isSec)
	}
	if masked := r2.Mask("Authorization: Bearer reloaded-secret-val"); masked != "Authorization: Bearer ********" {
		t.Fatalf("secret set after reload was not masked: %q", masked)
	}
}

func TestEmptySecretAndRFC3986Variants(t *testing.T) {
	env := &postman.Environment{
		Values: []postman.EnvVar{
			{Key: "empty_sec", Value: "", Type: "secret", Enabled: true},
			{Key: "rfc_sec", Value: "a b+c", Type: "secret", Enabled: true},
		},
	}
	r := NewResolver(nil, nil, nil, env)

	// 空のシークレット変数を展開しても、非シークレット接頭辞が誤マスクされないこと
	expandedEmpty, usedEmpty := r.Expand("prefix-{{empty_sec}}")
	if !usedEmpty || expandedEmpty != "prefix-" {
		t.Fatalf("expected usedSecret=true and \"prefix-\" for empty secret, got (%q, %v)", expandedEmpty, usedEmpty)
	}
	pathResult := r.ExpandURLPathVars("https://example.com/:p", map[string]string{"p": "prefix-{{empty_sec}}"})
	if got := r.Mask(pathResult); got != "https://example.com/prefix-" {
		t.Fatalf("empty secret should not cause non-secret prefix masking, got %q", got)
	}

	// 空白と予約文字の両方を含むシークレットについて QueryEscape / RFC3986(%20) / PathEscape がすべてマスクされること
	if _, used := r.Expand("{{rfc_sec}}"); !used {
		t.Fatal("expected used=true for non-empty secret")
	}
	for _, sample := range []string{
		"raw=a b+c",
		"query=a+b%2Bc",
		"rfc3986=a%20b%2Bc",
		"path=a%20b+c",
	} {
		masked := r.Mask(sample)
		if strings.Contains(masked, "b") || !strings.HasSuffix(masked, "=********") {
			t.Fatalf("expected all encoded forms masked for %q, got %q", sample, masked)
		}
	}
}

func TestUUIDAndRandIntFailClosed(t *testing.T) {
	// NOTE: パッケージグローバル変数 randRead を差し替えるため t.Parallel() とは併用しないこと
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	u1, u2 := newUUIDv4(), newUUIDv4()
	if !uuidRe.MatchString(u1) || !uuidRe.MatchString(u2) || u1 == u2 {
		t.Fatalf("unexpected newUUIDv4 outputs: u1=%q u2=%q", u1, u2)
	}
	for i := 0; i < 16; i++ {
		n := randInt(10, 20)
		if n < 10 || n > 20 {
			t.Fatalf("randInt(10, 20) out of bounds: %d", n)
		}
	}

	r := NewResolver(nil, nil, nil, nil)
	if guid, _ := r.Expand("{{$guid}}"); !uuidRe.MatchString(guid) {
		t.Fatalf("expected valid UUID from Expand({{$guid}}), got %q", guid)
	}

	orig := randRead
	defer func() { randRead = orig }()

	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if rec := recover(); rec == nil {
				t.Fatalf("%s: expected panic when randRead fails, got none", name)
			}
		}()
		fn()
	}

	for _, tc := range []struct {
		name string
		fn   func([]byte) (int, error)
	}{
		{
			name: "error",
			fn:   func([]byte) (int, error) { return 0, errors.New("mock entropy failure") },
		},
		{
			name: "short_read",
			fn: func(b []byte) (int, error) {
				if len(b) > 1 {
					return len(b) - 1, nil
				}
				return 0, nil
			},
		},
	} {
		randRead = tc.fn
		assertPanics(tc.name+"/newUUIDv4", func() { _ = newUUIDv4() })
		assertPanics(tc.name+"/randInt", func() { _ = randInt(10, 20) })
		assertPanics(tc.name+"/Expand($guid)", func() { _, _ = NewResolver(nil, nil, nil, nil).Expand("{{$guid}}") })
		assertPanics(tc.name+"/Expand($randomInt)", func() { _, _ = NewResolver(nil, nil, nil, nil).Expand("{{$randomInt}}") })
		assertPanics(tc.name+"/Expand($randomEmail)", func() { _, _ = NewResolver(nil, nil, nil, nil).Expand("{{$randomEmail}}") })
	}
}
