package postman

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCollectionStatePersistence(t *testing.T) {
	k1 := CollectionStateKey("/a/b/../col.json", "", "Col")
	k2 := CollectionStateKey("/a/col.json", "", "Col")
	if len(k1) != 16 || k1 != k2 {
		t.Fatalf("expected deterministic 16-char key: k1=%q k2=%q", k1, k2)
	}

	// 空の stateDir は no-op
	emptyState, err := LoadCollectionState("", k1)
	if err != nil || len(emptyState) != 0 {
		t.Fatalf("expected empty state for empty stateDir, got %v, err=%v", emptyState, err)
	}
	if err := SaveCollectionState("", k1, map[string]*string{"a": strPtr("1")}); err != nil {
		t.Fatalf("expected nil error for empty stateDir, got %v", err)
	}

	stateDir := filepath.Join(t.TempDir(), "state")
	if err := SaveCollectionState(stateDir, k1, map[string]*string{
		"token": strPtr("abc"),
		"old":   nil,
	}); err != nil {
		t.Fatalf("SaveCollectionState failed: %v", err)
	}

	loaded, err := LoadCollectionState(stateDir, k1)
	if err != nil {
		t.Fatalf("LoadCollectionState failed: %v", err)
	}
	if loaded["token"].Value != "abc" || loaded["token"].Unset {
		t.Fatalf("unexpected token state: %+v", loaded["token"])
	}
	if !loaded["old"].Unset {
		t.Fatalf("expected old to be unset: %+v", loaded["old"])
	}

	// 部分更新しても既存キーが保持されること
	if err := SaveCollectionState(stateDir, k1, map[string]*string{
		"extra": strPtr("xyz"),
	}); err != nil {
		t.Fatalf("SaveCollectionState 2nd failed: %v", err)
	}
	loaded2, err := LoadCollectionState(stateDir, k1)
	if err != nil {
		t.Fatal(err)
	}
	if loaded2["token"].Value != "abc" || loaded2["extra"].Value != "xyz" || !loaded2["old"].Unset {
		t.Fatalf("unexpected merged state: %+v", loaded2)
	}
}

func TestSaveLocalOverride(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "dev.postman_environment.json")
	localPath := filepath.Join(dir, "dev.postman_environment.local.json")

	baseJSON := `{
  "id": "env-id-1",
  "name": "Dev",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "api_key", "value": "placeholder", "type": "secret", "enabled": true },
    { "key": "to_unset", "value": "base-val", "type": "default", "enabled": true },
    { "key": "untouched", "value": "keep", "enabled": true }
  ]
}`
	if err := os.WriteFile(basePath, []byte(baseJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte(`{
  "id": "local-id",
  "name": "Dev Local",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "local_only_rm", "value": "temp", "enabled": true },
    { "key": "local_keep", "value": "stay", "enabled": true }
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	err := SaveLocalOverride(basePath, map[string]*string{
		"api_key":       strPtr("real-secret"),
		"to_unset":      nil,
		"local_only_rm": nil,
		"added":         strPtr("new-val"),
	})
	if err != nil {
		t.Fatalf("SaveLocalOverride failed: %v", err)
	}

	env, err := LoadEnvironment(basePath)
	if err != nil {
		t.Fatalf("LoadEnvironment after SaveLocalOverride failed: %v", err)
	}
	eff := env.EffectiveVars()
	if eff["api_key"].Value != "real-secret" || eff["api_key"].Type != "secret" {
		t.Fatalf("api_key should preserve secret type and updated value: %+v", eff["api_key"])
	}
	if _, exists := eff["to_unset"]; exists {
		t.Fatal("to_unset should be disabled in effective vars")
	}
	if _, exists := eff["local_only_rm"]; exists {
		t.Fatal("local_only_rm should be removed")
	}
	if eff["untouched"].Value != "keep" || eff["local_keep"].Value != "stay" || eff["added"].Value != "new-val" {
		t.Fatalf("unexpected effective vars: %+v", eff)
	}

	// localPath 上でメタデータが保持され、local_only_rm が削除されていること
	rawBytes, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rawBytes, &rawMap); err != nil {
		t.Fatal(err)
	}
	if rawMap["id"] != "local-id" || rawMap["name"] != "Dev Local" {
		t.Fatalf("lost local metadata: %+v", rawMap)
	}
	vals := rawMap["values"].([]any)
	for _, elem := range vals {
		m := elem.(map[string]any)
		if m["key"] == "local_only_rm" {
			t.Fatal("local_only_rm should be deleted from local file")
		}
		if m["key"] == "to_unset" && m["enabled"] != false {
			t.Fatalf("to_unset should have enabled: false, got %+v", m)
		}
	}
}

func TestNormalizeAndMergeEvents(t *testing.T) {
	orig := []any{
		map[string]any{
			"id":     "ev-pre",
			"listen": "prerequest",
			"script": map[string]any{
				"id":   "sc-pre",
				"type": "text/javascript",
				"exec": []any{"console.log(1);", "console.log(2);"},
			},
		},
		map[string]any{
			"listen":   "test",
			"disabled": true,
			"script": map[string]any{
				"exec": []any{"// disabled"},
			},
		},
		map[string]any{
			"listen": "custom_listen",
			"script": map[string]any{
				"exec": "custom()",
			},
		},
	}

	pre, test := NormalizeEvents(orig)
	if pre != "console.log(1);\nconsole.log(2);" {
		t.Fatalf("unexpected pre: %q", pre)
	}
	if test != "" {
		t.Fatalf("disabled test should be ignored, got %q", test)
	}

	merged := MergeEvents(orig, "updated()\n", "pm.test('ok', () => {})")
	if len(merged) != 4 {
		t.Fatalf("expected 4 events (updated pre + disabled test + custom + new test), got %d", len(merged))
	}
	ev0 := merged[0].(map[string]any)
	if ev0["id"] != "ev-pre" || ev0["script"].(map[string]any)["id"] != "sc-pre" {
		t.Fatalf("lost event/script id: %+v", ev0)
	}
	exec0 := ev0["script"].(map[string]any)["exec"].([]any)
	if len(exec0) != 1 || exec0[0] != "updated()" {
		t.Fatalf("unexpected exec0: %+v", exec0)
	}

	// prerequest と test を空にすると、disabled と custom のみ残る
	cleared := MergeEvents(merged, "", "")
	if len(cleared) != 2 {
		t.Fatalf("expected 2 preserved events after clearing, got %d: %+v", len(cleared), cleared)
	}
}

func strPtr(s string) *string {
	return &s
}
