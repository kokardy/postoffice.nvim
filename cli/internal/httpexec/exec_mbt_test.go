package httpexec_test

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"pgregory.net/rapid"
)

const (
	mbtBearerSecret = "sec-bearer-token-alpha-9012"
	mbtBasicPass    = "sec-basic-pass-beta-3456"
	mbtAPIKeySecret = "sec-apikey-val-gamma-7890"
	mbtDigestPass   = "sec-digest-pass-delta-2468"
	mbtHeaderSecret = "sec-header-val-epsilon-1357"

	mbtDigestRealm  = "mbt@example.com"
	mbtDigestNonce  = "mbt-nonce-1234"
	mbtDigestOpaque = "op1"
)

type echoServerPayload struct {
	Method        string `json:"method"`
	Body          string `json:"body"`
	HasAuth       bool   `json:"has_auth"`
	AuthHeader    string `json:"auth_header"`
	CounterHeader string `json:"counter_header"`
}

func mbtExpectedBodyForKind(kind, sec string) (ct string, raw []byte, isBin bool) {
	switch kind {
	case "empty":
		return "text/plain", nil, false
	case "small_json":
		return "application/json", []byte(`{"ok":true,"n":1}`), false
	case "small_text":
		return "text/plain; charset=utf-8", []byte("line-one\nline-two"), false
	case "echo_secret":
		return "text/plain", []byte("echo:" + sec), false
	case "large_text":
		return "text/plain", []byte(strings.Repeat("LargeTextPayloadLine0123456789\n", 14)), false // 434 bytes
	case "binary_png":
		return "image/png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01, 0x02}, true
	case "binary_oct":
		return "application/octet-stream", []byte{0x00, 0x01, 0xfe, 0xff, 'B', 'I', 'N'}, true
	default:
		return "application/json", []byte(`{"ok":true}`), false
	}
}

func writeKindResponse(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	sec := r.URL.Query().Get("sec")
	if kind == "" {
		reqBodyBytes, _ := io.ReadAll(r.Body)
		payload := echoServerPayload{
			Method:        r.Method,
			Body:          string(reqBodyBytes),
			HasAuth:       r.Header.Get("Authorization") != "",
			AuthHeader:    r.Header.Get("Authorization"),
			CounterHeader: r.Header.Get("X-Counter"),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
		return
	}
	if kind == "small_json" && r.Header.Get("X-Counter") != "" {
		reqBodyBytes, _ := io.ReadAll(r.Body)
		payload := echoServerPayload{
			Method:        r.Method,
			Body:          string(reqBodyBytes),
			HasAuth:       r.Header.Get("Authorization") != "",
			CounterHeader: r.Header.Get("X-Counter"),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
		return
	}
	ct, raw, _ := mbtExpectedBodyForKind(kind, sec)
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(http.StatusOK)
	if len(raw) > 0 {
		_, _ = w.Write(raw)
	}
}

func verifyDigestAuth(r *http.Request) bool {
	authHdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHdr, "Digest ") {
		return false
	}
	cnonce := extractQuotedMBT(authHdr, "cnonce")
	nc := extractUnquotedOrQuotedMBT(authHdr, "nc")
	gotResp := extractQuotedMBT(authHdr, "response")
	if cnonce == "" || nc == "" || gotResp == "" {
		return false
	}
	md5Hex := func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	}
	ha1 := md5Hex("alice:" + mbtDigestRealm + ":" + mbtDigestPass)
	ha2 := md5Hex(r.Method + ":" + r.URL.RequestURI())
	wantResp := md5Hex(ha1 + ":" + mbtDigestNonce + ":" + nc + ":" + cnonce + ":auth:" + ha2)
	return gotResp == wantResp
}

