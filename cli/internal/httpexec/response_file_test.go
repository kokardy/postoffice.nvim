package httpexec

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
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
		symErr := os.Symlink(unrelated, sym)
		if symErr != nil && runtime.GOOS != "windows" {
			t.Fatalf("os.Symlink failed: %v", symErr)
		}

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
		if symErr == nil {
			if _, err := os.Lstat(sym); err != nil {
				t.Fatalf("expected symlink %q untouched, got err: %v", sym, err)
			}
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

func TestReadResponseBodyStreamLimitsAndGzipBomb(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	// 1. 平文ストリームが MaxResponseBodyBytes (32KB) を超えるとエラー＆部分ファイルが残らない
	outDir := t.TempDir()
	oversized := bytes.Repeat([]byte("A"), 64*1024)
	_, err := readResponseBodyStream(
		bytes.NewReader(oversized),
		"text/plain",
		"",
		"GET",
		"TooBig",
		"https://example.com",
		1024,
		32*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err == nil || !strings.Contains(err.Error(), "maximum size limit") {
		t.Fatalf("expected max response size error, got: %v", err)
	}
	entries, readErr := os.ReadDir(outDir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no leftover partial files, got %d", len(entries))
	}

	// 2. max_inline_bytes <= 0 (-1) でも MaxResponseBodyBytes 全体上限が効く
	_, err = readResponseBodyStream(
		bytes.NewReader(bytes.Repeat([]byte("B"), 8192)),
		"text/plain",
		"",
		"GET",
		"UnlimitedInline",
		"https://example.com",
		-1,
		4096,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err == nil || !strings.Contains(err.Error(), "maximum size limit") {
		t.Fatalf("expected max response size error even with max_inline_bytes=-1, got: %v", err)
	}

	// 3. 擬似 gzip bomb（圧縮後は数KB、展開後は 128KB）が Execute 経由で安全に遮断される
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(bytes.Repeat([]byte("Z"), 128*1024))
	_ = gzw.Close()
	compressed := gzBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(compressed)
	}))
	defer srv.Close()

	bombDir := t.TempDir()
	tomlInput := "[[request]]\nname = \"GzipBomb\"\nmethod = \"GET\"\nurl = \"" + srv.URL + "/bomb\"\n"
	_, execErr := Execute(tomlInput, Options{
		Index:                0,
		MaxInlineBodyBytes:   1024,
		MaxResponseBodyBytes: 32 * 1024,
		ResponseBodyDir:      bombDir,
	})
	if execErr == nil || !strings.Contains(execErr.Error(), "maximum size limit") {
		t.Fatalf("expected gzip bomb blocked by max response size limit, got: %v", execErr)
	}
	bombEntries, err := os.ReadDir(bombDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(bombEntries) != 0 {
		t.Fatalf("expected no partial files after gzip bomb abort, got %d", len(bombEntries))
	}
}

func TestReadResponseBodyStreamBinaryAndUTF8Boundary(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	// 1. バイナリ（PNG ヘッダ + 40KB データ）が 32KB チャンク経由で即オフロードされ一致する
	outDir := t.TempDir()
	binData := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0x00, 0xff, 0x42}, 15000)...)
	resBin, err := readResponseBodyStream(
		bytes.NewReader(binData),
		"image/png",
		"",
		"GET",
		"LargeBin",
		"https://example.com",
		262144,
		1024*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err != nil {
		t.Fatalf("stream binary failed: %v", err)
	}
	if !resBin.IsBinary || resBin.BodyFile == "" || len(resBin.InlineBytes) != 0 {
		t.Fatalf("expected binary offloaded, got isBin=%v file=%q inline=%d", resBin.IsBinary, resBin.BodyFile, len(resBin.InlineBytes))
	}
	savedBin, readErr := os.ReadFile(resBin.BodyFile)
	if readErr != nil || !bytes.Equal(savedBin, binData) {
		t.Fatalf("streamed binary mismatch: err=%v len=%d/%d", readErr, len(savedBin), len(binData))
	}

	// 2. 512 バイト境界を跨ぐマルチバイト UTF-8 テキストがバイナリ誤判定されない
	// 先頭 510 バイトを ASCII 'a'、その直後に 3 バイト文字 'あ' を置き 512 バイト目で文字が切れるようにする
	utf8Text := strings.Repeat("a", 510) + "あ" + strings.Repeat("b", 100)
	resText, err := readResponseBodyStream(
		strings.NewReader(utf8Text),
		"text/plain; charset=utf-8",
		"",
		"GET",
		"Utf8Boundary",
		"https://example.com",
		4096,
		1024*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err != nil {
		t.Fatalf("stream utf8 boundary failed: %v", err)
	}
	if resText.IsBinary || resText.BodyFile != "" || string(resText.InlineBytes) != utf8Text {
		t.Fatalf("expected inline UTF-8 text, got isBin=%v file=%q len=%d", resText.IsBinary, resText.BodyFile, len(resText.InlineBytes))
	}
}

func TestExecuteTestScriptResponseBodyLimit(t *testing.T) {
	smallOffloadPayload := `{"ok":true,"pad":"` + strings.Repeat("x", 1500) + `"}`
	hugeTextPayload := bytes.Repeat([]byte("T"), int(defaultMaxScriptResponseBodyBytes)+16)
	binPayload := []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/small-offload":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(smallOffloadPayload))
		case "/huge":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(hugeTextPayload)
		case "/bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(binPayload)
		}
	}))
	defer srv.Close()

	outDir := t.TempDir()

	// 1. max_inline_bytes 超過でオフロードされた 4MB 以下のテキストは test スクリプトから参照可能
	tomlSmall := `
[[request]]
method = "GET"
url = "` + srv.URL + `/small-offload"

[request.scripts]
test = '''
pm.test("offloaded json readable", function() {
  pm.expect(pm.response.json().ok).to.eql(true);
});
'''
`
	resSmall, err := Execute(tomlSmall, Options{
		Index:              0,
		MaxInlineBodyBytes: 256,
		ResponseBodyDir:    outDir,
	})
	if err != nil {
		t.Fatalf("Execute small offload failed: %v", err)
	}
	if resSmall.BodyFile == "" || len(resSmall.Tests) != 1 || !resSmall.Tests[0].Passed {
		t.Fatalf("expected offloaded text test pass, got file=%q tests=%+v", resSmall.BodyFile, resSmall.Tests)
	}

	// 2. 4MB 超テキストオフロード時は省略警告を出しつつ code / responseSize は維持
	tomlHuge := `
[[request]]
method = "GET"
url = "` + srv.URL + `/huge"

[request.scripts]
test = '''
pm.test("huge metadata ok", function() {
  pm.expect(pm.response.code).to.eql(200);
  pm.expect(pm.response.text()).to.eql("");
});
'''
`
	resHuge, err := Execute(tomlHuge, Options{
		Index:              0,
		MaxInlineBodyBytes: 256,
		ResponseBodyDir:    outDir,
	})
	if err != nil {
		t.Fatalf("Execute huge failed: %v", err)
	}
	if resHuge.SizeBytes != len(hugeTextPayload) || len(resHuge.Tests) != 1 || !resHuge.Tests[0].Passed {
		t.Fatalf("unexpected huge test result: size=%d tests=%+v", resHuge.SizeBytes, resHuge.Tests)
	}
	hasOmitWarn := false
	for _, w := range resHuge.Warnings {
		if strings.Contains(w, "pm.response.text()/json()") {
			hasOmitWarn = true
			break
		}
	}
	if !hasOmitWarn {
		t.Fatalf("expected warning about omitted script body loading, got: %v", resHuge.Warnings)
	}

	// 3. バイナリオフロード時も省略警告を出しつつ code は維持
	tomlBin := `
[[request]]
method = "GET"
url = "` + srv.URL + `/bin"

[request.scripts]
test = '''
pm.test("bin metadata ok", function() {
  pm.expect(pm.response.code).to.eql(200);
});
'''
`
	resBin, err := Execute(tomlBin, Options{
		Index:           0,
		ResponseBodyDir: outDir,
	})
	if err != nil {
		t.Fatalf("Execute bin failed: %v", err)
	}
	if len(resBin.Tests) != 1 || !resBin.Tests[0].Passed {
		t.Fatalf("expected bin test pass, got: %+v", resBin.Tests)
	}
	hasBinWarn := false
	for _, w := range resBin.Warnings {
		if strings.Contains(w, "pm.response.text()/json()") {
			hasBinWarn = true
			break
		}
	}
	if !hasBinWarn {
		t.Fatalf("expected warning for binary script body omission, got: %v", resBin.Warnings)
	}
}

