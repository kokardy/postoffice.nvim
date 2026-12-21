package curlgen

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

func TestGenerateCurlAndMaskSecrets(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "secret_tok", "value": "tok_live_999", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[[request]]
method = "POST"
url = "https://api.example.com/items"
body_type = "json"
body = '''{"msg":"it's ok"}'''

[request.auth]
type = "bearer"
token = "{{secret_tok}}"
`

	// シークレット展開版
	unmasked, err := Generate(tomlText, httpexec.Options{
		Index:     0,
		EnvPath:   envPath,
		CurlShell: "posix",
	}, false)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if !strings.Contains(unmasked, "Bearer tok_live_999") {
		t.Fatalf("expected unmasked secret in curl: %s", unmasked)
	}
	if !strings.Contains(unmasked, `'{"msg":"it'\''s ok"}'`) {
		t.Fatalf("expected single-quote shell escaping in curl: %s", unmasked)
	}

	// マスク版
	masked, err := Generate(tomlText, httpexec.Options{
		Index:     0,
		EnvPath:   envPath,
		CurlShell: "posix",
	}, true)
	if err != nil {
		t.Fatalf("Generate masked failed: %v", err)
	}
	if strings.Contains(masked, "tok_live_999") {
		t.Fatalf("secret leaked in masked curl: %s", masked)
	}
	if !strings.Contains(masked, "Bearer ********") {
		t.Fatalf("expected masked bearer in curl: %s", masked)
	}
}

func TestGenerateCurlProtocolProfileBehavior(t *testing.T) {
	// protocolProfileBehavior 未設定時は余分なフラグが付与されない
	plainTOML := `
[[request]]
method = "GET"
url = "https://api.example.com/ping"
`
	plainCmd, err := Generate(plainTOML, httpexec.Options{Index: 0}, false)
	if err != nil {
		t.Fatalf("Generate plain failed: %v", err)
	}
	if strings.Contains(plainCmd, " -k") || strings.Contains(plainCmd, " -L") || strings.Contains(plainCmd, "-H ") {
		t.Fatalf("expected plain curl without PPB flags, got:\n%s", plainCmd)
	}

	// strict_ssl=false -> -k, follow_redirects=true -> -L, disabled_system_headers -> -H '<Key>:'
	ppbTOML := `
[collection.protocol_profile_behavior]
strict_ssl = false
follow_redirects = true

[[request]]
method = "GET"
url = "https://api.example.com/items"
body_type = "json"
body = '{"a":1}'

[request.protocol_profile_behavior]
disable_body_pruning = true

[request.protocol_profile_behavior.disabled_system_headers]
user-agent = true
accept-encoding = true
`
	// AllowCollectionInsecure=false (デフォルト) かつ Insecure=false では strict_ssl=false でも -k を付けない
	cmdDenied, err := Generate(ppbTOML, httpexec.Options{Index: 0, Insecure: false, AllowCollectionInsecure: false}, false)
	if err != nil {
		t.Fatalf("Generate PPB denied failed: %v", err)
	}
	if strings.Contains(cmdDenied, " -k") {
		t.Fatalf("expected no -k flag when AllowCollectionInsecure=false, got:\n%s", cmdDenied)
	}

	// AllowCollectionInsecure=true 時は strict_ssl=false により -k を付ける
	cmdAllowed, err := Generate(ppbTOML, httpexec.Options{Index: 0, Insecure: false, AllowCollectionInsecure: true}, false)
	if err != nil {
		t.Fatalf("Generate PPB allowed failed: %v", err)
	}
	if !strings.Contains(cmdAllowed, " -k") {
		t.Fatalf("expected -k flag when AllowCollectionInsecure=true, got:\n%s", cmdAllowed)
	}

	cmd, err := Generate(ppbTOML, httpexec.Options{Index: 0, Insecure: true}, false)
	if err != nil {
		t.Fatalf("Generate PPB failed: %v", err)
	}
	if strings.Count(cmd, " -k ") > 1 {
		t.Fatalf("expected single -k flag, got:\n%s", cmd)
	}
	for _, want := range []string{
		"-k",
		"-L",
		"-H 'Accept-Encoding:'",
		"-H 'User-Agent:'",
		"--data-raw '{\"a\":1}'",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("expected %q in curl output:\n%s", want, cmd)
		}
	}
}