func extractQuotedMBT(header, key string) string {
	idx := strings.Index(header, key+`="`)
	if idx < 0 {
		return ""
	}
	rest := header[idx+len(key)+2:]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func extractUnquotedOrQuotedMBT(header, key string) string {
	if q := extractQuotedMBT(header, key); q != "" {
		return q
	}
	idx := strings.Index(header, key+"=")
	if idx < 0 {
		return ""
	}
	rest := header[idx+len(key)+1:]
	for i := 0; i < len(rest); i++ {
		if rest[i] == ',' || rest[i] == ' ' {
			return rest[:i]
		}
	}
	return rest
}

func startMBTServers() (originSrv, crossSrv *httptest.Server, crossPort string) {
	crossSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeKindResponse(w, r)
	}))
	cu, _ := url.Parse(crossSrv.URL)
	crossPort = cu.Port()

	originSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/echo":
			writeKindResponse(w, r)
		case r.URL.Path == "/digest":
			if !verifyDigestAuth(r) {
				w.Header().Set("WWW-Authenticate",
					fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s", opaque="%s", algorithm=MD5`,
						mbtDigestRealm, mbtDigestNonce, mbtDigestOpaque))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeKindResponse(w, r)
		case strings.HasPrefix(r.URL.Path, "/redir/"):
			nStr := strings.TrimPrefix(r.URL.Path, "/redir/")
			n, _ := strconv.Atoi(nStr)
			if n <= 0 {
				writeKindResponse(w, r)
				return
			}
			if n == 1 && r.URL.Query().Get("cross") == "1" {
				http.Redirect(w, r, "http://localhost:"+crossPort+"/echo", http.StatusFound)
				return
			}
			nextPath := fmt.Sprintf("/redir/%d", n-1)
			if r.URL.RawQuery != "" {
				nextPath += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, nextPath, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))

	return originSrv, crossSrv, crossPort
}

type httpExecMachine struct {
	originURL string

	dir         string
	envPath     string
	stateDir    string
	respBodyDir string
	sourcePath  string

	expectedCounter int
	writtenFiles    map[string][]byte
	secrets         []string
}

