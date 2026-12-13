package curlgen

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
		Index:   0,
		EnvPath: envPath,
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
		Index:   0,
		EnvPath: envPath,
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
		tomlAbs := `
[[request]]
method = "POST"
url = "https://api.example.com/upload"

[request.body]
mode = "file"
src = "/nonexistent/path/to/huge-file.bin"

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
		if !strings.Contains(outAllowed, "--data-binary '@/nonexistent/path/to/huge-file.bin'") {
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
		outOAuth1, err := Generate(oauth1TOML, httpexec.Options{Index: 0, EnvPath: envPath}, true)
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
		outAWS, err := Generate(awsFormTOML, httpexec.Options{Index: 0, EnvPath: envPath}, true)
		if err != nil {
			t.Fatalf("Generate awsv4 formdata failed: %v", err)
		}
		if !strings.Contains(outAWS, "-H 'Content-Type: multipart/form-data; boundary=") ||
			!strings.Contains(outAWS, "--data-binary '") ||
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
