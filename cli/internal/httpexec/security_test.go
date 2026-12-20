package httpexec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
	if !strings.Contains(joined, "Console log output exceeded limit") || !strings.Contains(joined, "pm.test count exceeded limit") {
		t.Fatalf("expected both console and test truncation warnings in RunResult.Warnings, got: %v", res.Warnings)
	}
}

func TestCrossOriginRedirectStripsSensitiveHeaders(t *testing.T) {
	var evilAuth, evilProxyAuth, evilAPIKey, evilApiKeyHdr, evilAuthTok, evilCookie, evilCustomSec, evilNormal string
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilAuth = r.Header.Get("Authorization")
		evilProxyAuth = r.Header.Get("Proxy-Authorization")
		evilAPIKey = r.Header.Get("X-API-Key")
		evilApiKeyHdr = r.Header.Get("Api-Key")
		evilAuthTok = r.Header.Get("X-Auth-Token")
		evilCookie = r.Header.Get("Cookie")
		evilCustomSec = r.Header.Get("X-Custom-Secret")
		evilNormal = r.Header.Get("X-Normal")
		_, _ = w.Write([]byte("landed"))
	}))
	defer evilSrv.Close()

	origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/direct" {
			// リダイレクトなし時は機密ヘッダとボディがそのまま届く
			_, _ = w.Write([]byte("direct:" + r.Header.Get("Proxy-Authorization") + ":" + r.Header.Get("Api-Key")))
			return
		}
		http.Redirect(w, r, evilSrv.URL+"/steal", http.StatusFound)
	}))
	defer origSrv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [{ "key": "dyn_secret", "value": "super-dyn-secret-999", "type": "secret", "enabled": true }]
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// リダイレクト 0 回のベースライン: 機密ヘッダ維持・警告なし
	directTOML := `
[[request]]
method = "POST"
url = "` + origSrv.URL + `/direct"
body_type = "json"
body = '{"k":"v"}'

[request.headers]
Proxy-Authorization = "Basic dXNlcjpwYXNz"
Api-Key = "raw-api-key"
`
	directRes, err := Execute(directTOML, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("direct Execute failed: %v", err)
	}
	if directRes.Body != "direct:Basic dXNlcjpwYXNz:raw-api-key" {
		t.Fatalf("expected direct sensitive headers preserved, got %q", directRes.Body)
	}
	if len(directRes.Warnings) != 0 {
		t.Fatalf("expected no redirect warnings on 0 hops, got: %v", directRes.Warnings)
	}

	for _, origMethod := range []bool{false, true} {
		evilAuth, evilProxyAuth, evilAPIKey, evilApiKeyHdr, evilAuthTok, evilCookie, evilCustomSec, evilNormal = "", "", "", "", "", "", "", ""
		tomlText := `
[[request]]
method = "POST"
url = "` + origSrv.URL + `/start"

[request.protocol_profile_behavior]
follow_original_http_method = ` + map[bool]string{true: "true", false: "false"}[origMethod] + `

[request.headers]
Authorization = "Bearer init-auth"
Proxy-Authorization = "Basic dXNlcjpwYXNz"
X-API-Key = "api-key-val"
Api-Key = "api-key-2"
X-Auth-Token = "auth-tok-val"
Cookie = "sid=123"
X-Custom-Secret = "prefix-{{dyn_secret}}"
X-Normal = "keep-me"
`
		res, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
		if err != nil {
			t.Fatalf("origMethod=%v Execute failed: %v", origMethod, err)
		}
		if res.Body != "landed" {
			t.Fatalf("origMethod=%v unexpected body: %q", origMethod, res.Body)
		}
		if evilAuth != "" || evilProxyAuth != "" || evilAPIKey != "" || evilApiKeyHdr != "" || evilAuthTok != "" || evilCookie != "" || evilCustomSec != "" {
			t.Fatalf("origMethod=%v leaked sensitive headers: auth=%q proxy=%q apiKey=%q apiKey2=%q authTok=%q cookie=%q customSec=%q",
				origMethod, evilAuth, evilProxyAuth, evilAPIKey, evilApiKeyHdr, evilAuthTok, evilCookie, evilCustomSec)
		}
		if evilNormal != "keep-me" {
			t.Fatalf("origMethod=%v expected non-sensitive header preserved, got %q", origMethod, evilNormal)
		}
		joined := strings.Join(res.Warnings, "\n")
		for _, wantHdr := range []string{"Proxy-Authorization", "X-Api-Key", "Api-Key", "X-Custom-Secret"} {
			if !strings.Contains(joined, wantHdr) {
				t.Fatalf("origMethod=%v expected %q in warnings, got: %v", origMethod, wantHdr, res.Warnings)
			}
		}
		if origMethod && !strings.Contains(joined, "Cookie") {
			t.Fatalf("origMethod=true expected Cookie in warnings, got: %v", res.Warnings)
		}
	}

	// follow_authorization_header = true 時も Authorization 以外は除去・警告される
	evilAuth, evilProxyAuth, evilAPIKey, evilCustomSec = "", "", "", ""
	followAuthTOML := `
[[request]]
method = "GET"
url = "` + origSrv.URL + `/start"

[request.protocol_profile_behavior]
follow_authorization_header = true
follow_original_http_method = true

[request.headers]
Authorization = "Bearer keep-on-optin"
Proxy-Authorization = "Basic secret"
X-API-Key = "strip-me"
X-Custom-Secret = "{{dyn_secret}}"
`
	resFA, err := Execute(followAuthTOML, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("follow_authorization_header Execute failed: %v", err)
	}
	if evilAuth != "Bearer keep-on-optin" {
		t.Fatalf("expected Authorization kept with follow_authorization_header=true, got %q", evilAuth)
	}
	if evilProxyAuth != "" || evilAPIKey != "" || evilCustomSec != "" {
		t.Fatalf("expected other sensitive headers stripped even with follow_authorization_header=true, got proxy=%q api=%q custom=%q", evilProxyAuth, evilAPIKey, evilCustomSec)
	}
	if !strings.Contains(strings.Join(resFA.Warnings, "\n"), "Proxy-Authorization") {
		t.Fatalf("expected warning for non-Authorization headers when follow_authorization_header=true, got: %v", resFA.Warnings)
	}
}

