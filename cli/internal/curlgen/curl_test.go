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
