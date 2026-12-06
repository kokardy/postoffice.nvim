package curlgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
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
}
