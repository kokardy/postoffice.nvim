package httpexec

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

func TestExecuteJSONAndVerboseAndSecretMask(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer super-secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Server-Trace", "ok")
		_, _ = w.Write([]byte(`{"received":` + string(body) + `,"query":"` + r.URL.Query().Get("filter") + `"}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "test.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "base_url", "value": "`+srv.URL+`" },
    { "key": "api_token", "value": "super-secret-token", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection.auth]
type = "bearer"
token = "{{api_token}}"

[[request]]
name = "Post JSON"
method = "POST"
url = "{{base_url}}/users/:id?existing=1"
body_type = "json"
body = '{"name":"alice"}'

[request.path_variables]
id = "7"

[request.query]
filter = "active"
`

	res, err := Execute(tomlText, Options{
		Index:   0,
		EnvPath: envPath,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	if !strings.Contains(res.Body, "\n  \"received\":") {
		t.Fatalf("expected pretty-printed JSON body, got:\n%s", res.Body)
	}
	// secret が request サマリおよび verbose からマスクされていること
	if strings.Contains(res.Verbose, "super-secret-token") {
		t.Fatalf("secret leaked in verbose:\n%s", res.Verbose)
	}
	if !strings.Contains(res.Verbose, "Bearer ********") {
		t.Fatalf("expected masked bearer in verbose:\n%s", res.Verbose)
	}
	if !strings.Contains(res.Verbose, "* Connected to") || !strings.Contains(res.Verbose, "> POST /users/7") || !strings.Contains(res.Verbose, "< HTTP/1.1 200 OK") {
		t.Fatalf("expected curl -v style trace prefixes, got:\n%s", res.Verbose)
	}
	for _, h := range res.Request.Headers {
		if h.Key == "Authorization" && h.Value != "Bearer ********" {
			t.Fatalf("expected masked Authorization in request summary, got %q", h.Value)
		}
	}
}

func TestExecuteFormDataAndFileAndNoauth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("unexpected auth header"))
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f, _, err := r.FormFile("upload")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer f.Close()
		b, _ := io.ReadAll(f)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"title":   r.FormValue("title"),
			"content": string(b),
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	sampleFile := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(sampleFile, []byte("file-body-123"), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection.auth]
type = "bearer"
token = "should-not-send"

[[request]]
method = "POST"
url = "` + srv.URL + `/upload"

[request.auth]
type = "noauth"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "title"
value = "my-doc"

[[request.body.fields]]
key = "upload"
file = "hello.txt"
content_type = "text/plain"
`

	res, err := Execute(tomlText, Options{
		Index:   0,
		BaseDir: dir,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, res.Body)
	}
	if !strings.Contains(res.Body, "file-body-123") || !strings.Contains(res.Body, "my-doc") {
		t.Fatalf("unexpected multipart response: %s", res.Body)
	}
}

func TestExecuteTLSAndRedirect(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/end", http.StatusMovedPermanently)
			return
		}
		_, _ = w.Write([]byte("done"))
	}))
	defer srv.Close()

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/start"
`
	res, err := Execute(tomlText, Options{
		Index:    0,
		Insecure: true,
	})
	if err != nil {
		t.Fatalf("Execute TLS failed: %v", err)
	}
	if res.StatusCode != 200 || res.Body != "done" {
		t.Fatalf("unexpected TLS redirect result: %d %q", res.StatusCode, res.Body)
	}
	if !strings.Contains(res.Verbose, "* SSL connection using") || !strings.Contains(res.Verbose, "* Issue another request to this URL") {
		t.Fatalf("expected TLS and redirect trace in verbose:\n%s", res.Verbose)
	}
}

func TestExecuteScriptsOrderMutationPersistenceAndSecretMasking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/mutated" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Trace", r.Header.Get("X-Order"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"order":   r.Header.Get("X-Order"),
			"dyn":     r.Header.Get("X-Dyn"),
			"body":    string(body),
			"nextVal": "persisted-from-test",
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "dev.postman_environment.json")
	globalsPath := filepath.Join(dir, "team.postman_globals.json")
	sourcePath := filepath.Join(dir, "api.postman_collection.json")
	stateDir := filepath.Join(dir, "state")

	if err := os.WriteFile(envPath, []byte(`{
  "name": "Dev",
  "values": [
    { "key": "base_url", "value": "`+srv.URL+`" },
    { "key": "api_secret", "value": "top-secret-value-99", "type": "secret" },
    { "key": "run_count", "value": "0" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalsPath, []byte(`{
  "name": "Globals",
  "values": [
    { "key": "g_step", "value": "init" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection]
name = "Scripted Collection"

[collection.variables]
col_counter = "0"

[collection.scripts]
prerequest = '''
pm.variables.set("order", "C");
pm.collectionVariables.set("col_counter", String(Number(pm.collectionVariables.get("col_counter")) + 1));
'''
test = '''
pm.variables.set("test_order", "C");
'''

[[folder]]
path = "Auth"

[folder.scripts]
prerequest = '''
pm.variables.set("order", pm.variables.get("order") + ">F");
'''
test = '''
pm.variables.set("test_order", pm.variables.get("test_order") + ">F");
'''

[[request]]
name = "Mutate and Persist"
folder = "Auth"
method = "GET"
url = "{{base_url}}/initial"

[request.scripts]
prerequest = '''
var ord = pm.variables.get("order") + ">R";
pm.request.method = "POST";
pm.request.url = "{{base_url}}/mutated";
pm.request.headers.upsert({ key: "X-Order", value: ord });
pm.request.headers.upsert({ key: "X-Dyn", value: "{{dyn_var}}" });
pm.request.body.raw = "hello-script-body";
pm.environment.set("dyn_var", "from-pre");
console.log("pre secret:", pm.environment.get("api_secret"));
'''
test = '''
var testOrder = pm.variables.get("test_order") + ">R";
pm.test("status and order", function() {
  pm.response.to.be.ok;
  pm.response.to.have.status(200);
  pm.response.to.have.jsonBody("order", "C>F>R");
  pm.response.to.have.jsonBody("dyn", "from-pre");
  pm.response.to.have.jsonBody("body", "hello-script-body");
  pm.expect(testOrder).to.equal("C>F>R");
});
pm.environment.set("run_count", pm.response.json().nextVal);
pm.globals.set("g_step", "after-run-1");
pm.collectionVariables.set("col_persisted", "yes");
console.log("test secret:", pm.environment.get("api_secret"));
'''

[[request]]
name = "Verify Persisted"
method = "POST"
url = "{{base_url}}/mutated"

[request.scripts]
test = '''
pm.test("persisted values available on second run", function() {
  pm.expect(pm.environment.get("run_count")).to.equal("persisted-from-test");
  pm.expect(pm.globals.get("g_step")).to.equal("after-run-1");
  pm.expect(pm.collectionVariables.get("col_persisted")).to.equal("yes");
  pm.expect(pm.collectionVariables.get("col_counter")).to.equal("2");
});
'''
`

	opts0 := Options{
		Index:       0,
		EnvPath:     envPath,
		GlobalsPath: globalsPath,
		SourcePath:  sourcePath,
		StateDir:    stateDir,
	}
	res1, err := Execute(tomlText, opts0)
	if err != nil {
		t.Fatalf("Execute #1 failed: %v", err)
	}
	if res1.StatusCode != 200 {
		t.Fatalf("expected 200, got %d: %s", res1.StatusCode, res1.Body)
	}
	if len(res1.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res1.ScriptErrors)
	}
	if len(res1.Tests) != 1 || !res1.Tests[0].Passed {
		t.Fatalf("expected 1 passing test, got %+v", res1.Tests)
	}
	if len(res1.ConsoleLogs) != 2 {
		t.Fatalf("expected 2 console logs, got %+v", res1.ConsoleLogs)
	}
	for _, l := range res1.ConsoleLogs {
		if strings.Contains(l.Message, "top-secret-value-99") {
			t.Fatalf("secret leaked in console logs: %+v", l)
		}
		if !strings.Contains(l.Message, "********") {
			t.Fatalf("expected masked secret in console logs: %+v", l)
		}
	}

	// 2回目の実行で env/globals/collection state が永続化され読み込まれること
	opts1 := opts0
	opts1.Index = 1
	res2, err := Execute(tomlText, opts1)
	if err != nil {
		t.Fatalf("Execute #2 failed: %v", err)
	}
	if len(res2.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors on #2: %v", res2.ScriptErrors)
	}
	if len(res2.Tests) != 1 || !res2.Tests[0].Passed {
		t.Fatalf("expected persisted values test to pass, got %+v", res2.Tests)
	}
}

func TestExecuteMasksTestNamesAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`ok`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "api_secret", "value": "env-secret-111", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `"

[request.scripts]
prerequest = '''
var sec = pm.environment.get("api_secret");
pm.environment.set("api_secret", "pre-rotated-secret-222");
pm.test("pre name " + sec, function() {
  pm.expect("got " + sec).to.equal("want " + sec);
});
'''
test = '''
var sec2 = pm.environment.get("api_secret");
pm.test("test name " + sec2, function() {
  pm.expect("actual " + sec2).to.equal("expected " + sec2);
});
'''
`

	res, err := Execute(tomlText, Options{
		Index:   0,
		EnvPath: envPath,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(res.Tests) != 2 {
		t.Fatalf("expected 2 tests, got %+v", res.Tests)
	}
	for i, tr := range res.Tests {
		if strings.Contains(tr.Name, "env-secret-111") || strings.Contains(tr.Name, "pre-rotated-secret-222") {
			t.Fatalf("test[%d].Name leaked secret: %q", i, tr.Name)
		}
		if strings.Contains(tr.Error, "env-secret-111") || strings.Contains(tr.Error, "pre-rotated-secret-222") {
			t.Fatalf("test[%d].Error leaked secret: %q", i, tr.Error)
		}
		if !strings.Contains(tr.Name, "********") || !strings.Contains(tr.Error, "********") {
			t.Fatalf("expected masked secret in test[%d], got %+v", i, tr)
		}
	}
}

func TestExecutePersistsDirtyScopesOnRequestFailure(t *testing.T) {
	// 閉じたサーバーへ送信して client.Do エラーを発生させる
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := srv.URL
	srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "dev.postman_environment.json")
	globalsPath := filepath.Join(dir, "team.postman_globals.json")
	sourcePath := filepath.Join(dir, "col.toml")
	stateDir := filepath.Join(dir, "state")

	if err := os.WriteFile(envPath, []byte(`{"name":"Dev","values":[{"key":"e","value":"0"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalsPath, []byte(`{"name":"Globals","values":[{"key":"g","value":"0"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection]
name = "FailPersist"

[[request]]
method = "GET"
url = "` + deadURL + `/fail"

[request.scripts]
prerequest = '''
pm.environment.set("e", "persisted-on-fail");
pm.globals.set("g", "g-persisted-on-fail");
pm.collectionVariables.set("c", "c-persisted-on-fail");
'''
`

	_, err := Execute(tomlText, Options{
		Index:       0,
		EnvPath:     envPath,
		GlobalsPath: globalsPath,
		SourcePath:  sourcePath,
		StateDir:    stateDir,
	})
	if err == nil {
		t.Fatal("expected HTTP execution error, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP リクエストの実行に失敗しました") {
		t.Fatalf("expected original HTTP error preserved, got %v", err)
	}

	loadedEnv, loadErr := postman.LoadEnvironment(envPath)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if loadedEnv.EffectiveVars()["e"].Value != "persisted-on-fail" {
		t.Fatalf("env mutation not persisted on failure: %+v", loadedEnv.EffectiveVars())
	}

	loadedGlobals, loadErr := postman.LoadGlobals(globalsPath)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if loadedGlobals.EffectiveVars()["g"].Value != "g-persisted-on-fail" {
		t.Fatalf("globals mutation not persisted on failure: %+v", loadedGlobals.EffectiveVars())
	}

	stateKey := postman.CollectionStateKey(sourcePath, dir, "FailPersist")
	colState, loadErr := postman.LoadCollectionState(stateDir, stateKey)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if colState["c"].Value != "c-persisted-on-fail" {
		t.Fatalf("collection mutation not persisted on failure: %+v", colState)
	}
}

func TestExecuteVerboseIncludesFormattedBodyAndMasksSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","echo":"resp-secret-xyz","note":"* bullet\n> quote\n< tag"}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "test.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "resp_secret", "value": "resp-secret-xyz", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
name = "Verbose Body"
method = "GET"
url = "` + srv.URL + `/items?s={{resp_secret}}"
`
	res, err := Execute(tomlText, Options{
		Index:   0,
		EnvPath: envPath,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if res.BodyFile != "" {
		t.Fatalf("expected inline body without BodyFile, got %q", res.BodyFile)
	}
	if strings.Contains(res.Verbose, "resp-secret-xyz") {
		t.Fatalf("secret leaked in verbose:\n%s", res.Verbose)
	}
	if res.VerboseBodyRange == nil {
		t.Fatalf("expected VerboseBodyRange to be set, verbose:\n%s", res.Verbose)
	}

	lines := strings.Split(res.Verbose, "\n")
	if res.VerboseBodyRange.StartLine < 1 || res.VerboseBodyRange.EndLine > len(lines) || res.VerboseBodyRange.StartLine > res.VerboseBodyRange.EndLine {
		t.Fatalf("invalid VerboseBodyRange %+v for %d lines", res.VerboseBodyRange, len(lines))
	}

	// 空行 `<` の直後に開始し、直後に `* Timings:` が来ること
	if lines[res.VerboseBodyRange.StartLine-2] != "<" {
		t.Fatalf("expected `<` line right before body range, got %q", lines[res.VerboseBodyRange.StartLine-2])
	}
	if !strings.HasPrefix(lines[res.VerboseBodyRange.EndLine], "* Timings:") {
		t.Fatalf("expected `* Timings:` right after body range, got %q", lines[res.VerboseBodyRange.EndLine])
	}

	bodySlice := lines[res.VerboseBodyRange.StartLine-1 : res.VerboseBodyRange.EndLine]
	bodyText := strings.Join(bodySlice, "\n")
	if !strings.Contains(bodyText, `"echo": "********"`) {
		t.Fatalf("expected masked secret inside verbose body:\n%s", bodyText)
	}
	for _, l := range bodySlice {
		if strings.HasPrefix(l, "< ") {
			t.Fatalf("verbose body lines must not have `< ` prefix: %q", l)
		}
	}
}

func TestExecuteOffloadsLargeTextAndBinaryResponses(t *testing.T) {
	rawLargeJSON := `{"items":["` + strings.Repeat("a", 300) + `"],"tail":true}`
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(rawLargeJSON))
		case "/image":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/attachment":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="report.PDF"`)
			_, _ = w.Write(pngBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	outDir := filepath.Join(t.TempDir(), "nested", "responses")
	tomlText := `
[[request]]
name = "List Users"
method = "GET"
url = "` + srv.URL + `/large"

[[request]]
name = "Get Avatar"
method = "GET"
url = "` + srv.URL + `/image"

[[request]]
name = "Download Report"
method = "GET"
url = "` + srv.URL + `/attachment"
`

	// 1. テキスト上限超過時は生バイト列をファイル書き出しし、Body は空・VerboseBodyRange は nil
	resLarge, err := Execute(tomlText, Options{
		Index:              0,
		MaxInlineBodyBytes: 128,
		ResponseBodyDir:    outDir,
	})
	if err != nil {
		t.Fatalf("Execute /large failed: %v", err)
	}
	if resLarge.Body != "" {
		t.Fatalf("expected empty inline Body when offloaded, got %q", resLarge.Body)
	}
	if resLarge.BodyFile == "" {
		t.Fatal("expected BodyFile to be set")
	}
	if resLarge.VerboseBodyRange != nil {
		t.Fatalf("expected nil VerboseBodyRange when offloaded, got %+v", resLarge.VerboseBodyRange)
	}
	if !strings.Contains(resLarge.Verbose, "* Saved to: "+resLarge.BodyFile) {
		t.Fatalf("expected saved path notice in verbose:\n%s", resLarge.Verbose)
	}
	baseLarge := filepath.Base(resLarge.BodyFile)
	if !regexp.MustCompile(`^\d{8}-\d{6}_GET_List-Users\.json$`).MatchString(baseLarge) {
		t.Fatalf("unexpected large filename: %q", baseLarge)
	}
	gotLarge, err := os.ReadFile(resLarge.BodyFile)
	if err != nil {
		t.Fatalf("failed reading BodyFile: %v", err)
	}
	if string(gotLarge) != rawLargeJSON {
		t.Fatalf("expected raw bytes preserved in BodyFile, got %q", string(gotLarge))
	}

	// 2. MaxInlineBodyBytes: -1 でサイズ上限を無効化
	resUnlimited, err := Execute(tomlText, Options{
		Index:              0,
		MaxInlineBodyBytes: -1,
		ResponseBodyDir:    outDir,
	})
	if err != nil {
		t.Fatalf("Execute unlimited failed: %v", err)
	}
	if resUnlimited.BodyFile != "" || resUnlimited.Body == "" || resUnlimited.VerboseBodyRange == nil {
		t.Fatalf("expected inline body when limit disabled, got bodyFile=%q range=%+v", resUnlimited.BodyFile, resUnlimited.VerboseBodyRange)
	}

	// 3. バイナリレスポンスは小サイズでも書き出し（image/png -> .png）
	resBin, err := Execute(tomlText, Options{
		Index:              1,
		MaxInlineBodyBytes: 4096,
		ResponseBodyDir:    outDir,
	})
	if err != nil {
		t.Fatalf("Execute /image failed: %v", err)
	}
	if !resBin.IsBinary || resBin.Body != "" || resBin.BodyFile == "" {
		t.Fatalf("unexpected binary result: isBin=%v body=%q file=%q", resBin.IsBinary, resBin.Body, resBin.BodyFile)
	}
	if !strings.HasSuffix(resBin.BodyFile, ".png") {
		t.Fatalf("expected .png extension, got %q", resBin.BodyFile)
	}
	if !strings.Contains(resBin.Verbose, "* Binary response") || !strings.Contains(resBin.Verbose, "* Saved to: "+resBin.BodyFile) {
		t.Fatalf("expected binary saved notice in verbose:\n%s", resBin.Verbose)
	}
	gotBin, err := os.ReadFile(resBin.BodyFile)
	if err != nil || !bytes.Equal(gotBin, pngBytes) {
		t.Fatalf("binary file content mismatch: err=%v len=%d", err, len(gotBin))
	}

	// 4. Content-Disposition の filename 拡張子を優先採用 (.pdf)
	resDisp, err := Execute(tomlText, Options{
		Index:           2,
		ResponseBodyDir: outDir,
	})
	if err != nil {
		t.Fatalf("Execute /attachment failed: %v", err)
	}
	if !strings.HasSuffix(resDisp.BodyFile, ".pdf") {
		t.Fatalf("expected .pdf extension from Content-Disposition, got %q", resDisp.BodyFile)
	}
}

func TestWriteResponseBodyFileNamingAndCollision(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 6, 19, 5, 12, 0, time.UTC)

	p1, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: dir}, "post", "", "https://api.example.com/v1/orders/", "application/vnd.api+json", "", false, []byte("{}"), now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: dir}, "post", "", "https://api.example.com/v1/orders/", "application/vnd.api+json", "", false, []byte("{}"), now)
	if err != nil {
		t.Fatal(err)
	}
	p3, err := writeResponseBodyFile(responseBodyWriteOptions{Dir: dir}, "post", "", "https://api.example.com/v1/orders/", "application/vnd.api+json", "", false, []byte("{}"), now)
	if err != nil {
		t.Fatal(err)
	}

	if filepath.Base(p1) != "20261206-190512_POST_v1-orders.json" {
		t.Fatalf("unexpected p1 base: %q", filepath.Base(p1))
	}
	if filepath.Base(p2) != "20261206-190512_POST_v1-orders-1.json" {
		t.Fatalf("unexpected p2 base: %q", filepath.Base(p2))
	}
	if filepath.Base(p3) != "20261206-190512_POST_v1-orders-2.json" {
		t.Fatalf("unexpected p3 base: %q", filepath.Base(p3))
	}
}

func TestExecuteVerboseMasksResponseHeaders(t *testing.T) {
	const secretVal = "super-secret-query-key-9988"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next?"+r.URL.RawQuery, http.StatusFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "api_secret", "value": "`+secretVal+`", "type": "secret", "enabled": true }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "GET"
url = "` + srv.URL + `/start"

[request.auth]
type = "apikey"
key = "api_key"
value = "{{api_secret}}"
in = "query"

[request.protocol_profile_behavior]
follow_redirects = false
`
	res, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.StatusCode != http.StatusFound {
		t.Fatalf("expected 302, got %d", res.StatusCode)
	}
	if strings.Contains(res.Verbose, secretVal) {
		t.Fatalf("response header secret leaked in Verbose:\n%s", res.Verbose)
	}
	if !strings.Contains(res.Verbose, "< Location: /next?api_key=********") {
		t.Fatalf("expected masked Location header in Verbose:\n%s", res.Verbose)
	}
}

func TestExecuteErrorMasksQuerySecret(t *testing.T) {
	const secretVal = "super-secret-redirect-key-7766"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next?"+r.URL.RawQuery, http.StatusFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Test",
  "values": [
    { "key": "api_secret", "value": "`+secretVal+`", "type": "secret", "enabled": true }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "POST"
url = "` + srv.URL + `/start"

[request.auth]
type = "apikey"
key = "api_key"
value = "{{api_secret}}"
in = "query"

[request.protocol_profile_behavior]
follow_redirects = true
max_redirects = 0
`
	_, err := Execute(tomlText, Options{Index: 0, EnvPath: envPath})
	if err == nil {
		t.Fatal("expected max_redirects error, got nil")
	}
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("query secret leaked in error message: %v", err)
	}
	if !strings.Contains(err.Error(), "********") {
		t.Fatalf("expected masked secret in error message: %v", err)
	}
}