func TestGenerateCurlAdvancedAuth(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.json")
	if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "sec_val", "value": "super-secret-xyz", "type": "secret" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("digest challenge", func(t *testing.T) {
		tomlText := `
[[request]]
method = "GET"
url = "https://api.example.com/digest"

[request.auth]
type = "digest"
username = "alice"
password = "{{sec_val}}"
`
		unmasked, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath}, false)
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		if !strings.Contains(unmasked, "--digest") || !strings.Contains(unmasked, `-u 'alice:super-secret-xyz'`) {
			t.Fatalf("unexpected digest curl: %s", unmasked)
		}

		masked, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("Generate masked failed: %v", err)
		}
		if strings.Contains(masked, "super-secret-xyz") || !strings.Contains(masked, `-u 'alice:********'`) {
			t.Fatalf("expected masked digest curl: %s", masked)
		}
	})

	t.Run("digest pre-filled nonce", func(t *testing.T) {
		tomlText := `
[[request]]
method = "GET"
url = "https://api.example.com/digest"

[request.auth]
type = "digest"
username = "alice"
password = "{{sec_val}}"
realm = "r"
nonce = "n1"
`
		out, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		if strings.Contains(out, "--digest") || !strings.Contains(out, `-H 'Authorization: Digest `) || !strings.Contains(out, `response="********"`) {
			t.Fatalf("expected pre-filled digest Authorization header: %s", out)
		}
	})

	t.Run("ntlm with and without domain", func(t *testing.T) {
		withDomain := `
[[request]]
method = "GET"
url = "https://intranet.example.com/"

[request.auth]
type = "ntlm"
username = "jdoe"
password = "{{sec_val}}"
domain = "CORP"
`
		unmasked, err := Generate(withDomain, httpexec.Options{Index: 0, EnvPath: envPath}, false)
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		if !strings.Contains(unmasked, "--ntlm") || !strings.Contains(unmasked, `-u 'CORP\jdoe:super-secret-xyz'`) {
			t.Fatalf("unexpected ntlm curl: %s", unmasked)
		}
		masked, err := Generate(withDomain, httpexec.Options{Index: 0, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("Generate masked failed: %v", err)
		}
		if strings.Contains(masked, "super-secret-xyz") || !strings.Contains(masked, `-u 'CORP\jdoe:********'`) {
			t.Fatalf("expected masked ntlm curl: %s", masked)
		}

		noDomain := `
[[request]]
method = "GET"
url = "https://intranet.example.com/"

[request.auth]
type = "ntlm"
username = "jdoe"
password = "pw1"
`
		outNoDom, err := Generate(noDomain, httpexec.Options{Index: 0}, true)
		if err != nil {
			t.Fatalf("Generate no-domain ntlm failed: %v", err)
		}
		if !strings.Contains(outNoDom, "--ntlm") || !strings.Contains(outNoDom, `-u 'jdoe:********'`) {
			t.Fatalf("expected masked no-domain ntlm curl: %s", outNoDom)
		}
	})

	t.Run("awsv4, oauth2, oauth1, hawk, edgegrid", func(t *testing.T) {
		cases := []struct {
			name        string
			toml        string
			wantPresent string
			wantAbsent  string
		}{
			{
				name: "awsv4 header",
				toml: `
[[request]]
method = "GET"
url = "https://example.amazonaws.com/test"

[request.auth]
type = "awsv4"
accessKey = "AKIA123"
secretKey = "{{sec_val}}"
region = "us-east-1"
service = "s3"
`,
				wantPresent: "Signature=********",
				wantAbsent:  "super-secret-xyz",
			},
			{
				name: "awsv4 query",
				toml: `
[[request]]
method = "GET"
url = "https://example.amazonaws.com/test"

[request.auth]
type = "awsv4"
accessKey = "AKIA123"
secretKey = "{{sec_val}}"
addAuthDataToQuery = true
`,
				wantPresent: "X-Amz-Signature=********",
				wantAbsent:  "super-secret-xyz",
			},
			{
				name: "oauth2 query",
				toml: `
[[request]]
method = "GET"
url = "https://api.example.com/me"

[request.auth]
type = "oauth2"
accessToken = "{{sec_val}}"
addTokenTo = "query"
`,
				wantPresent: "access_token=********",
				wantAbsent:  "super-secret-xyz",
			},
			{
				name: "oauth1 header",
				toml: `
[[request]]
method = "GET"
url = "https://api.example.com/oauth1"

[request.auth]
type = "oauth1"
consumerKey = "ck1"
consumerSecret = "{{sec_val}}"
timestamp = "1700000000"
nonce = "n1"
`,
				wantPresent: `oauth_signature="********"`,
				wantAbsent:  "super-secret-xyz",
			},
			{
				name: "hawk header",
				toml: `
[[request]]
method = "GET"
url = "https://api.example.com/hawk"

[request.auth]
type = "hawk"
authId = "id1"
authKey = "{{sec_val}}"
timestamp = "1700000000"
nonce = "n1"
`,
				wantPresent: `mac="********"`,
				wantAbsent:  "super-secret-xyz",
			},
			{
				name: "edgegrid header",
				toml: `
[[request]]
method = "GET"
url = "https://akaa.example.com/edge"

[request.auth]
type = "edgegrid"
accessToken = "at1"
clientToken = "ct1"
clientSecret = "{{sec_val}}"
timestamp = "20260101T00:00:00+0000"
nonce = "n1"
`,
				wantPresent: "signature=********",
				wantAbsent:  "super-secret-xyz",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				out, err := Generate(tc.toml, httpexec.Options{Index: 0, EnvPath: envPath}, true)
				if err != nil {
					t.Fatalf("Generate(%s) failed: %v", tc.name, err)
				}
				if !strings.Contains(out, tc.wantPresent) {
					t.Fatalf("expected %q in curl:\n%s", tc.wantPresent, out)
				}
				if strings.Contains(out, tc.wantAbsent) {
					t.Fatalf("secret %q leaked in curl:\n%s", tc.wantAbsent, out)
				}
			})
		}
	})

	t.Run("edgegrid baseUri propagates full URL to curl", func(t *testing.T) {
		tomlText := `
[[request]]
method = "GET"
url = "/diagnostic-tools/v2/locations?x=1"

[request.auth]
type = "edgegrid"
baseUri = "https://akaa-base.luna.akamaiapis.net"
accessToken = "at1"
clientToken = "ct1"
clientSecret = "{{sec_val}}"
timestamp = "20260101T00:00:00+0000"
nonce = "n1"
`
		out, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		if !strings.Contains(out, "'https://akaa-base.luna.akamaiapis.net/diagnostic-tools/v2/locations?x=1'") {
			t.Fatalf("expected resolved edgegrid URL in curl:\n%s", out)
		}
	})

	t.Run("lazy body skips reading file when auth does not require body", func(t *testing.T) {
		outsideAbs, err := filepath.Abs(filepath.Join(filepath.Dir(dir), "nonexistent-huge-file.bin"))
		if err != nil {
			t.Fatal(err)
		}
		tomlAbs := `
[[request]]
method = "POST"
url = "https://api.example.com/upload"

[request.body]
mode = "file"
src = ` + fmt.Sprintf("%q", filepath.ToSlash(outsideAbs)) + `

[request.auth]
type = "bearer"
token = "{{sec_val}}"
`
		// デフォルトでは baseDir 外の絶対パスが拒否される
		if _, err := Generate(tomlAbs, httpexec.Options{Index: 0, BaseDir: dir, EnvPath: envPath}, true); err == nil {
			t.Fatal("expected external absolute path rejected when AllowExternalFiles=false")
		}

		// AllowExternalFiles=true 時はファイル読み込みをスキップして生成される
		outAllowed, err := Generate(tomlAbs, httpexec.Options{Index: 0, BaseDir: dir, EnvPath: envPath, AllowExternalFiles: true}, true)
		if err != nil {
			t.Fatalf("expected curl Generate with AllowExternalFiles=true not to read file, got err: %v", err)
		}
		if !strings.Contains(outAllowed, "--data-binary '@"+outsideAbs+"'") {
			t.Fatalf("unexpected file curl output:\n%s", outAllowed)
		}

		// baseDir 内の未存在相対パスはデフォルトでもファイル読み込みをスキップして生成される
		tomlRel := `
[[request]]
method = "POST"
url = "https://api.example.com/upload"

[request.body]
mode = "file"
src = "nonexistent-huge-file.bin"

[request.auth]
type = "bearer"
token = "{{sec_val}}"
`
		outRel, err := Generate(tomlRel, httpexec.Options{Index: 0, BaseDir: dir, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("expected curl Generate for relative path inside baseDir not to read file, got err: %v", err)
		}
		wantRel := filepath.Join(dir, "nonexistent-huge-file.bin")
		if !strings.Contains(outRel, "--data-binary '@"+wantRel+"'") {
			t.Fatalf("unexpected relative file curl output:\n%s", outRel)
		}
	})

	t.Run("body-signed curl uses exact SignedBody and SignedContentType", func(t *testing.T) {
		oauth1TOML := `
[[request]]
method = "POST"
url = "https://api.example.com/submit"

[request.body]
mode = "urlencoded"

[request.body.fields]
status = "hello world"
b = "1"

[request.auth]
type = "oauth1"
consumerKey = "ck1"
consumerSecret = "{{sec_val}}"
timestamp = "1700000000"
nonce = "n1"
`
		outOAuth1, err := Generate(oauth1TOML, httpexec.Options{Index: 0, EnvPath: envPath, CurlShell: "posix"}, true)
		if err != nil {
			t.Fatalf("Generate oauth1 urlencoded failed: %v", err)
		}
		if !strings.Contains(outOAuth1, "-H 'Content-Type: application/x-www-form-urlencoded'") ||
			!strings.Contains(outOAuth1, "--data-raw 'b=1&status=hello+world'") {
			t.Fatalf("expected exact signed urlencoded payload in curl:\n%s", outOAuth1)
		}
		if strings.Contains(outOAuth1, "--data-urlencode") {
			t.Fatalf("did not expect --data-urlencode when SignedBody is used:\n%s", outOAuth1)
		}

		awsFormTOML := `
[[request]]
method = "POST"
url = "https://example.amazonaws.com/form"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "field1"
value = "val1"

[request.auth]
type = "awsv4"
accessKey = "AKIA123"
secretKey = "{{sec_val}}"
region = "us-east-1"
service = "execute-api"
`
		outAWS, err := Generate(awsFormTOML, httpexec.Options{Index: 0, EnvPath: envPath, CurlShell: "posix"}, true)
		if err != nil {
			t.Fatalf("Generate awsv4 formdata failed: %v", err)
		}
		if !strings.Contains(outAWS, "-H 'Content-Type: multipart/form-data; boundary=") ||
			!strings.Contains(outAWS, "--data-raw '") ||
			!strings.Contains(outAWS, `name="field1"`) {
			t.Fatalf("expected exact signed formdata payload and Content-Type in curl:\n%s", outAWS)
		}
		if strings.Contains(outAWS, " -F ") {
			t.Fatalf("did not expect -F when SignedBody is used:\n%s", outAWS)
		}
	})

	t.Run("url-escaped secret query values are masked in curl", func(t *testing.T) {
		specialEnvPath := filepath.Join(dir, "special_env.json")
		rawSecret := "session+/= token"
		if err := os.WriteFile(specialEnvPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "q_sec", "value": "`+rawSecret+`", "type": "secret" }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		tomlText := `
[[request]]
method = "GET"
url = "https://api.example.com/me"

[request.auth]
type = "oauth2"
accessToken = "{{q_sec}}"
addTokenTo = "query"
`
		masked, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: specialEnvPath}, true)
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		escaped := url.QueryEscape(rawSecret)
		if strings.Contains(masked, escaped) || strings.Contains(masked, rawSecret) {
			t.Fatalf("URL-escaped secret %q leaked in masked curl:\n%s", escaped, masked)
		}
		if !strings.Contains(masked, "access_token=********") {
			t.Fatalf("expected masked access_token in curl:\n%s", masked)
		}
	})
}

