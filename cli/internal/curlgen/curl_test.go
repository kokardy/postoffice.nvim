package curlgen

import (
	"os"
	"path/filepath"
	"strings"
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