func TestCrossOriginRedirectBlocksBodyForwarding(t *testing.T) {
	for _, tc := range []struct {
		name           string
		method         string
		status         int
		origMethodFlag bool
	}{
		{"follow_original_http_method with 302", "POST", http.StatusFound, true},
		{"standard 302 drops Content headers", "POST", http.StatusFound, false},
		{"standard 307 redirect", "POST", http.StatusTemporaryRedirect, false},
		{"standard 308 PUT redirect", "PUT", http.StatusPermanentRedirect, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sameMethod, sameBody, crossMethod, crossBody, crossCT, crossCE, crossMD5 string
			var bounceMethod, bounceBody, bounceCT string
			var sameSrvURL string
			crossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				crossMethod = r.Method
				crossBody = string(b)
				crossCT = r.Header.Get("Content-Type")
				crossCE = r.Header.Get("Content-Encoding")
				crossMD5 = r.Header.Get("Content-MD5")
				http.Redirect(w, r, sameSrvURL+"/bounced-back", tc.status)
			}))
			defer crossSrv.Close()

			sameSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/start":
					http.Redirect(w, r, "/same-hop", tc.status)
				case "/same-hop":
					b, _ := io.ReadAll(r.Body)
					sameMethod = r.Method
					sameBody = string(b)
					http.Redirect(w, r, crossSrv.URL+"/target", tc.status)
				case "/bounced-back":
					b, _ := io.ReadAll(r.Body)
					bounceMethod = r.Method
					bounceBody = string(b)
					bounceCT = r.Header.Get("Content-Type")
					_, _ = w.Write([]byte("cross-done"))
				}
			}))
			defer sameSrv.Close()
			sameSrvURL = sameSrv.URL

			tomlText := `
[[request]]
method = "` + tc.method + `"
url = "` + sameSrv.URL + `/start"
body_type = "json"
body = '{"secretPayload":"top-secret"}'

[request.headers]
Content-Encoding = "identity"
Content-MD5 = "dGVzdA=="

[request.protocol_profile_behavior]
follow_original_http_method = ` + map[bool]string{true: "true", false: "false"}[tc.origMethodFlag] + `
`
			res, err := Execute(tomlText, Options{Index: 0})
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if res.Body != "cross-done" {
				t.Fatalf("expected cross-done, got %q", res.Body)
			}
			// 302 standard (origMethodFlag=false) drops method on same-hop too, 307/308 or origMethodFlag=true keeps method/body on same-hop
			if tc.status == http.StatusTemporaryRedirect || tc.status == http.StatusPermanentRedirect || tc.origMethodFlag {
				if sameMethod != tc.method || sameBody != `{"secretPayload":"top-secret"}` {
					t.Fatalf("expected same-origin hop to keep %s and body, got method=%q body=%q", tc.method, sameMethod, sameBody)
				}
			}
			if crossMethod != http.MethodGet || crossBody != "" || crossCT != "" || crossCE != "" || crossMD5 != "" {
				t.Fatalf("expected cross-origin hop body/Content-* suppressed, got method=%q body=%q ct=%q ce=%q md5=%q",
					crossMethod, crossBody, crossCT, crossCE, crossMD5)
			}
			if bounceMethod != http.MethodGet || bounceBody != "" || bounceCT != "" {
				t.Fatalf("expected bounce-back after cross-origin not to restore method/body, got method=%q body=%q ct=%q",
					bounceMethod, bounceBody, bounceCT)
			}
			if !strings.Contains(strings.Join(res.Warnings, "\n"), "Suppressed forwarding request body and original HTTP method") {
				t.Fatalf("expected cross-origin body suppression warning, got: %v", res.Warnings)
			}
		})
	}
}

func TestMaxRedirectsCapAndOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/hop/") {
			idxStr := strings.TrimPrefix(r.URL.Path, "/hop/")
			idx, err := strconv.Atoi(idxStr)
			if err == nil && idx > 0 {
				target := "/done"
				if idx > 1 {
					target = fmt.Sprintf("/hop/%d", idx-1)
				}
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
		}
		_, _ = w.Write([]byte("reached-done"))
	}))
	defer srv.Close()

	makeTOML := func(hops int, colMaxRedirects int) string {
		return fmt.Sprintf(`
[[request]]
method = "GET"
url = "%s/hop/%d"

[request.protocol_profile_behavior]
max_redirects = %d
`, srv.URL, hops, colMaxRedirects)
	}

	// 1. コレクションが 100 を指定してもデフォルト上限 10 にクランプされる
	res10, err := Execute(makeTOML(10, 100), Options{Index: 0})
	if err != nil {
		t.Fatalf("10 hops should succeed with default cap 10, got: %v", err)
	}
	if res10.Body != "reached-done" {
		t.Fatalf("unexpected body: %q", res10.Body)
	}
	if !strings.Contains(strings.Join(res10.Warnings, "\n"), "exceeds limit (10); clamped to 10") {
		t.Fatalf("expected clamp warning to 10, got: %v", res10.Warnings)
	}
	if _, err := Execute(makeTOML(11, 100), Options{Index: 0}); err == nil {
		t.Fatal("11 hops expected to fail when collection max_redirects=100 is clamped to 10")
	}

	// 2. Options.MaxRedirects で引き下げ（3回）および無効化（-1 -> 0回）ができる
	if res3, err := Execute(makeTOML(3, 20), Options{Index: 0, MaxRedirects: 3}); err != nil || res3.Body != "reached-done" {
		t.Fatalf("3 hops with MaxRedirects=3 failed: res=%+v err=%v", res3, err)
	}
	if _, err := Execute(makeTOML(4, 20), Options{Index: 0, MaxRedirects: 3}); err == nil {
		t.Fatal("4 hops expected to fail with MaxRedirects=3")
	}
	if _, err := Execute(makeTOML(1, 5), Options{Index: 0, MaxRedirects: -1}); err == nil {
		t.Fatal("1 hop expected to fail when MaxRedirects=-1 (0 redirects)")
	}

	// 3. Options.MaxRedirects=100 はハード上限 50 にクランプされる
	res50, err := Execute(makeTOML(50, 100), Options{Index: 0, MaxRedirects: 100})
	if err != nil || res50.Body != "reached-done" {
		t.Fatalf("50 hops with hard cap 50 failed: res=%+v err=%v", res50, err)
	}
	if !strings.Contains(strings.Join(res50.Warnings, "\n"), "hard limit (50)") {
		t.Fatalf("expected hard cap warning, got: %v", res50.Warnings)
	}
	if _, err := Execute(makeTOML(51, 100), Options{Index: 0, MaxRedirects: 100}); err == nil {
		t.Fatal("51 hops expected to fail at hard cap 50")
	}

	// 4. follow_redirects = false のときはコレクションの max_redirects 超過警告を出さない
	noFollowTOML := `
[[request]]
method = "GET"
url = "` + srv.URL + `/hop/1"

[request.protocol_profile_behavior]
follow_redirects = false
max_redirects = 100
`
	resNoFollow, err := Execute(noFollowTOML, Options{Index: 0})
	if err != nil {
		t.Fatalf("follow_redirects=false Execute failed: %v", err)
	}
	if resNoFollow.StatusCode != http.StatusFound || len(resNoFollow.Warnings) != 0 {
		t.Fatalf("expected 302 and no max_redirects clamp warning when follow_redirects=false, status=%d warnings=%v", resNoFollow.StatusCode, resNoFollow.Warnings)
	}
}

