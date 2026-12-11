package curlgen_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/curlgen"
	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"pgregory.net/rapid"
)

const (
	curlBearerSec = "curl-bearer-secret-1111"
	curlBasicPass = "curl-basic-pass-2222"
	curlAPIKeySec = "curl-apikey-secret-3333"
	curlAWSKeySec = "curl-aws-secret-4444"
	curlOAuthSec  = "curl-oauth2-secret-5555"
	curlHdrSec    = "curl-header-secret-6666"
	curlQuerySec  = "curl-query-secret-7777"
	curlBodySec   = "curl-body-secret-8888"
)

func TestCurlGenerateSecretMasking_MBT(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env.postman_environment.json")
	envJSON := fmt.Sprintf(`{
  "name": "Curl MBT Env",
  "values": [
    { "key": "bearer_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "basic_pass", "value": %q, "type": "secret", "enabled": true },
    { "key": "apikey_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "aws_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "oauth_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "hdr_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "query_sec", "value": %q, "type": "secret", "enabled": true },
    { "key": "body_sec", "value": %q, "type": "secret", "enabled": true }
  ]
}
`, curlBearerSec, curlBasicPass, curlAPIKeySec, curlAWSKeySec, curlOAuthSec, curlHdrSec, curlQuerySec, curlBodySec)
	if err := os.WriteFile(envPath, []byte(envJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	basicCred := base64.StdEncoding.EncodeToString([]byte("alice:" + curlBasicPass))
	allSecrets := []string{
		curlBearerSec,
		curlBasicPass,
		curlAPIKeySec,
		curlAWSKeySec,
		curlOAuthSec,
		curlHdrSec,
		curlQuerySec,
		curlBodySec,
		basicCred,
	}

	rapid.Check(t, func(t *rapid.T) {
		authKind := rapid.SampledFrom([]string{
			"bearer",
			"basic",
			"apikey_header",
			"apikey_query",
			"awsv4",
			"oauth2_header",
			"oauth2_query",
		}).Draw(t, "authKind")
		bodyKind := rapid.SampledFrom([]string{
			"none",
			"raw",
			"urlencoded",
			"formdata",
		}).Draw(t, "bodyKind")
		useHdrSecret := rapid.Bool().Draw(t, "useHdrSecret")
		useQuerySecret := rapid.Bool().Draw(t, "useQuerySecret")
		method := rapid.SampledFrom([]string{"GET", "POST", "PUT"}).Draw(t, "method")

		var b strings.Builder
		b.WriteString("[[request]]\n")
		b.WriteString(fmt.Sprintf("method = %q\n", method))
		b.WriteString("url = \"https://api.example.com/v1/items\"\n")
		if bodyKind == "raw" {
			b.WriteString("body_type = \"json\"\n")
			b.WriteString("body = '{\"token\":\"{{body_sec}}\"}'\n")
		}

		b.WriteString("\n[request.headers]\n")
		b.WriteString("X-Client = \"postoffice\"\n")
		if useHdrSecret {
			b.WriteString("X-Secret-Token = \"{{hdr_sec}}\"\n")
		}

		if useQuerySecret {
			b.WriteString("\n[request.query]\n")
			b.WriteString("q_token = \"{{query_sec}}\"\n")
		}

		b.WriteString("\n[request.auth]\n")
		switch authKind {
		case "bearer":
			b.WriteString("type = \"bearer\"\ntoken = \"{{bearer_sec}}\"\n")
		case "basic":
			b.WriteString("type = \"basic\"\nusername = \"alice\"\npassword = \"{{basic_pass}}\"\n")
		case "apikey_header":
			b.WriteString("type = \"apikey\"\nkey = \"X-API-Key\"\nvalue = \"{{apikey_sec}}\"\nin = \"header\"\n")
		case "apikey_query":
			b.WriteString("type = \"apikey\"\nkey = \"api_key\"\nvalue = \"{{apikey_sec}}\"\nin = \"query\"\n")
		case "awsv4":
			b.WriteString("type = \"awsv4\"\naccessKey = \"AKIA123\"\nsecretKey = \"{{aws_sec}}\"\nregion = \"us-east-1\"\nservice = \"s3\"\n")
		case "oauth2_header":
			b.WriteString("type = \"oauth2\"\naccessToken = \"{{oauth_sec}}\"\naddTokenTo = \"header\"\n")
		case "oauth2_query":
			b.WriteString("type = \"oauth2\"\naccessToken = \"{{oauth_sec}}\"\naddTokenTo = \"query\"\n")
		}

		switch bodyKind {
		case "urlencoded":
			b.WriteString("\n[request.body]\nmode = \"urlencoded\"\n\n[request.body.fields]\nsecret_field = \"{{body_sec}}\"\nplain = \"ok\"\n")
		case "formdata":
			b.WriteString("\n[request.body]\nmode = \"formdata\"\n\n[[request.body.fields]]\nkey = \"secret_field\"\nvalue = \"{{body_sec}}\"\n")
		}

		tomlText := b.String()
		opts := httpexec.Options{
			Index:   0,
			EnvPath: envPath,
		}

		unmasked, err := curlgen.Generate(tomlText, opts, false)
		if err != nil {
			t.Fatalf("Generate(maskSecrets=false) failed: %v\nTOML:\n%s", err, tomlText)
		}
		if !strings.HasPrefix(unmasked, "curl") {
			t.Fatalf("unmasked command must start with 'curl': %s", unmasked)
		}

		masked, err := curlgen.Generate(tomlText, opts, true)
		if err != nil {
			t.Fatalf("Generate(maskSecrets=true) failed: %v\nTOML:\n%s", err, tomlText)
		}
		if !strings.HasPrefix(masked, "curl") {
			t.Fatalf("masked command must start with 'curl': %s", masked)
		}
		if !strings.Contains(masked, "********") {
			t.Fatalf("expected '********' in masked curl command:\n%s", masked)
		}
		for _, sec := range allSecrets {
			if strings.Contains(masked, sec) {
				t.Fatalf("masked curl leaked secret %q:\n%s", sec, masked)
			}
		}
	})
}
