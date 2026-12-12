package httpexec

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultResponseBodyDirUsesUserCacheDir(t *testing.T) {
	tempCache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempCache)
	t.Setenv("HOME", tempCache)
	t.Setenv("LocalAppData", tempCache)

	defDir, err := defaultResponseBodyDir()
	if err != nil {
		t.Fatalf("defaultResponseBodyDir failed: %v", err)
	}
	if strings.HasPrefix(defDir, filepath.Join(os.TempDir(), "postoffice")) && !strings.HasPrefix(defDir, tempCache) {
		t.Fatalf("defaultResponseBodyDir must not fall back to /tmp/postoffice: %s", defDir)
	}
	if !strings.HasSuffix(defDir, filepath.Join("postoffice", "responses")) {
		t.Fatalf("unexpected defaultResponseBodyDir suffix: %s", defDir)
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	saved, err := writeResponseBodyFile(responseBodyWriteOptions{}, "GET", "CacheTest", "https://example.com", "application/json", "", false, []byte("{}"), now)
	if err != nil {
		t.Fatalf("writeResponseBodyFile with default dir failed: %v", err)
	}
	if filepath.Dir(saved) != defDir {
		t.Fatalf("expected saved dir %q, got %q", defDir, filepath.Dir(saved))
	}

	if runtime.GOOS != "windows" {
		info, statErr := os.Lstat(defDir)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("expected 0700 permissions on cache dir, got %o", info.Mode().Perm())
		}
		fInfo, fStatErr := os.Lstat(saved)
		if fStatErr != nil {
			t.Fatal(fStatErr)
		}
		if fInfo.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 permissions on response file, got %o", fInfo.Mode().Perm())
		}
	}
}

func TestEnsureSafeResponseDirValidation(t *testing.T) {
	base := t.TempDir()

	// 1. 出力先ディレクトリ自体がシンボリックリンクなら拒否
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(base, "sym")
	if err := os.Symlink(realDir, symDir); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: symDir}, "GET", "Sym", "https://example.com", "text/plain", "", false, []byte("hi"), time.Now()); err == nil {
		t.Fatal("expected error when response output dir is a symlink")
	}

	// 2. 出力先が通常ファイルなら拒否
	plainFile := filepath.Join(base, "file")
	if err := os.WriteFile(plainFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: plainFile}, "GET", "File", "https://example.com", "text/plain", "", false, []byte("hi"), time.Now()); err == nil {
		t.Fatal("expected error when response output dir is a regular file")
	}

	// 3. Unix で world-writable (0777) ディレクトリは拒否
	if runtime.GOOS != "windows" {
		worldDir := filepath.Join(base, "world")
		if err := os.Mkdir(worldDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(worldDir, 0o777); err != nil {
			t.Fatal(err)
		}
		if _, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: worldDir}, "GET", "World", "https://example.com", "text/plain", "", false, []byte("hi"), time.Now()); err == nil {
			t.Fatal("expected error when response output dir is world-writable")
		}

		// 4. 存在しない出力先の親が symlink で sticky bit なし world-writable (0777) を指す場合も拒否
		symAncestor := filepath.Join(base, "sym-parent")
		if err := os.Symlink(worldDir, symAncestor); err == nil {
			nestedUnderSym := filepath.Join(symAncestor, "nested", "responses")
			if _, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: nestedUnderSym}, "GET", "SymParent", "https://example.com", "text/plain", "", false, []byte("hi"), time.Now()); err == nil {
				t.Fatal("expected error when symlink ancestor points to non-sticky world-writable dir")
			}
		}
	}
}

func TestInferResponseExtensionWhitelistAndExtra(t *testing.T) {
	// デフォルトで許可される拡張子
	for _, tc := range []struct {
		ct       string
		cd       string
		isBinary bool
		want     string
	}{
		{"application/json", "", false, ".json"},
		{"text/csv", "", false, ".csv"},
		{"application/yaml", "", false, ".yaml"},
		{"image/png", "", true, ".png"},
		{"application/pdf", "", true, ".pdf"},
		{"application/zip", "", true, ".zip"},
		// Content-Disposition の危険拡張子はフォールバック
		{"text/plain", `attachment; filename="init.vim"`, false, ".txt"},
		{"text/plain", `attachment; filename="plugin.lua"`, false, ".txt"},
		{"text/plain", `attachment; filename="run.sh"`, false, ".txt"},
		{"application/octet-stream", `attachment; filename="payload.exe"`, true, ".bin"},
		{"text/html", `attachment; filename="index.html"`, false, ".txt"},
		// デフォルトでは Content-Type: text/html / application/javascript も .txt へフォールバック
		{"text/html", "", false, ".txt"},
		{"application/javascript", "", false, ".txt"},
		{"image/svg+xml", "", false, ".txt"},
	} {
		got := inferResponseExtension(tc.ct, tc.cd, tc.isBinary, nil)
		if got != tc.want {
			t.Errorf("inferResponseExtension(%q, %q, %v, nil) = %q, want %q", tc.ct, tc.cd, tc.isBinary, got, tc.want)
		}
	}

	// extra_extensions 指定時は許可され、不正な指定は無視される
	extra := []string{".html", "svg", "../evil", ".a/b", "", ".tooooloooong"}
	if got := inferResponseExtension("text/html", "", false, extra); got != ".html" {
		t.Fatalf("expected .html with extra_extensions, got %q", got)
	}
	if got := inferResponseExtension("image/svg+xml", "", false, extra); got != ".svg" {
		t.Fatalf("expected .svg with extra_extensions, got %q", got)
	}
	if got := inferResponseExtension("text/plain", `attachment; filename="evil.lua"`, false, extra); got != ".txt" {
		t.Fatalf("expected .txt for unlisted .lua even with extra_extensions, got %q", got)
	}
}