func TestGenerateCurlRunsPreRequestWithoutPersistingState(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "dev.postman_environment.json")
	localEnvPath := postman.LocalOverridePath(envPath)
	stateDir := filepath.Join(dir, "state")
	sourcePath := filepath.Join(dir, "api.postman_collection.json")

	if err := os.WriteFile(envPath, []byte(`{
  "name": "Dev",
  "values": [
    { "key": "api_key", "value": "init-secret", "type": "secret" },
    { "key": "host", "value": "api.example.com" }
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tomlText := `
[collection]
name = "Curl PreRequest"

[collection.scripts]
prerequest = '''
pm.variables.set("trace", "C");
pm.collectionVariables.set("col_only_curl", "should-not-persist");
'''
test = '''
throw new Error("test script must not run during curl generation");
'''

[[folder]]
path = "Users"

[folder.scripts]
prerequest = '''
pm.variables.set("trace", pm.variables.get("trace") + ">F");
'''

[[request]]
name = "Create"
folder = "Users"
method = "GET"
url = "https://{{host}}/old"

[request.scripts]
prerequest = '''
pm.request.method = "POST";
pm.request.url = "https://{{host}}/v2/users";
pm.request.headers.upsert({ key: "X-Trace", value: pm.variables.get("trace") + ">R" });
pm.request.headers.upsert({ key: "Authorization", value: "Bearer {{api_key}}" });
pm.request.body.raw = '{"ok":true}';
pm.environment.set("api_key", "rotated-pre-secret");
'''
`

	opts := httpexec.Options{
		Index:      0,
		EnvPath:    envPath,
		SourcePath: sourcePath,
		StateDir:   stateDir,
	}

	// デフォルト (AllowCurlSideEffects=false) では prerequest スクリプトを実行しない
	safeCmd, err := Generate(tomlText, opts, false)
	if err != nil {
		t.Fatalf("Generate default failed: %v", err)
	}
	if strings.Contains(safeCmd, "v2/users") || strings.Contains(safeCmd, "rotated-pre-secret") {
		t.Fatalf("expected prerequest not executed by default in curlgen, got:\n%s", safeCmd)
	}
	if !strings.Contains(safeCmd, "'https://api.example.com/old'") {
		t.Fatalf("expected original URL preserved when side effects disabled, got:\n%s", safeCmd)
	}

	// AllowCurlSideEffects=true を指定した場合のみ prerequest が実行され、状態は永続化されない
	opts.AllowCurlSideEffects = true
	unmasked, err := Generate(tomlText, opts, false)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if !strings.Contains(unmasked, "-X 'POST'") ||
		!strings.Contains(unmasked, "'https://api.example.com/v2/users'") ||
		!strings.Contains(unmasked, "'X-Trace: C>F>R'") ||
		!strings.Contains(unmasked, "'Authorization: Bearer rotated-pre-secret'") ||
		!strings.Contains(unmasked, `--data-raw '{"ok":true}'`) {
		t.Fatalf("curl did not reflect prerequest mutations:\n%s", unmasked)
	}

	masked, err := Generate(tomlText, opts, true)
	if err != nil {
		t.Fatalf("Generate masked failed: %v", err)
	}
	if strings.Contains(masked, "rotated-pre-secret") {
		t.Fatalf("rotated prerequest secret leaked in masked curl:\n%s", masked)
	}
	if !strings.Contains(masked, "Authorization: Bearer ********") {
		t.Fatalf("expected masked bearer in curl:\n%s", masked)
	}

	// curl 生成では .local.json や stateDir に永続化されないこと
	if _, err := os.Stat(localEnvPath); !os.IsNotExist(err) {
		t.Fatalf("curl generation must not create local env override %s", localEnvPath)
	}
	stateKey := postman.CollectionStateKey(sourcePath, dir, "Curl PreRequest")
	loadedState, err := postman.LoadCollectionState(stateDir, stateKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedState) != 0 {
		t.Fatalf("curl generation must not persist collection state, got %+v", loadedState)
	}
}

func TestGenerateCurlDisabledContentTypeWithAuth(t *testing.T) {
	tomlText := `
[[request]]
name = "AWSv4 No CT"
method = "POST"
url = "https://example.com/items"

[request.protocol_profile_behavior.disabled_system_headers]
Content-Type = true

[request.auth]
type = "awsv4"
accessKey = "AKIAEXAMPLE"
secretKey = "secret"
region = "us-east-1"
service = "s3"

[request.body]
mode = "urlencoded"

[request.body.fields]
a = "1"
`
	cmd, err := Generate(tomlText, httpexec.Options{Index: 0}, false)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if strings.Contains(cmd, "application/x-www-form-urlencoded") {
		t.Fatalf("expected SignedContentType omitted when Content-Type is disabled, got:\n%s", cmd)
	}
	if !strings.Contains(cmd, "-H 'Content-Type:'") || !strings.Contains(cmd, "--data-raw 'a=1'") {
		t.Fatalf("expected suppression header -H 'Content-Type:' and --data-raw body, got:\n%s", cmd)
	}
	if strings.Contains(cmd, "content-type") {
		t.Fatalf("expected content-type excluded from AWSv4 SignedHeaders, got:\n%s", cmd)
	}
}

func TestGenerateCurlSkipsOAuth2NetworkFetchByDefault(t *testing.T) {
	var tokenHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "curl-oauth-tok",
				"token_type":   "Bearer",
			})
		}
	}))
	defer srv.Close()

	tomlText := `
[[request]]
method = "GET"
url = "https://api.example.com/data"

[request.auth]
type = "oauth2"
grant_type = "client_credentials"
accessTokenUrl = "` + srv.URL + `/token"
clientId = "cid"
clientSecret = "csec"
`
	safeCmd, err := Generate(tomlText, httpexec.Options{Index: 0}, true)
	if err != nil {
		t.Fatalf("Generate default failed: %v", err)
	}
	if tokenHits.Load() != 0 {
		t.Fatalf("expected 0 OAuth2 token requests by default, got %d", tokenHits.Load())
	}
	if strings.Contains(safeCmd, "Authorization") {
		t.Fatalf("expected no Authorization header fetched by default, got:\n%s", safeCmd)
	}

	sideCmd, err := Generate(tomlText, httpexec.Options{Index: 0, AllowCurlSideEffects: true}, false)
	if err != nil {
		t.Fatalf("Generate with AllowCurlSideEffects failed: %v", err)
	}
	if tokenHits.Load() != 1 {
		t.Fatalf("expected 1 OAuth2 token request with AllowCurlSideEffects=true, got %d", tokenHits.Load())
	}
	if !strings.Contains(sideCmd, "Authorization: Bearer curl-oauth-tok") {
		t.Fatalf("expected fetched OAuth2 header in curl output, got:\n%s", sideCmd)
	}
}

func TestGenerateCurlSecurityHardening(t *testing.T) {
	t.Run("URL scheme validation, -g and -- delimiter", func(t *testing.T) {
		okTOML := `
[[request]]
method = "GET"
url = "https://api.example.com/items?a=[1-3]&b={x,y}"
`
		out, err := Generate(okTOML, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate valid URL failed: %v", err)
		}
		if !strings.HasPrefix(out, "curl -g ") {
			t.Fatalf("expected curl -g prefix, got:\n%s", out)
		}
		if !strings.Contains(out, "-- 'https://api.example.com/items?a=[1-3]&b={x,y}'") {
			t.Fatalf("expected -- before URL, got:\n%s", out)
		}

		for _, badURL := range []string{
			"-o/tmp/pwn",
			"-K/tmp/cfg",
			"file:///etc/passwd",
			"gopher://127.0.0.1:70/_1",
			"ftp://example.com/file",
			"https://example.com/ok\nX-Injected: 1",
			"https://example.com/ok\x00evil",
			"https:///missing-host",
			"http://:8080/path",
			"https://user:pass@:443/",
			" https://example.com/leading-space",
			"https://example.com/has space",
			"https://example.com/\u0085c1",
			"https://example.com/\u009bc1",
		} {
			tomlText := "[[request]]\nmethod = \"GET\"\nurl = " + stringQuoteTOML(badURL) + "\n"
			if _, err := Generate(tomlText, httpexec.Options{Index: 0}, false); err == nil {
				t.Fatalf("expected URL %q rejected, but succeeded", badURL)
			}
		}

		for _, okURL := range []string{
			"HTTP://example.com/upper",
			"https://user:pass@example.com:8443/path#frag",
		} {
			tomlText := "[[request]]\nmethod = \"GET\"\nurl = " + stringQuoteTOML(okURL) + "\n"
			if _, err := Generate(tomlText, httpexec.Options{Index: 0, CurlShell: "posix"}, false); err != nil {
				t.Fatalf("expected URL %q accepted, got err: %v", okURL, err)
			}
		}

		// body.mode = "file" で src が空の場合はエラー
		if _, err := Generate("[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"file\"\nsrc = \"\"\n", httpexec.Options{Index: 0}, false); err == nil {
			t.Fatal("expected empty file src rejected")
		}
	})

	t.Run("formdata uses --form-string for text and validates file/key/content-type", func(t *testing.T) {
		tomlText := `
[[request]]
method = "POST"
url = "https://api.example.com/form"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "note1"
value = "@/etc/passwd"

[[request.body.fields]]
key = "note2"
value = "</etc/passwd"

[[request.body.fields]]
key = "note3"
value = "val;headers=@/etc/passwd"

[[request.body.fields]]
key = "typed"
value = '@/etc/passwd;headers="x"\tail'
content_type = "text/plain"
`
		out, err := Generate(tomlText, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate formdata failed: %v", err)
		}
		if !strings.Contains(out, "--form-string 'note1=@/etc/passwd'") ||
			!strings.Contains(out, "--form-string 'note2=</etc/passwd'") ||
			!strings.Contains(out, "--form-string 'note3=val;headers=@/etc/passwd'") {
			t.Fatalf("expected --form-string for text formdata parts, got:\n%s", out)
		}
		if !strings.Contains(out, `-F 'typed="@/etc/passwd;headers=\"x\"\\tail";type=text/plain'`) {
			t.Fatalf("expected escaped quoted -F for typed text formdata part, got:\n%s", out)
		}

		baseDir := t.TempDir()
		badTOMLs := []string{
			// key with '=' or ';'
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"formdata\"\n[[request.body.fields]]\nkey = \"k=1;type=text/html\"\nvalue = \"v\"\n",
			// content_type with ';'
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"formdata\"\n[[request.body.fields]]\nkey = \"k\"\nvalue = \"v\"\ncontent_type = \"text/plain;headers=@/etc/passwd\"\n",
			// file path with ';'
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"formdata\"\n[[request.body.fields]]\nkey = \"f\"\nfile = \"a;headers=@/etc/passwd\"\n",
			// file path with ','
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"formdata\"\n[[request.body.fields]]\nkey = \"f\"\nfile = \"a,b.txt\"\n",
			// file path with '"'
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\n[request.body]\nmode = \"formdata\"\n[[request.body.fields]]\nkey = \"f\"\nfile = 'a\"b.txt'\n",
		}
		for i, bt := range badTOMLs {
			if _, err := Generate(bt, httpexec.Options{Index: 0, BaseDir: baseDir}, false); err == nil {
				t.Fatalf("case %d: expected unsafe formdata rejected", i)
			}
		}
	})

	t.Run("rejects invalid methods, @ headers, and control chars while allowing Japanese UTF-8", func(t *testing.T) {
		badCases := []string{
			"[[request]]\nmethod = \"GET -o /tmp/x\"\nurl = \"https://example.com\"\n",
			"[[request]]\nmethod = \"GET\n\"\nurl = \"https://example.com\"\n",
			"[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n[request.headers]\n\"@/etc/passwd\" = \"1\"\n",
			"[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n[request.headers]\nX-Bad = \"val\r\nEvil: 1\"\n",
			"[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n[request.headers]\nX-Esc = \"val\u001b[31m\"\n",
			"[[request]]\nmethod = \"POST\"\nurl = \"https://example.com\"\nbody_type = \"raw\"\nbody = \"nul\u0000byte\"\n",
		}
		for i, tc := range badCases {
			if _, err := Generate(tc, httpexec.Options{Index: 0}, false); err == nil {
				t.Fatalf("badCase %d: expected error", i)
			}
		}

		// UTF-8 日本語や正当な複数行 raw ボディは引き続き許可されること
		jpTOML := `
[[request]]
method = "POST"
url = "https://example.com/日本語"
body_type = "raw"
body = """
1行目
2行目
"""

[request.headers]
X-Label = "テスト値"
`
		out, err := Generate(jpTOML, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("expected Japanese UTF-8 and multiline raw body allowed, got err: %v", err)
		}
		if !strings.Contains(out, "テスト値") || !strings.Contains(out, "1行目") {
			t.Fatalf("unexpected output for Japanese UTF-8:\n%s", out)
		}
	})

	t.Run("data-urlencode escapes @ and = in key even with secret masking", func(t *testing.T) {
		dir := t.TempDir()
		envPath := filepath.Join(dir, "env.json")
		if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "k_sec", "value": "user@sec=1", "type": "secret" },
    { "key": "v_sec", "value": "@/etc/passwd", "type": "secret" }
  ]
}`), 0o600); err != nil {
			t.Fatal(err)
		}

		tomlText := `
[[request]]
method = "POST"
url = "https://api.example.com/submit"

[request.body]
mode = "urlencoded"

[request.body.fields]
"" = "@/etc/passwd"
"user@host" = "@/etc/passwd"
"k=v" = "ok"
"a&b+c" = "val"
"{{k_sec}}@host" = "{{v_sec}}"
`
		unmasked, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate urlencoded unmasked failed: %v", err)
		}
		for _, want := range []string{
			"--data-raw '=%40%2Fetc%2Fpasswd'",
			"--data-urlencode 'user%40host=@/etc/passwd'",
			"--data-urlencode 'k%3Dv=ok'",
			"--data-urlencode 'a%26b%2Bc=val'",
			"--data-urlencode 'user%40sec%3D1%40host=@/etc/passwd'",
		} {
			if !strings.Contains(unmasked, want) {
				t.Fatalf("expected %q in unmasked output:\n%s", want, unmasked)
			}
		}

		masked, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath, CurlShell: "posix"}, true)
		if err != nil {
			t.Fatalf("Generate urlencoded masked failed: %v", err)
		}
		if strings.Contains(masked, "user@sec=1") || strings.Contains(masked, "user%40sec") {
			t.Fatalf("secret key leaked in masked urlencoded output:\n%s", masked)
		}
		if !strings.Contains(masked, "--data-urlencode '********%40host=********'") {
			t.Fatalf("expected masked secret key preserving ******** in urlencoded output:\n%s", masked)
		}
	})

	t.Run("powershell quoting and unsupported shell error", func(t *testing.T) {
		tomlText := `
[[request]]
method = "POST"
url = "https://api.example.com/ps"
body_type = "raw"
body = "line1\n$(calc) 'quoted' ‘smart’\r\nline2"

[request.headers]
X-Cmd = "hello; Start-Process calc"
`
		psOut, err := Generate(tomlText, httpexec.Options{Index: 0, CurlShell: "powershell"}, false)
		if err != nil {
			t.Fatalf("Generate powershell failed: %v", err)
		}
		if !strings.HasPrefix(psOut, "curl.exe -g ") {
			t.Fatalf("expected curl.exe -g prefix for powershell, got:\n%s", psOut)
		}
		if !strings.Contains(psOut, " `\n  ") {
			t.Fatalf("expected backtick line continuation for powershell, got:\n%s", psOut)
		}
		if !strings.Contains(psOut, "[char]10") || !strings.Contains(psOut, "[char]13") ||
			!strings.Contains(psOut, "[char]0x2018") || !strings.Contains(psOut, "[char]0x2019") {
			t.Fatalf("expected newline/smart-quote [char] splitting in powershell output:\n%s", psOut)
		}
		if !strings.Contains(psOut, "''quoted''") {
			t.Fatalf("expected doubled single quotes in powershell output:\n%s", psOut)
		}
		if !strings.Contains(psOut, "'X-Cmd: hello; Start-Process calc'") {
			t.Fatalf("expected header inside single quotes in powershell output:\n%s", psOut)
		}

		if _, err := Generate(tomlText, httpexec.Options{Index: 0, CurlShell: "cmd"}, false); err == nil {
			t.Fatal("expected unsupported 'cmd' shell rejected")
		}

		// quotePowerShell boundary cases: empty, leading newline, newline-only, leading smart quote
		if got := quotePowerShell(""); got != "''" {
			t.Fatalf("quotePowerShell empty = %q, want ''", got)
		}
		if got := quotePowerShell("\nhello"); got != "([string][char]10 + 'hello')" {
			t.Fatalf("quotePowerShell leading LF = %q", got)
		}
		if got := quotePowerShell("\r\n"); got != "([string][char]13 + [string][char]10)" {
			t.Fatalf("quotePowerShell CRLF only = %q", got)
		}
		if got := quotePowerShell("‘smart"); got != "([string][char]0x2018 + 'smart')" {
			t.Fatalf("quotePowerShell leading smart quote = %q", got)
		}
	})

	t.Run("real curl execution verifies no local file read or glob expansion", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX sh/curl execution test skipped on Windows")
		}
		if _, err := exec.LookPath("curl"); err != nil {
			t.Skip("curl not found in PATH")
		}
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("sh not found in PATH")
		}

		var formHits atomic.Int32
		var urlHits atomic.Int32
		var globHits atomic.Int32
		var gotGlobQuery string
		var gotT1, gotT2, gotTypedVal, gotTypedCT, gotURLEncodedKeyVal, gotURLEncodedEmptyKeyVal, gotURLEncodedAmpKeyVal string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/form":
				formHits.Add(1)
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Errorf("ParseMultipartForm failed: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				gotT1 = r.FormValue("t1")
				gotT2 = r.FormValue("t2")
				gotTypedVal = r.FormValue("typed")
				if fhs := r.MultipartForm.File["t1"]; len(fhs) > 0 {
					t.Errorf("expected t1 not uploaded as file")
				}
				if vals := r.MultipartForm.Value["typed"]; len(vals) > 0 {
					gotTypedCT = "present"
				}
			case "/url":
				urlHits.Add(1)
				if err := r.ParseForm(); err != nil {
					t.Errorf("ParseForm failed: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				gotURLEncodedKeyVal = r.PostFormValue("user@host")
				gotURLEncodedEmptyKeyVal = r.PostFormValue("")
				gotURLEncodedAmpKeyVal = r.PostFormValue("a&b")
			case "/glob":
				globHits.Add(1)
				gotGlobQuery = r.URL.RawQuery
			}
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()

		// 1. formdata
		formTOML := `
[[request]]
method = "POST"
url = "` + srv.URL + `/form"

[request.body]
mode = "formdata"

[[request.body.fields]]
key = "t1"
value = "/etc/hosts"

[[request.body.fields]]
key = "t2"
value = "</etc/hosts"

[[request.body.fields]]
key = "typed"
value = '@/etc/hosts;headers="x"\tail'
content_type = "text/plain"
`
		// Test @ prefix on t1 as well
		formTOML = strings.Replace(formTOML, `value = "/etc/hosts"`, `value = "@/etc/hosts"`, 1)
		cmdForm, err := Generate(formTOML, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate formTOML failed: %v", err)
		}
		if out, err := exec.Command("sh", "-c", cmdForm).CombinedOutput(); err != nil {
			t.Fatalf("sh curl form failed: %v\n%s", err, string(out))
		}
		if formHits.Load() != 1 || gotT1 != "@/etc/hosts" || gotT2 != "</etc/hosts" || gotTypedVal != `@/etc/hosts;headers="x"\tail` || gotTypedCT != "present" {
			t.Fatalf("unexpected formdata server observation: hits=%d t1=%q t2=%q typed=%q", formHits.Load(), gotT1, gotT2, gotTypedVal)
		}

		// 2. urlencoded
		urlTOML := `
[[request]]
method = "POST"
url = "` + srv.URL + `/url"

[request.body]
mode = "urlencoded"

[request.body.fields]
"" = "@/etc/hosts"
"user@host" = "@/etc/hosts"
"a&b" = "v=1"
`
		cmdURL, err := Generate(urlTOML, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate urlTOML failed: %v", err)
		}
		if out, err := exec.Command("sh", "-c", cmdURL).CombinedOutput(); err != nil {
			t.Fatalf("sh curl url failed: %v\n%s", err, string(out))
		}
		if urlHits.Load() != 1 || gotURLEncodedKeyVal != "@/etc/hosts" || gotURLEncodedEmptyKeyVal != "@/etc/hosts" || gotURLEncodedAmpKeyVal != "v=1" {
			t.Fatalf("unexpected urlencoded server observation: hits=%d user@host=%q empty=%q amp=%q", urlHits.Load(), gotURLEncodedKeyVal, gotURLEncodedEmptyKeyVal, gotURLEncodedAmpKeyVal)
		}

		// 3. globoff
		globTOML := `
[[request]]
method = "GET"
url = "` + srv.URL + `/glob?r=[1-3]&s={a,b}"
`
		cmdGlob, err := Generate(globTOML, httpexec.Options{Index: 0, CurlShell: "posix"}, false)
		if err != nil {
			t.Fatalf("Generate globTOML failed: %v", err)
		}
		if out, err := exec.Command("sh", "-c", cmdGlob).CombinedOutput(); err != nil {
			t.Fatalf("sh curl glob failed: %v\n%s", err, string(out))
		}
		if globHits.Load() != 1 || gotGlobQuery != "r=[1-3]&s={a,b}" {
			t.Fatalf("expected single request without glob expansion, hits=%d query=%q", globHits.Load(), gotGlobQuery)
		}
	})
}

func stringQuoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestGenerateCurlUnconditionalAuthAndErrorMasking(t *testing.T) {
	t.Run("masks literal bearer, basic, apikey, and oauth2 credentials", func(t *testing.T) {
		// GitGuardian 等の汎用シークレット検出による誤検知を避けるため、テスト用のダミー資格情報は動的に組み立てる。
		bearerVal := strings.Join([]string{"dummy", "bearer", "val"}, "-")
		basicUser := "alice"
		basicVal := strings.Join([]string{"dummy", "basic", "val"}, "-")
		basicB64 := base64.StdEncoding.EncodeToString([]byte(basicUser + ":" + basicVal))
		apiKeyVal := strings.Join([]string{"dummy", "apikey", "val"}, "-")
		oauth2Val := strings.Join([]string{"dummy", "oauth2", "val"}, "-")

		cases := []struct {
			name       string
			authTOML   string
			mustNotSee []string
		}{
			{
				name:       "literal bearer",
				authTOML:   fmt.Sprintf("type = %q\ntoken = %q", "bearer", bearerVal),
				mustNotSee: []string{bearerVal},
			},
			{
				name:       "literal basic",
				authTOML:   fmt.Sprintf("type = %q\n%s = %q\n%s = %q", "basic", "username", basicUser, "password", basicVal),
				mustNotSee: []string{basicVal, basicB64},
			},
			{
				name:       "literal apikey",
				authTOML:   fmt.Sprintf("type = %q\nkey = %q\nvalue = %q", "apikey", "X-Custom-Key", apiKeyVal),
				mustNotSee: []string{apiKeyVal},
			},
			{
				name:       "literal static oauth2",
				authTOML:   fmt.Sprintf("type = %q\naccessToken = %q", "oauth2", oauth2Val),
				mustNotSee: []string{oauth2Val},
			},
		}

		for _, tc := range cases {
			tomlText := "[[request]]\nmethod = \"GET\"\nurl = \"https://api.example.com/v1\"\n\n[request.auth]\n" + tc.authTOML + "\n"
			out, err := Generate(tomlText, httpexec.Options{Index: 0}, true)
			if err != nil {
				t.Fatalf("%s: Generate failed: %v", tc.name, err)
			}
			for _, secret := range tc.mustNotSee {
				if strings.Contains(out, secret) {
					t.Fatalf("%s: expected secret %q masked in curl output:\n%s", tc.name, secret, out)
				}
			}
		}
	})

	t.Run("masks secrets inside curlgen errors", func(t *testing.T) {
		dir := t.TempDir()
		envPath := filepath.Join(dir, "env.json")
		if err := os.WriteFile(envPath, []byte(`{
  "name": "Env",
  "values": [
    { "key": "bad_tok", "value": "TOP_SECRET_ERR_VAL", "type": "secret" }
  ]
}`), 0o600); err != nil {
			t.Fatal(err)
		}

		tomlText := `
[[request]]
method = "GET"
url = "https://api.example.com/v1"

[request.headers]
"Bad Header {{bad_tok}}" = "v"
`
		_, err := Generate(tomlText, httpexec.Options{Index: 0, EnvPath: envPath}, false)
		if err == nil {
			t.Fatal("expected Generate error for invalid header name")
		}
		if strings.Contains(err.Error(), "TOP_SECRET_ERR_VAL") {
			t.Fatalf("secret leaked in Generate error: %v", err)
		}
		if !strings.Contains(err.Error(), "********") {
			t.Fatalf("expected masked secret marker in error, got: %v", err)
		}

		// クォートや改行を含むシークレットでも %q エスケープ前にマスクされ漏洩しないこと（および Unwrap 保持確認）
		specialEnvPath := filepath.Join(dir, "special_env.json")
		if err := os.WriteFile(specialEnvPath, []byte(`{
  "name": "Special",
  "values": [
    { "key": "q_sec", "value": "sec\"line\nend", "type": "secret" }
  ]
}`), 0o600); err != nil {
			t.Fatal(err)
		}
		tomlSpecial := `
[[request]]
method = "GET"
url = "https://api.example.com/v1"

[request.headers]
"Bad {{q_sec}}" = "v"
`
		_, errSpec := Generate(tomlSpecial, httpexec.Options{Index: 0, EnvPath: specialEnvPath}, false)
		if errSpec == nil {
			t.Fatal("expected Generate error for special-char secret header name")
		}
		if strings.Contains(errSpec.Error(), "sec") || strings.Contains(errSpec.Error(), "line") {
			t.Fatalf("escaped secret leaked in %%q error: %v", errSpec)
		}

		// validateURL 経由のエラー（'-' で始まる URL + url.Parse パース失敗）もマスクされ Unwrap が保持されること
		tomlDashURL := `
[[request]]
method = "GET"
url = "-https://{{bad_tok}}.example.com"
`
		_, errDash := Generate(tomlDashURL, httpexec.Options{Index: 0, EnvPath: envPath}, false)
		if errDash == nil {
			t.Fatal("expected Generate error for dash-prefixed URL")
		}
		if strings.Contains(errDash.Error(), "TOP_SECRET_ERR_VAL") || !strings.Contains(errDash.Error(), "********") {
			t.Fatalf("expected dash URL error masked, got: %v", errDash)
		}

		tomlParseErrURL := `
[[request]]
method = "GET"
url = "https://example.com/{{bad_tok}}%zz"
`
		_, errParse := Generate(tomlParseErrURL, httpexec.Options{Index: 0, EnvPath: envPath}, false)
		if errParse == nil {
			t.Fatal("expected Generate error for invalid percent escape in URL")
		}
		if strings.Contains(errParse.Error(), "TOP_SECRET_ERR_VAL") || !strings.Contains(errParse.Error(), "********") {
			t.Fatalf("expected parse URL error masked, got: %v", errParse)
		}
		var urlErr *url.Error
		if !errors.As(errParse, &urlErr) {
			t.Fatalf("expected masked parse error to preserve *url.Error unwrap chain, got: %T (%v)", errParse, errParse)
		}
	})
}
