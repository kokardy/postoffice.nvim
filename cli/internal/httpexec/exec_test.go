package httpexec

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