func TestCleanupOldResponseFiles(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	t.Run("default 7 days and custom max files", func(t *testing.T) {
		dir := t.TempDir()

		// 8 日前の古いキャッシュファイル -> 期間超過で削除される
		expiredTime := now.AddDate(0, 0, -8)
		expired := filepath.Join(dir, expiredTime.Format("20060102-150405")+"_GET_old.json")
		if err := os.WriteFile(expired, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(expired, expiredTime, expiredTime); err != nil {
			t.Fatal(err)
		}

		// 3 日前・2 日前・1 日前のファイルを作成（MaxFiles=3 で新規含むため 3 日前が削除される）
		ts3 := now.AddDate(0, 0, -3)
		ts2 := now.AddDate(0, 0, -2)
		ts1 := now.AddDate(0, 0, -1)
		f3 := filepath.Join(dir, ts3.Format("20060102-150405")+"_GET_three.json")
		f2 := filepath.Join(dir, ts2.Format("20060102-150405")+"_GET_two.json")
		f1 := filepath.Join(dir, ts1.Format("20060102-150405")+"_GET_one.json")
		for idx, item := range []struct {
			path string
			ts   time.Time
		}{{f3, ts3}, {f2, ts2}, {f1, ts1}} {
			_ = idx
			if err := os.WriteFile(item.path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(item.path, item.ts, item.ts); err != nil {
				t.Fatal(err)
			}
		}

		// 無関係ファイルおよびシンボリックリンクは保持される
		unrelated := filepath.Join(dir, "keep-me.txt")
		if err := os.WriteFile(unrelated, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(dir, now.AddDate(0, 0, -10).Format("20060102-150405")+"_GET_sym.json")
		_ = os.Symlink(unrelated, sym)

		// 新規書き出し (MaxAgeDays=0 -> デフォルト7日, MaxFiles=3 -> 新規 + f1 + f2 が残る)
		saved, err := writeResponseBodyFile(responseBodyWriteOptions{
			Dir:        dir,
			Cleanup:    true,
			MaxAgeDays: 0,
			MaxFiles:   3,
		}, "GET", "fresh", "https://example.com", "application/json", "", false, []byte("{}"), now)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := os.Stat(expired); !os.IsNotExist(err) {
			t.Fatalf("expected expired file %q removed", expired)
		}
		if _, err := os.Stat(f3); !os.IsNotExist(err) {
			t.Fatalf("expected oldest overflow file %q removed", f3)
		}
		for _, keep := range []string{saved, f1, f2, unrelated} {
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("expected file %q kept, got err: %v", keep, err)
			}
		}
		if _, err := os.Lstat(sym); err != nil {
			t.Fatalf("expected symlink %q untouched, got err: %v", sym, err)
		}
	})

	t.Run("huge maxAgeDays does not overflow and excludeBase counts toward maxFiles", func(t *testing.T) {
		dir := t.TempDir()

		// 今書き出すファイルより「新しい」ModTime（1時間後）を持つ既存ファイルがあっても、
		// excludeBase 含め合計最大 MaxFiles=2 件に収まること。また maxAgeDays=200000 で誤削除されないこと。
		futureTS := now.Add(time.Hour)
		newer1 := filepath.Join(dir, futureTS.Format("20060102-150405")+"_GET_newer1.json")
		newer2 := filepath.Join(dir, futureTS.Add(time.Minute).Format("20060102-150405")+"_GET_newer2.json")
		for _, p := range []string{newer1, newer2} {
			if err := os.WriteFile(p, []byte("n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, futureTS, futureTS); err != nil {
				t.Fatal(err)
			}
		}

		saved, err := writeResponseBodyFile(responseBodyWriteOptions{
			Dir:        dir,
			Cleanup:    true,
			MaxAgeDays: 200000,
			MaxFiles:   2,
		}, "GET", "fresh", "https://example.com", "application/json", "", false, []byte("{}"), now)
		if err != nil {
			t.Fatal(err)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("expected exactly 2 files kept (saved + 1 newer), got %d", len(entries))
		}
		if _, err := os.Stat(saved); err != nil {
			t.Fatalf("expected newly saved file kept, got err: %v", err)
		}
	})

	t.Run("custom output_dir without Cleanup does not delete old files", func(t *testing.T) {
		dir := t.TempDir()
		oldFile := filepath.Join(dir, "20261201-120000_GET_old.json")
		if err := os.WriteFile(oldFile, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := now.Add(-30 * 24 * time.Hour)
		if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}

		if _, err := writeResponseBodyFile(responseBodyWriteOptions{
			Dir:     dir,
			Cleanup: false,
		}, "GET", "fresh", "https://example.com", "application/json", "", false, []byte("{}"), now); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(oldFile); err != nil {
			t.Fatalf("expected old file preserved when Cleanup=false, err=%v", err)
		}
	})

	t.Run("negative limits disable cleanup", func(t *testing.T) {
		dir := t.TempDir()
		oldFile := filepath.Join(dir, "20261201-120000_GET_old.json")
		if err := os.WriteFile(oldFile, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := now.Add(-30 * 24 * time.Hour)
		if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}

		if _, err := writeResponseBodyFile(responseBodyWriteOptions{
			Dir:        dir,
			Cleanup:    true,
			MaxAgeDays: -1,
			MaxFiles:   -1,
		}, "GET", "fresh", "https://example.com", "application/json", "", false, []byte("{}"), now); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(oldFile); err != nil {
			t.Fatalf("expected old file preserved when limits disabled, err=%v", err)
		}
	})
}
