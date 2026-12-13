package httpexec

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExternalFileAccessRestriction(t *testing.T) {
	var receivedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		receivedBody = string(b[:n])
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	parentDir := t.TempDir()
	baseDir := filepath.Join(parentDir, "project")
	subDir := filepath.Join(baseDir, "fixtures")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(subDir, "payload.txt")
	if err := os.WriteFile(insideFile, []byte("inside-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(parentDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. baseDir 配下の相対パスはデフォルト (AllowExternalFiles: false) でも許可される
	receivedBody = ""
	tomlInside := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "fixtures/payload.txt"
`
	if _, err := Execute(tomlInside, Options{Index: 0, BaseDir: baseDir}); err != nil {
		t.Fatalf("expected inside relative file allowed by default, got err: %v", err)
	}
	if receivedBody != "inside-payload" {
		t.Fatalf("unexpected uploaded body: %q", receivedBody)
	}

	// 2. 絶対パス・../ 脱出はデフォルトで拒否され、AllowExternalFiles: true で許可される
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"absolute path", outsideFile},
		{"parent traversal", "../secret.txt"},
	} {
		tomlOut := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = ` + "\"" + filepath.ToSlash(tc.src) + "\"" + `
`
		if _, err := Execute(tomlOut, Options{Index: 0, BaseDir: baseDir}); err == nil {
			t.Fatalf("%s: expected error when AllowExternalFiles=false", tc.name)
		} else if !strings.Contains(err.Error(), "allow_external_files") {
			t.Fatalf("%s: expected allow_external_files hint, got: %v", tc.name, err)
		}

		receivedBody = ""
		if _, err := Execute(tomlOut, Options{Index: 0, BaseDir: baseDir, AllowExternalFiles: true}); err != nil {
			t.Fatalf("%s: expected success with AllowExternalFiles=true, got: %v", tc.name, err)
		}
		if receivedBody != "outside-secret" {
			t.Fatalf("%s: unexpected uploaded body: %q", tc.name, receivedBody)
		}
	}

	// 3. baseDir 内から外部を指すシンボリックリンクもデフォルトで拒否される
	if runtime.GOOS != "windows" {
		symFile := filepath.Join(baseDir, "escape-link.txt")
		if err := os.Symlink(outsideFile, symFile); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		tomlSym := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "escape-link.txt"
`
		if _, err := Execute(tomlSym, Options{Index: 0, BaseDir: baseDir}); err == nil {
			t.Fatal("expected symlink escape rejected when AllowExternalFiles=false")
		}
	}

	// 4. formdata ファイルでも同様に baseDir 外はデフォルト拒否
	tomlFormOut := `
[[request]]
method = "POST"
url = "` + srv.URL + `/form"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "doc"
file = "../secret.txt"
`
	if _, err := Execute(tomlFormOut, Options{Index: 0, BaseDir: baseDir}); err == nil {
		t.Fatal("expected formdata external file rejected when AllowExternalFiles=false")
	} else if !strings.Contains(err.Error(), "allow_external_files") {
		t.Fatalf("expected allow_external_files hint for formdata, got: %v", err)
	}
	if _, err := Execute(tomlFormOut, Options{Index: 0, BaseDir: baseDir, AllowExternalFiles: true}); err != nil {
		t.Fatalf("expected formdata external file allowed with AllowExternalFiles=true, got: %v", err)
	}

	// 5. テンプレート変数展開経由での外部パスも拒否される
	tomlVarOut := `
[collection.variables]
secret_path = "../secret.txt"

[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "{{secret_path}}"
`
	if _, err := Execute(tomlVarOut, Options{Index: 0, BaseDir: baseDir}); err == nil {
		t.Fatal("expected variable-expanded external file rejected when AllowExternalFiles=false")
	}

	// 6. ディレクトリ自体の指定も拒否される
	tomlDir := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "."
`
	if _, err := Execute(tomlDir, Options{Index: 0, BaseDir: baseDir}); err == nil {
		t.Fatal("expected directory itself rejected when AllowExternalFiles=false")
	}

	// 7. dangling symlink（外部の未存在パス）と循環 symlink も Execute / ResolveRequest で拒否される
	if runtime.GOOS != "windows" {
		danglingSym := filepath.Join(baseDir, "dangling-escape.txt")
		if err := os.Symlink(filepath.Join(parentDir, "nonexistent-secret.txt"), danglingSym); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		tomlDangling := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "dangling-escape.txt"
`
		if _, err := Execute(tomlDangling, Options{Index: 0, BaseDir: baseDir}); err == nil {
			t.Fatal("expected dangling symlink escape rejected in Execute")
		}
		if _, err := ResolveRequest(tomlDangling, Options{Index: 0, BaseDir: baseDir, SkipBodyMaterialization: true}); err == nil {
			t.Fatal("expected dangling symlink escape rejected in ResolveRequest")
		}

		loopA := filepath.Join(baseDir, "loop-a.txt")
		loopB := filepath.Join(baseDir, "loop-b.txt")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		tomlLoop := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "loop-a.txt"
`
		if _, err := Execute(tomlLoop, Options{Index: 0, BaseDir: baseDir}); err == nil {
			t.Fatal("expected circular symlink rejected in Execute")
		}
		if _, err := ResolveRequest(tomlLoop, Options{Index: 0, BaseDir: baseDir, SkipBodyMaterialization: true}); err == nil {
			t.Fatal("expected circular symlink rejected in ResolveRequest")
		}
	}

	// 8. 相対 BaseDir + AllowExternalFiles=true でもパス二重結合しない
	t.Chdir(parentDir)
	receivedBody = ""
	tomlRelBase := `
[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.body]
mode = "file"
src = "fixtures/payload.txt"
`
	if _, err := Execute(tomlRelBase, Options{Index: 0, BaseDir: "project", AllowExternalFiles: true}); err != nil {
		t.Fatalf("expected relative BaseDir with AllowExternalFiles=true to succeed without double join, got: %v", err)
	}
	if receivedBody != "inside-payload" {
		t.Fatalf("unexpected uploaded body with relative BaseDir: %q", receivedBody)
	}
}

func TestDisableScriptsSkipsPreRequestAndTest(t *testing.T) {
	var gotHeader, gotColHeader, gotFolderHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Mutated")
		gotColHeader = r.Header.Get("X-Collection-Mutated")
		gotFolderHeader = r.Header.Get("X-Folder-Mutated")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [{ "key": "token", "value": "init-val" }]
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection.scripts]
prerequest = '''
pm.request.headers.add({ key: "X-Collection-Mutated", value: "from-col" });
'''
test = '''
pm.test("col test must not run", function() {});
'''

[[folder]]
path = "Nested"

[folder.scripts]
prerequest = '''
pm.request.headers.add({ key: "X-Folder-Mutated", value: "from-folder" });
'''
test = '''
pm.test("folder test must not run", function() {});
'''

[[request]]
folder = "Nested"
method = "GET"
url = "` + srv.URL + `/check"

[request.scripts]
prerequest = '''
pm.request.headers.add({ key: "X-Mutated", value: "from-pre" });
pm.environment.set("token", "mutated-val");
'''
test = '''
pm.test("must not run", function() {
  pm.expect(true).to.eql(true);
});
'''
`
	res, err := Execute(tomlText, Options{
		Index:          0,
		EnvPath:        envPath,
		DisableScripts: true,
	})
	if err != nil {
		t.Fatalf("Execute with DisableScripts failed: %v", err)
	}
	if gotHeader != "" || gotColHeader != "" || gotFolderHeader != "" {
		t.Fatalf("expected prerequest not to mutate headers, got req=%q col=%q folder=%q", gotHeader, gotColHeader, gotFolderHeader)
	}
	if len(res.Tests) != 0 {
		t.Fatalf("expected no tests executed when DisableScripts=true, got %+v", res.Tests)
	}
	if len(res.Warnings) < 2 {
		t.Fatalf("expected skip warnings for both prerequest and test, got %v", res.Warnings)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "prerequest") || !strings.Contains(joined, "test") {
		t.Fatalf("expected prerequest and test skip warnings, got %v", res.Warnings)
	}
	// 環境ファイルに local override が作成されていないこと
	if _, err := os.Stat(filepath.Join(dir, "env.postman_environment.local.json")); !os.IsNotExist(err) {
		t.Fatal("expected no local env mutation when scripts are disabled")
	}
}

func TestDisableNetworkAuthSkipsOAuth2Fetch(t *testing.T) {
	var tokenHits atomic.Int32
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fetched-tok",
				"token_type":   "Bearer",
			})
			return
		}
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	tomlDynamic := `
[[request]]
method = "GET"
url = "` + srv.URL + `/api"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + srv.URL + `/token"
clientId = "cid"
clientSecret = "csec"
`
	if _, err := Execute(tomlDynamic, Options{Index: 0, DisableNetworkAuth: true}); err != nil {
		t.Fatalf("Execute with DisableNetworkAuth failed: %v", err)
	}
	if tokenHits.Load() != 0 || gotAuth != "" {
		t.Fatalf("expected no token HTTP calls when DisableNetworkAuth=true, hits=%d auth=%q", tokenHits.Load(), gotAuth)
	}

	// 静的 accessToken は DisableNetworkAuth=true でもそのまま適用される
	tomlStatic := `
[[request]]
method = "GET"
url = "` + srv.URL + `/api"

[request.auth]
type = "oauth2"
accessToken = "static-tok"
`
	if _, err := Execute(tomlStatic, Options{Index: 0, DisableNetworkAuth: true}); err != nil {
		t.Fatalf("Execute static oauth2 failed: %v", err)
	}
	if gotAuth != "Bearer static-tok" {
		t.Fatalf("expected static accessToken applied, got %q", gotAuth)
	}
}

func TestScriptTruncationWarningsPropagated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/ok"

[request.scripts]
prerequest = '''
for (var i = 0; i < 250; i++) {
  console.log("pre", i);
}
'''
test = '''
for (var i = 0; i < 550; i++) {
  pm.test("t" + i, function() {});
}
'''
`
	res, err := Execute(tomlText, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(res.ConsoleLogs) != 200 {
		t.Fatalf("expected 200 console logs, got %d", len(res.ConsoleLogs))
	}
	if len(res.Tests) != 500 {
		t.Fatalf("expected 500 tests, got %d", len(res.Tests))
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "console ログが上限") || !strings.Contains(joined, "pm.test の件数が上限") {
		t.Fatalf("expected both console and test truncation warnings in RunResult.Warnings, got: %v", res.Warnings)
	}
}