func TestReadFileLimited(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readFileLimited(path, 100)
	if err != nil || len(got) != 100 {
		t.Fatalf("expected 100 bytes within limit, got len=%d err=%v", len(got), err)
	}
	if _, err := readFileLimited(path, 99); err == nil {
		t.Fatal("expected error when file exceeds maxBytes")
	}
}

type splitEOFReader struct {
	chunks [][]byte
	idx    int
}

func (s *splitEOFReader) Read(p []byte) (int, error) {
	if s.idx >= len(s.chunks) {
		return 0, io.EOF
	}
	n := copy(p, s.chunks[s.idx])
	s.chunks[s.idx] = s.chunks[s.idx][n:]
	if len(s.chunks[s.idx]) == 0 {
		s.idx++
	}
	return n, nil
}

type singleReadEOFReader struct {
	data []byte
	done bool
}

func (s *singleReadEOFReader) Read(p []byte) (int, error) {
	if s.done {
		return 0, io.EOF
	}
	n := copy(p, s.data)
	s.data = s.data[n:]
	if len(s.data) == 0 {
		s.done = true
		return n, io.EOF
	}
	return n, nil
}

func TestReadResponseBodyStreamEOFAndChunkBoundaries(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	outDir := t.TempDir()

	// 1. (n < 512, nil) の後に (0, io.EOF) を返すストリームで小サイズバイナリが確実にオフロードされる
	smallBin := []byte{0x00, 0x01, 0x02, 0xff, 0xfe}
	resSmallBin, err := readResponseBodyStream(
		&splitEOFReader{chunks: [][]byte{smallBin}},
		"application/octet-stream",
		"",
		"GET",
		"SmallBinEOF",
		"https://example.com",
		262144,
		1024*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err != nil {
		t.Fatalf("stream small bin split EOF failed: %v", err)
	}
	if !resSmallBin.IsBinary || resSmallBin.BodyFile == "" || len(resSmallBin.InlineBytes) != 0 {
		t.Fatalf("expected small bin offloaded on delayed EOF, got isBin=%v file=%q inline=%d", resSmallBin.IsBinary, resSmallBin.BodyFile, len(resSmallBin.InlineBytes))
	}

	// 2. (n < 512, nil) -> (0, io.EOF) で max_inline_bytes を超える小テキストも確実にオフロードされる
	smallText := bytes.Repeat([]byte("T"), 200)
	resSmallText, err := readResponseBodyStream(
		&splitEOFReader{chunks: [][]byte{smallText}},
		"text/plain",
		"",
		"GET",
		"SmallTextEOF",
		"https://example.com",
		100,
		1024*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err != nil {
		t.Fatalf("stream small text split EOF failed: %v", err)
	}
	if resSmallText.IsBinary || resSmallText.BodyFile == "" || len(resSmallText.InlineBytes) != 0 {
		t.Fatalf("expected small text exceeding inline limit offloaded on delayed EOF, got isBin=%v file=%q inline=%d", resSmallText.IsBinary, resSmallText.BodyFile, len(resSmallText.InlineBytes))
	}

	// 3. 513 バイト以上の UTF-8 テキストが 1 回の Read で (n, io.EOF) として返されても誤判定されない
	utf8Text := strings.Repeat("a", 510) + "あ" + strings.Repeat("b", 50)
	resSingleEOF, err := readResponseBodyStream(
		&singleReadEOFReader{data: []byte(utf8Text)},
		"text/plain; charset=utf-8",
		"",
		"GET",
		"SingleEOFUTF8",
		"https://example.com",
		4096,
		1024*1024,
		responseBodyWriteOptions{Dir: outDir},
		now,
	)
	if err != nil {
		t.Fatalf("stream single read EOF UTF8 failed: %v", err)
	}
	if resSingleEOF.IsBinary || resSingleEOF.BodyFile != "" || string(resSingleEOF.InlineBytes) != utf8Text {
		t.Fatalf("expected inline UTF-8 text on single-read EOF, got isBin=%v file=%q len=%d", resSingleEOF.IsBinary, resSingleEOF.BodyFile, len(resSingleEOF.InlineBytes))
	}

	// 4. dumpFailed 異常系（出力先に通常ファイルを指定した場合、警告が出て BodyFile/InlineBytes とも空になる）
	plainFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(plainFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resDumpFail, err := readResponseBodyStream(
		bytes.NewReader(bytes.Repeat([]byte("X"), 1024)),
		"text/plain",
		"",
		"GET",
		"DumpFail",
		"https://example.com",
		128,
		1024*1024,
		responseBodyWriteOptions{Dir: plainFile},
		now,
	)
	if err != nil {
		t.Fatalf("expected graceful warning on dump failure, got err: %v", err)
	}
	if resDumpFail.BodyFile != "" || len(resDumpFail.InlineBytes) != 0 || len(resDumpFail.Warnings) == 0 {
		t.Fatalf("expected empty BodyFile/InlineBytes and warning on dump failure, got file=%q inline=%d warnings=%v", resDumpFail.BodyFile, len(resDumpFail.InlineBytes), resDumpFail.Warnings)
	}
}