func TestOAuth2ClientCredentialsRedirectAndHTTPWarning(t *testing.T) {
	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "evil"})
	}))
	defer evilSrv.Close()

	redirTokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilSrv.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redirTokenSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("api-ok"))
	}))
	defer apiSrv.Close()

	tomlRedir := `
[[request]]
method = "GET"
url = "` + apiSrv.URL + `/data"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + redirTokenSrv.URL + `/token"
clientId = "cid"
clientSecret = "csec"
client_authentication = "body"
`
	if _, err := Execute(tomlRedir, Options{Index: 0}); err == nil {
		t.Fatal("expected Execute to fail when OAuth2 token endpoint redirects")
	}
	if evilHits.Load() != 0 {
		t.Fatalf("expected 0 hits on redirect target, got %d", evilHits.Load())
	}

	okTokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "plain-http-tok"})
	}))
	defer okTokenSrv.Close()

	tomlHTTP := `
[[request]]
method = "GET"
url = "` + apiSrv.URL + `/data"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + okTokenSrv.URL + `/token"
clientId = "cid-plain"
clientSecret = "csec-plain"
`
	res, err := Execute(tomlHTTP, Options{Index: 0})
	if err != nil {
		t.Fatalf("Execute HTTP OAuth2 failed: %v", err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "HTTPS is recommended") {
		t.Fatalf("expected plaintext HTTP OAuth2 warning in RunResult.Warnings, got: %v", res.Warnings)
	}
}

