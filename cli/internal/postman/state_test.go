package postman

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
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

func TestMergeEventsPreservesSrcOnlyAndMultipleActiveEvents(t *testing.T) {
	// Issue 2: script.src のみ（exec なし）のイベントが、空文字列でも追加時でも破壊されないこと
	srcOnlyOrig := []any{
		map[string]any{
			"id":     "ev-src-pre",
			"listen": "prerequest",
			"script": map[string]any{
				"id":   "sc-src-pre",
				"type": "text/javascript",
				"src":  "hooks/pre.js",
			},
		},
		map[string]any{
			"id":     "ev-src-test",
			"listen": "test",
			"script": map[string]any{
				"id":   "sc-src-test",
				"type": "text/javascript",
				"src":  "hooks/test.js",
			},
		},
	}

	pre0, test0 := NormalizeEvents(srcOnlyOrig)
	if pre0 != "" || test0 != "" {
		t.Fatalf("expected empty normalized exec for src-only events, got pre=%q test=%q", pre0, test0)
	}

	preserved := MergeEvents(srcOnlyOrig, "", "")
	if len(preserved) != 2 {
		t.Fatalf("expected 2 src-only events preserved, got %d: %+v", len(preserved), preserved)
	}
	if preserved[0].(map[string]any)["id"] != "ev-src-pre" || preserved[1].(map[string]any)["id"] != "ev-src-test" {
		t.Fatalf("src-only event metadata lost: %+v", preserved)
	}

	// 新規インラインスクリプト追加時も src-only イベントは残る
	withInline := MergeEvents(srcOnlyOrig, "console.log('inline');", "")
	if len(withInline) != 3 {
		t.Fatalf("expected 3 events (2 src-only + 1 inline), got %d: %+v", len(withInline), withInline)
	}
	if withInline[0].(map[string]any)["script"].(map[string]any)["src"] != "hooks/pre.js" {
		t.Fatalf("src-only prerequest was overwritten: %+v", withInline[0])
	}

	// Issue 3: 複数イベントが未編集のときは元の分割構造・ID・メタデータをそのまま維持すること
	multiOrig := []any{
		map[string]any{
			"id":     "pre-1",
			"listen": "prerequest",
			"script": map[string]any{
				"id":   "sc-pre-1",
				"exec": []any{"step1();"},
			},
		},
		map[string]any{
			"id":     "pre-2",
			"listen": "prerequest",
			"script": map[string]any{
				"id":   "sc-pre-2",
				"exec": []any{"step2();"},
			},
		},
		map[string]any{
			"id":     "test-1",
			"listen": "test",
			"script": map[string]any{
				"id":   "sc-test-1",
				"exec": []any{"check1();"},
			},
		},
		map[string]any{
			"id":     "test-2",
			"listen": "test",
			"script": map[string]any{
				"id":   "sc-test-2",
				"exec": []any{"check2();"},
			},
		},
	}

	pre1, test1 := NormalizeEvents(multiOrig)
	// TOML 複数行往復で末尾改行が付与された場合でも未編集扱いになること
	unchangedMerged := MergeEvents(multiOrig, pre1+"\n", test1+"\n")
	if len(unchangedMerged) != 4 {
		t.Fatalf("expected all 4 split events preserved when unchanged, got %d: %+v", len(unchangedMerged), unchangedMerged)
	}
	for i, wantID := range []string{"pre-1", "pre-2", "test-1", "test-2"} {
		if unchangedMerged[i].(map[string]any)["id"] != wantID {
			t.Fatalf("event[%d] id = %v, want %s", i, unchangedMerged[i].(map[string]any)["id"], wantID)
		}
	}

	// prerequest のみ編集した場合は prerequest は更新され、未編集の test 2件は分割構造のまま維持される
	editedMerged := MergeEvents(multiOrig, "editedPre();", test1+"\n")
	if len(editedMerged) != 3 {
		t.Fatalf("expected 3 events (1 edited pre + 2 unchanged test), got %d: %+v", len(editedMerged), editedMerged)
	}
	if editedMerged[0].(map[string]any)["id"] != "pre-1" {
		t.Fatalf("expected edited pre to preserve first event metadata, got %+v", editedMerged[0])
	}
	if editedMerged[1].(map[string]any)["id"] != "test-1" || editedMerged[2].(map[string]any)["id"] != "test-2" {
		t.Fatalf("expected unchanged test events preserved, got %+v", editedMerged[1:])
	}
}

func TestCollectionStateKeyDistinctStandaloneSources(t *testing.T) {
	dir := t.TempDir()
	k1 := CollectionStateKey(filepath.Join(dir, "a.toml"), dir, "")
	k2 := CollectionStateKey(filepath.Join(dir, "b.toml"), dir, "")
	if k1 == k2 {
		t.Fatalf("expected distinct state keys for different standalone toml files, both got %q", k1)
	}
}

func TestFileLockStaleCleanupAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	key := CollectionStateKey(filepath.Join(dir, "col.json"), dir, "Col")
	targetPath := collectionStatePath(stateDir, key)
	lockPath := targetPath + ".lock"

	// 30秒以上前の古いロックファイルを生成し、自動クリーンアップされることを確認
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleTime := time.Now().Add(-31 * time.Second)
	if err := os.Chtimes(lockPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	if err := SaveCollectionState(stateDir, key, map[string]*string{"stale_ok": strPtr("1")}); err != nil {
		t.Fatalf("SaveCollectionState should clean up stale lock: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock file should be removed after SaveCollectionState, stat err=%v", err)
	}

	// 並行書き込みでロストアップデートが起きないこと（SaveCollectionState & SaveLocalOverride）
	baseEnvPath := filepath.Join(dir, "conc.postman_environment.json")
	if err := os.WriteFile(baseEnvPath, []byte(`{"name":"Conc","values":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	const workers = 10
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			k := fmt.Sprintf("col_%d", i)
			v := fmt.Sprintf("val_%d", i)
			if err := SaveCollectionState(stateDir, key, map[string]*string{k: &v}); err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			k := fmt.Sprintf("env_%d", i)
			v := fmt.Sprintf("eval_%d", i)
			if err := SaveLocalOverride(baseEnvPath, map[string]*string{k: &v}); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent save error: %v", err)
	}

	loadedState, err := LoadCollectionState(stateDir, key)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < workers; i++ {
		k := fmt.Sprintf("col_%d", i)
		if loadedState[k].Value != fmt.Sprintf("val_%d", i) {
			t.Fatalf("missing concurrent collection state key %s: %+v", k, loadedState)
		}
	}

	loadedEnv, err := LoadEnvironment(baseEnvPath)
	if err != nil {
		t.Fatal(err)
	}
	eff := loadedEnv.EffectiveVars()
	for i := 0; i < workers; i++ {
		k := fmt.Sprintf("env_%d", i)
		if eff[k].Value != fmt.Sprintf("eval_%d", i) {
			t.Fatalf("missing concurrent env override key %s: %+v", k, eff)
		}
	}
	localLock := LocalOverridePath(baseEnvPath) + ".lock"
	if _, err := os.Stat(localLock); !os.IsNotExist(err) {
		t.Fatalf("local override lock file should be removed, stat err=%v", err)
	}
}

func TestSaveCollectionStateDirPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permissions are not enforced on Windows")
	}

	root := t.TempDir()

	// 1. 新規 stateDir（ネストした親ディレクトリ含む）は 0700、状態ファイルは 0600 で作成されること
	nestedParent := filepath.Join(root, "nested")
	stateDir := filepath.Join(nestedParent, "state")
	key := CollectionStateKey("/tmp/c.json", "", "Col")
	if err := SaveCollectionState(stateDir, key, map[string]*string{"k": strPtr("v")}); err != nil {
		t.Fatalf("SaveCollectionState failed: %v", err)
	}

	for _, dirPath := range []string{nestedParent, stateDir} {
		info, err := os.Stat(dirPath)
		if err != nil {
			t.Fatalf("stat %s failed: %v", dirPath, err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected dir %s perm 0700, got %04o", dirPath, perm)
		}
	}
	stateFileInfo, err := os.Stat(collectionStatePath(stateDir, key))
	if err != nil {
		t.Fatal(err)
	}
	if perm := stateFileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected state file perm 0600, got %04o", perm)
	}

	// 2. 既存の 0755 stateDir は上書き変更されないこと
	preDir := filepath.Join(root, "preexisting")
	if err := os.MkdirAll(preDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(preDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveCollectionState(preDir, key, map[string]*string{"k2": strPtr("v2")}); err != nil {
		t.Fatalf("SaveCollectionState on preexisting dir failed: %v", err)
	}
	preInfo, err := os.Stat(preDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := preInfo.Mode().Perm(); perm != 0o755 {
		t.Fatalf("expected preexisting stateDir perm 0755 preserved, got %04o", perm)
	}

	// 3. プロジェクト側の通常 WithFileLock / writeFileAtomic は 0700 に制限されず既存の 0755 (umask 適用) 動作を維持すること
	refDir := filepath.Join(root, "ref-0755")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	refInfo, err := os.Stat(refDir)
	if err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(root, "project-lock-dir")
	if err := WithFileLock(filepath.Join(projDir, "col.json"), func() error { return nil }); err != nil {
		t.Fatalf("WithFileLock failed: %v", err)
	}
	projInfo, err := os.Stat(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := projInfo.Mode().Perm(); perm != refInfo.Mode().Perm() {
		t.Fatalf("expected project lock dir perm %04o, got %04o", refInfo.Mode().Perm(), perm)
	}

	// writeFileAtomicWithDirPerm (0700) および writeFileAtomic (0755 維持) の単体動作も検証
	atomicPrivateDir := filepath.Join(root, "atomic-private")
	if err := writeFileAtomicWithDirPerm(filepath.Join(atomicPrivateDir, "state.json"), []byte("{}\n"), 0o600, 0o700); err != nil {
		t.Fatalf("writeFileAtomicWithDirPerm failed: %v", err)
	}
	atomicPrivateInfo, err := os.Stat(atomicPrivateDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := atomicPrivateInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("expected writeFileAtomicWithDirPerm dir perm 0700, got %04o", perm)
	}

	projWriteDir := filepath.Join(root, "project-write-dir")
	if err := writeFileAtomic(filepath.Join(projWriteDir, "env.local.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("writeFileAtomic failed: %v", err)
	}
	projWriteInfo, err := os.Stat(projWriteDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := projWriteInfo.Mode().Perm(); perm != refInfo.Mode().Perm() {
		t.Fatalf("expected project writeFileAtomic dir perm %04o, got %04o", refInfo.Mode().Perm(), perm)
	}
}

func strPtr(s string) *string {
	return &s
}