func (m *httpExecMachine) Init(t *rapid.T, originURL string) {
	dir, err := os.MkdirTemp("", "httpexec-mbt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})

	m.originURL = originURL
	m.dir = dir
	m.envPath = filepath.Join(dir, "env.postman_environment.json")
	m.stateDir = filepath.Join(dir, "state")
	m.respBodyDir = filepath.Join(dir, "resp-bodies")
	m.sourcePath = filepath.Join(dir, "col.postman_collection.json")

	envJSON := fmt.Sprintf(`{
  "id": "env-httpexec-mbt",
  "name": "HTTPExec MBT Env",
  "_postman_variable_scope": "environment",
  "values": [
    { "key": "bearer_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "basic_pass", "value": %q, "type": "secret", "enabled": true },
    { "key": "apikey_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "digest_pass", "value": %q, "type": "secret", "enabled": true },
    { "key": "hdr_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "counter", "value": "0", "type": "default", "enabled": true }
  ]
}
`, mbtBearerSecret, mbtBasicPass, mbtAPIKeySecret, mbtDigestPass, mbtHeaderSecret)
	if err := os.WriteFile(m.envPath, []byte(envJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	m.expectedCounter = 0
	m.writtenFiles = make(map[string][]byte)
	basicCred := base64.StdEncoding.EncodeToString([]byte("alice:" + mbtBasicPass))
	m.secrets = []string{
		mbtBearerSecret,
		mbtBasicPass,
		mbtAPIKeySecret,
		mbtDigestPass,
		mbtHeaderSecret,
		basicCred,
	}
}

func (m *httpExecMachine) assertNoSecretsInString(t *rapid.T, label, s string) {
	for _, sec := range m.secrets {
		if sec != "" && strings.Contains(s, sec) {
			t.Fatalf("%s leaked secret %q in:\n%s", label, sec, s)
		}
	}
}

func (m *httpExecMachine) assertNoSecretsInResult(t *rapid.T, res *httpexec.RunResult) {
	m.assertNoSecretsInString(t, "Request.URL", res.Request.URL)
	for _, h := range res.Request.Headers {
		m.assertNoSecretsInString(t, "Request.Header["+h.Key+"]", h.Value)
	}
	m.assertNoSecretsInString(t, "Request.Body", res.Request.Body)
	m.assertNoSecretsInString(t, "Verbose", res.Verbose)
	for _, cl := range res.ConsoleLogs {
		m.assertNoSecretsInString(t, "ConsoleLog", cl.Message)
	}
	for _, se := range res.ScriptErrors {
		m.assertNoSecretsInString(t, "ScriptError", se)
	}
	for _, tr := range res.Tests {
		m.assertNoSecretsInString(t, "Test.Name", tr.Name)
		m.assertNoSecretsInString(t, "Test.Error", tr.Error)
	}
}

func authSectionTOML(kind string) string {
	switch kind {
	case "noauth":
		return "[request.auth]\ntype = \"noauth\"\n"
	case "bearer":
		return "[request.auth]\ntype = \"bearer\"\ntoken = \"{{bearer_sec}}\"\n"
	case "basic":
		return "[request.auth]\ntype = \"basic\"\nusername = \"alice\"\npassword = \"{{basic_pass}}\"\n"
	case "apikey_header":
		return "[request.auth]\ntype = \"apikey\"\nkey = \"X-API-Key\"\nvalue = \"{{apikey_sec}}\"\nin = \"header\"\n"
	case "apikey_query":
		return "[request.auth]\ntype = \"apikey\"\nkey = \"api_key\"\nvalue = \"{{apikey_sec}}\"\nin = \"query\"\n"
	case "digest":
		return "[request.auth]\ntype = \"digest\"\nusername = \"alice\"\npassword = \"{{digest_pass}}\"\n"
	default:
		return ""
	}
}

func (m *httpExecMachine) ExecAuthAndBodyVariant(t *rapid.T) {
	authKind := rapid.SampledFrom([]string{
		"noauth",
		"bearer",
		"basic",
		"apikey_header",
		"apikey_query",
		"digest",
	}).Draw(t, "authKind")
	bodyKind := rapid.SampledFrom([]string{
		"empty",
		"small_json",
		"small_text",
		"echo_secret",
		"large_text",
		"binary_png",
		"binary_oct",
	}).Draw(t, "bodyKind")
	maxInline := rapid.SampledFrom([]int{64, 256, -1}).Draw(t, "maxInline")

	path := "/echo"
	if authKind == "digest" {
		path = "/digest"
	}
	rawURL := fmt.Sprintf("%s%s?kind=%s&sec={{hdr_sec}}", m.originURL, path, bodyKind)

	tomlText := fmt.Sprintf(`
[[request]]
name = "AuthBody"
method = "GET"
url = %q

[request.headers]
X-Secret-Hdr = "{{hdr_sec}}"

%s
`, rawURL, authSectionTOML(authKind))

	res, err := httpexec.Execute(tomlText, httpexec.Options{
		Index:              0,
		EnvPath:            m.envPath,
		MaxInlineBodyBytes: maxInline,
		ResponseBodyDir:    m.respBodyDir,
	})
	if err != nil {
		m.assertNoSecretsInString(t, "Execute error", err.Error())
		t.Fatalf("ExecAuthAndBodyVariant failed (%s/%s): %v", authKind, bodyKind, err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for %s/%s, got %d (verbose:\n%s)", authKind, bodyKind, res.StatusCode, res.Verbose)
	}

	m.assertNoSecretsInResult(t, res)

	_, expectedRaw, expectedBin := mbtExpectedBodyForKind(bodyKind, mbtHeaderSecret)
	if res.SizeBytes != len(expectedRaw) {
		t.Fatalf("SizeBytes mismatch for %s: got=%d want=%d", bodyKind, res.SizeBytes, len(expectedRaw))
	}
	if res.IsBinary != expectedBin {
		t.Fatalf("IsBinary mismatch for %s: got=%v want=%v", bodyKind, res.IsBinary, expectedBin)
	}

	exceedsLimit := !expectedBin && maxInline > 0 && len(expectedRaw) > maxInline
	shouldDump := len(expectedRaw) > 0 && (expectedBin || exceedsLimit)

	switch {
	case len(expectedRaw) == 0:
		if res.Body != "" || res.BodyFile != "" || res.VerboseBodyRange != nil || res.IsBinary {
			t.Fatalf("unexpected fields for empty body: %+v", res)
		}
	case shouldDump:
		if res.Body != "" {
			t.Fatalf("expected empty inline Body when dumped to file, got %q", res.Body)
		}
		if res.BodyFile == "" {
			t.Fatalf("expected non-empty BodyFile for %s (maxInline=%d)", bodyKind, maxInline)
		}
		if res.VerboseBodyRange != nil {
			t.Fatalf("expected nil VerboseBodyRange when dumped to file, got %+v", res.VerboseBodyRange)
		}
		if _, exists := m.writtenFiles[res.BodyFile]; exists {
			t.Fatalf("BodyFile overwritten existing path %q", res.BodyFile)
		}
		if !strings.Contains(res.Verbose, "* Saved to: "+res.BodyFile) {
			t.Fatalf("Verbose missing Saved to line for %q:\n%s", res.BodyFile, res.Verbose)
		}
		info, statErr := os.Stat(res.BodyFile)
		if statErr != nil {
			t.Fatalf("stat BodyFile %q failed: %v", res.BodyFile, statErr)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("BodyFile %q mode=%v, want 0600", res.BodyFile, info.Mode().Perm())
		}
		diskBytes, readErr := os.ReadFile(res.BodyFile)
		if readErr != nil {
			t.Fatalf("read BodyFile %q failed: %v", res.BodyFile, readErr)
		}
		if !bytes.Equal(diskBytes, expectedRaw) {
			t.Fatalf("BodyFile %q bytes mismatch: got=%x want=%x", res.BodyFile, diskBytes, expectedRaw)
		}
		m.writtenFiles[res.BodyFile] = expectedRaw
	default:
		if res.BodyFile != "" {
			t.Fatalf("expected empty BodyFile for inline %s, got %q", bodyKind, res.BodyFile)
		}
		if res.Body == "" || res.VerboseBodyRange == nil {
			t.Fatalf("expected inline Body and VerboseBodyRange for %s, got body=%q range=%+v", bodyKind, res.Body, res.VerboseBodyRange)
		}
		lines := strings.Split(res.Verbose, "\n")
		r := res.VerboseBodyRange
		if r.StartLine < 2 || r.EndLine < r.StartLine || r.EndLine >= len(lines) {
			t.Fatalf("invalid VerboseBodyRange %+v for %d verbose lines:\n%s", r, len(lines), res.Verbose)
		}
		if lines[r.StartLine-2] != "<" {
			t.Fatalf("expected '<' before VerboseBodyRange, got %q", lines[r.StartLine-2])
		}
		if !strings.HasPrefix(lines[r.EndLine], "* Timings:") {
			t.Fatalf("expected '* Timings:' after VerboseBodyRange, got %q", lines[r.EndLine])
		}
		gotVerboseBody := strings.Join(lines[r.StartLine-1:r.EndLine], "\n")
		wantVerboseBody := strings.TrimSuffix(strings.ReplaceAll(strings.ReplaceAll(res.Body, "\r\n", "\n"), "\r", ""), "\n")
		for _, sec := range m.secrets {
			wantVerboseBody = strings.ReplaceAll(wantVerboseBody, sec, "********")
		}
		if gotVerboseBody != wantVerboseBody {
			t.Fatalf("VerboseBodyRange text mismatch:\ngot:  %q\nwant: %q", gotVerboseBody, wantVerboseBody)
		}
	}
}

func (m *httpExecMachine) ExecRedirectVariant(t *rapid.T) {
	hops := rapid.IntRange(0, 3).Draw(t, "hops")
	followRedirects := rapid.Bool().Draw(t, "followRedirects")
	maxRedirects := rapid.IntRange(0, 3).Draw(t, "maxRedirects")
	followOriginalMethod := rapid.Bool().Draw(t, "followOriginalMethod")
	followAuthHeader := rapid.Bool().Draw(t, "followAuthHeader")
	crossHost := rapid.Bool().Draw(t, "crossHost")
	authKind := rapid.SampledFrom([]string{"bearer", "apikey_query"}).Draw(t, "redirAuth")

	targetURL := fmt.Sprintf("%s/redir/%d", m.originURL, hops)
	if crossHost {
		targetURL += "?cross=1"
	}

	tomlText := fmt.Sprintf(`
[[request]]
name = "RedirTest"
method = "POST"
url = %q
body_type = "json"
body = '{"hop":1}'

%s

[request.protocol_profile_behavior]
follow_redirects = %v
max_redirects = %d
follow_original_http_method = %v
follow_authorization_header = %v
`, targetURL, authSectionTOML(authKind), followRedirects, maxRedirects, followOriginalMethod, followAuthHeader)

	res, err := httpexec.Execute(tomlText, httpexec.Options{
		Index:           0,
		EnvPath:         m.envPath,
		ResponseBodyDir: m.respBodyDir,
	})

	if followRedirects && hops > maxRedirects {
		if err == nil {
			t.Fatalf("expected max redirects error (hops=%d, max=%d), got status=%d", hops, maxRedirects, res.StatusCode)
		}
		m.assertNoSecretsInString(t, "Redirect limit error", err.Error())
		return
	}

	if err != nil {
		m.assertNoSecretsInString(t, "Redirect error", err.Error())
		t.Fatalf("unexpected redirect error (hops=%d, follow=%v, max=%d): %v", hops, followRedirects, maxRedirects, err)
	}
	m.assertNoSecretsInResult(t, res)

	if !followRedirects && hops > 0 {
		if res.StatusCode != http.StatusFound {
			t.Fatalf("expected 302 when follow_redirects=false, got %d", res.StatusCode)
		}
		return
	}

	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after redirect, got %d", res.StatusCode)
	}
	if hops > 0 {
		var echo echoServerPayload
		if uErr := json.Unmarshal([]byte(res.Body), &echo); uErr != nil {
			t.Fatalf("unmarshal redirect echo failed: %v (body=%q)", uErr, res.Body)
		}
		if followOriginalMethod && !crossHost {
			if echo.Method != "POST" || echo.Body != `{"hop":1}` {
				t.Fatalf("expected POST and body preserved on same-origin, got method=%q body=%q", echo.Method, echo.Body)
			}
		} else {
			if echo.Method != "GET" || echo.Body != "" {
				t.Fatalf("expected GET without body (followOriginalMethod=%v, crossHost=%v), got method=%q body=%q", followOriginalMethod, crossHost, echo.Method, echo.Body)
			}
		}
		if crossHost && authKind == "bearer" && echo.HasAuth != followAuthHeader {
			t.Fatalf("cross-host Authorization mismatch: got HasAuth=%v want=%v", echo.HasAuth, followAuthHeader)
		}
	}
}

func (m *httpExecMachine) ExecScriptStateStep(t *rapid.T) {
	tomlText := fmt.Sprintf(`
[[request]]
name = "CounterStep"
method = "GET"
url = "%s/echo?kind=small_json"

[request.headers]
X-Counter = "{{counter}}"

[request.scripts]
test = '''
const cur = Number(pm.environment.get("counter") || "0");
pm.environment.set("counter", String(cur + 1));
pm.collectionVariables.set("col_counter", String(cur + 1));
console.log("sec", pm.environment.get("bearer_sec"));
pm.test("counter header matched", function() {
  pm.expect(pm.response.json().counter_header).to.eql(String(cur));
});
'''
`, m.originURL)

	res, err := httpexec.Execute(tomlText, httpexec.Options{
		Index:           0,
		EnvPath:         m.envPath,
		SourcePath:      m.sourcePath,
		StateDir:        m.stateDir,
		ResponseBodyDir: m.respBodyDir,
	})
	if err != nil {
		m.assertNoSecretsInString(t, "Script step error", err.Error())
		t.Fatalf("ExecScriptStateStep failed: %v", err)
	}
	m.assertNoSecretsInResult(t, res)

	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("counter test failed (expected=%d): %+v", m.expectedCounter, res.Tests)
	}
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0].Message != "sec ********" {
		t.Fatalf("expected masked console log, got %+v", res.ConsoleLogs)
	}
	var echo echoServerPayload
	if err := json.Unmarshal([]byte(res.Body), &echo); err != nil {
		t.Fatalf("unmarshal script echo failed: %v", err)
	}
	if echo.CounterHeader != strconv.Itoa(m.expectedCounter) {
		t.Fatalf("X-Counter mismatch: got=%q want=%d", echo.CounterHeader, m.expectedCounter)
	}
	m.expectedCounter++
}

func (m *httpExecMachine) Check(t *rapid.T) {
	for path, wantBytes := range m.writtenFiles {
		gotBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("written file %q unreadable: %v", path, err)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("written file %q was overwritten or altered", path)
		}
	}
}

func TestHTTPExecuteLifecycle_MBT(t *testing.T) {
	originSrv, crossSrv, _ := startMBTServers()
	defer originSrv.Close()
	defer crossSrv.Close()

	rapid.Check(t, func(t *rapid.T) {
		m := &httpExecMachine{}
		m.Init(t, originSrv.URL)

		actions := map[string]func(*rapid.T){
			"ExecAuthAndBodyVariant": m.ExecAuthAndBodyVariant,
			"ExecRedirectVariant":    m.ExecRedirectVariant,
			"ExecScriptStateStep":    m.ExecScriptStateStep,
		}
		actionNames := []string{
			"ExecAuthAndBodyVariant",
			"ExecRedirectVariant",
			"ExecScriptStateStep",
		}
		steps := rapid.IntRange(1, 10).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			act := rapid.SampledFrom(actionNames).Draw(t, fmt.Sprintf("action_%d", i))
			actions[act](t)
			m.Check(t)
		}
	})
}