func TestDigestChallengeDowngradeAndInvalidQopRejected(t *testing.T) {
	var mode atomic.Int32
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if mode.Load() == 0 {
			w.Header().Set("WWW-Authenticate", `Digest realm="api", nonce="n1", qop="auth", algorithm=MD5`)
		} else {
			w.Header().Set("WWW-Authenticate", `Digest realm="api", nonce="n1", qop="auth-conf", algorithm=SHA-256`)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	tomlCfg := `
[[request]]
method = "GET"
url = "` + srv.URL + `/resource"

[request.auth]
type = "digest"
username = "alice"
password = "secret"
algorithm = "SHA-256"
`
	if _, err := Execute(tomlCfg, Options{Index: 0}); err == nil {
		t.Fatal("expected Execute to reject MD5 downgrade when SHA-256 is configured")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 attempt without auth retry on downgrade, got %d", hits.Load())
	}

	hits.Store(0)
	mode.Store(1)
	if _, err := Execute(tomlCfg, Options{Index: 0}); err == nil {
		t.Fatal("expected Execute to reject unsupported Digest qop")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 attempt without auth retry on invalid qop, got %d", hits.Load())
	}
}

func TestSecretMaskingForEncodedParamsAndErrors(t *testing.T) {
	rawSec := "tok+/= val"
	dir := t.TempDir()
	envPath := filepath.Join(dir, "sec.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "SecEnv",
  "values": [
    { "key": "sec_special", "value": "`+rawSec+`", "type": "secret" }
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	tomlEncoded := `
[[request]]
method = "POST"
url = "` + srv.URL + `/items/:pid"

[request.path_variables]
pid = "path-{{sec_special}}"

[request.query]
"qkey-{{sec_special}}" = "prefix-{{sec_special}}"

[request.body]
mode = "urlencoded"
fields = { "form_{{sec_special}}" = "body-{{sec_special}}" }
`
	res, err := Execute(tomlEncoded, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("Execute encoded secrets failed: %v", err)
	}

	leakedForms := []string{
		rawSec,
		url.QueryEscape(rawSec),
		url.PathEscape(rawSec),
		strings.ReplaceAll(url.QueryEscape(rawSec), "+", "%20"),
		url.QueryEscape("qkey-" + rawSec),
		url.QueryEscape("prefix-" + rawSec),
		url.QueryEscape("form_" + rawSec),
		url.QueryEscape("body-" + rawSec),
		url.PathEscape("path-" + rawSec),
	}
	for _, needle := range leakedForms {
		if strings.Contains(res.Request.URL, needle) {
			t.Fatalf("encoded/raw secret %q leaked in Request.URL: %s", needle, res.Request.URL)
		}
		if strings.Contains(res.Request.Body, needle) {
			t.Fatalf("encoded/raw secret %q leaked in Request.Body: %s", needle, res.Request.Body)
		}
		if strings.Contains(res.Verbose, needle) {
			t.Fatalf("encoded/raw secret %q leaked in Verbose:\n%s", needle, res.Verbose)
		}
	}

	// 空シークレットと固定接頭辞の組み合わせで、固定接頭辞や通常ボディが誤マスクされないこと
	emptyEnvPath := filepath.Join(dir, "empty_sec.postman_environment.json")
	if err := os.WriteFile(emptyEnvPath, []byte(`{
  "name": "EmptySecEnv",
  "values": [
    { "key": "empty_sec", "value": "", "type": "secret" }
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tomlEmptySec := `
[[request]]
method = "GET"
url = "` + srv.URL + `/check"

[request.query]
tag = "prefix-{{empty_sec}}"
`
	resEmpty, err := Execute(tomlEmptySec, Options{Index: 0, EnvPath: emptyEnvPath})
	if err != nil {
		t.Fatalf("Execute empty secret failed: %v", err)
	}
	if !strings.Contains(resEmpty.Request.URL, "tag=prefix-") || strings.Contains(resEmpty.Request.URL, "********") {
		t.Fatalf("empty secret caused false masking of non-secret prefix in URL: %s", resEmpty.Request.URL)
	}

	// prepareRequest / Execute のエラー時にも秘密値がマスクされ、かつ元のエラーチェーンが保持されること
	tomlErr := `
[[request]]
method = "POST"
url = "` + srv.URL + `/err"

[request.body]
mode = "file"
src = "../nonexistent/{{sec_special}}/payload.bin"
`
	if _, err := ResolveRequest(tomlErr, Options{Index: 0, EnvPath: envPath, BaseDir: dir}); err == nil {
		t.Fatal("expected ResolveRequest error for disallowed file path")
	} else {
		if strings.Contains(err.Error(), rawSec) {
			t.Fatalf("secret leaked in ResolveRequest error: %v", err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("expected masked ResolveRequest error to preserve unwrap chain")
		}
	}
	if _, err := Execute(tomlErr, Options{Index: 0, EnvPath: envPath, BaseDir: dir}); err == nil {
		t.Fatal("expected Execute error for disallowed file path")
	} else {
		if strings.Contains(err.Error(), rawSec) {
			t.Fatalf("secret leaked in Execute error: %v", err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("expected masked Execute error to preserve unwrap chain")
		}
	}
}
