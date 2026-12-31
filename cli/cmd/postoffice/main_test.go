package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var testBinaryPath string

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "postoffice-cli-test-*")
	if err != nil {
		panic(err)
	}
	binName := "postoffice"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(tmpDir, binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmpDir)
		panic("failed to build test binary: " + err.Error() + "\n" + string(out))
	}
	testBinaryPath = binPath

	code := m.Run()
	_ = os.RemoveAll(tmpDir)
	os.Exit(code)
}

type parsedCLIError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func runCLI(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(testBinaryPath, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to run CLI: %v", err)
		}
	}
	return stdout.String(), stderr.String(), exitCode
}

func assertErrorJSON(t *testing.T, stderr string, wantCode string) {
	t.Helper()
	var payload parsedCLIError
	if err := json.Unmarshal([]byte(stderr), &payload); err != nil {
		t.Fatalf("expected valid error JSON on stderr, got %q (err: %v)", stderr, err)
	}
	if payload.Error.Code != wantCode {
		t.Fatalf("error.code = %q, want %q (stderr: %q)", payload.Error.Code, wantCode, stderr)
	}
	if payload.Error.Message == "" {
		t.Fatalf("expected non-empty error.message, got empty (stderr: %q)", stderr)
	}
}

func TestCLIArgsErrors(t *testing.T) {
	_, stderr, code := runCLI(t, "")
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	assertErrorJSON(t, stderr, "INVALID_ARGS")

	_, stderr, code = runCLI(t, "", "unknown-cmd")
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	assertErrorJSON(t, stderr, "UNKNOWN_COMMAND")
}

func TestCLIConvert(t *testing.T) {
	testdataCol := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")

	t.Run("argument errors", func(t *testing.T) {
		cases := []struct {
			args     []string
			wantCode string
		}{
			{[]string{"convert"}, "INVALID_ARGS"},
			{[]string{"convert", "json-to-toml"}, "INVALID_ARGS"},
			{[]string{"convert", "json-to-toml", "--unknown-flag"}, "INVALID_ARGS"},
			{[]string{"convert", "yaml", "--source", testdataCol}, "UNKNOWN_COMMAND"},
		}
		for _, tc := range cases {
			_, stderr, code := runCLI(t, "", tc.args...)
			if code != 1 {
				t.Fatalf("args %v: exit code = %d, want 1", tc.args, code)
			}
			assertErrorJSON(t, stderr, tc.wantCode)
		}
	})

	t.Run("json-to-toml and toml-to-json round trip", func(t *testing.T) {
		tomlOut, stderr, code := runCLI(t, "", "convert", "json-to-toml", "--source", testdataCol)
		if code != 0 {
			t.Fatalf("json-to-toml failed (code=%d): %s", code, stderr)
		}
		if !strings.Contains(tomlOut, "[collection]") || !strings.Contains(tomlOut, "[[request]]") {
			t.Fatalf("unexpected TOML output:\n%s", tomlOut)
		}

		editedTOML := strings.Replace(tomlOut, `name = "Httpbin Test Collection"`, `name = "Edited Collection"`, 1)
		jsonOut, stderr, code := runCLI(t, editedTOML, "convert", "toml-to-json", "--source", testdataCol)
		if code != 0 {
			t.Fatalf("toml-to-json failed (code=%d): %s", code, stderr)
		}

		var merged map[string]any
		if err := json.Unmarshal([]byte(jsonOut), &merged); err != nil {
			t.Fatalf("merged JSON invalid: %v\n%s", err, jsonOut)
		}
		info, ok := merged["info"].(map[string]any)
		if !ok || info["name"] != "Edited Collection" {
			t.Fatalf("expected updated collection name, got %v", merged["info"])
		}
		if _, hasEvent := merged["event"]; !hasEvent {
			t.Fatal("expected collection event preserved after toml-to-json")
		}
	})

	t.Run("convert failure cases", func(t *testing.T) {
		_, stderr, code := runCLI(t, "", "convert", "json-to-toml", "--source", filepath.Join(t.TempDir(), "missing.json"))
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "CONVERT_ERROR")

		_, stderr, code = runCLI(t, "[[[broken toml", "convert", "toml-to-json", "--source", testdataCol)
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "CONVERT_ERROR")
	})

	t.Run("standalone toml-to-json stdin to stdout", func(t *testing.T) {
		tomlBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "standalone.toml"))
		if err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runCLI(t, string(tomlBytes), "convert", "toml-to-json")
		if code != 0 {
			t.Fatalf("standalone toml-to-json failed (code=%d): %s", code, stderr)
		}
		var col map[string]any
		if err := json.Unmarshal([]byte(stdout), &col); err != nil {
			t.Fatalf("invalid JSON stdout: %v\n%s", err, stdout)
		}
		info := col["info"].(map[string]any)
		if info["name"] != "Standalone Test Requests" {
			t.Fatalf("info.name = %v, want Standalone Test Requests", info["name"])
		}
		if _, hasID := info["_postman_id"]; hasID {
			t.Fatalf("unexpected _postman_id in standalone output: %v", info)
		}

		// No name in TOML, no flags -> "Untitled Collection"
		noNameOut, stderr, code := runCLI(t, "[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n", "convert", "toml-to-json")
		if code != 0 {
			t.Fatalf("untitled toml-to-json failed (code=%d): %s", code, stderr)
		}
		var untitled map[string]any
		if err := json.Unmarshal([]byte(noNameOut), &untitled); err != nil {
			t.Fatal(err)
		}
		if untitled["info"].(map[string]any)["name"] != "Untitled Collection" {
			t.Fatalf("expected Untitled Collection, got %v", untitled["info"])
		}
	})

	t.Run("input output force name and fallback stem", func(t *testing.T) {
		dir := t.TempDir()
		unnamedTOML := "[[request]]\nmethod = \"GET\"\nurl = \"https://example.com/ping\"\n"
		inputPath := filepath.Join(dir, "my-api.toml")
		if err := os.WriteFile(inputPath, []byte(unnamedTOML), 0o644); err != nil {
			t.Fatal(err)
		}

		// --input stem fallback
		outPath := filepath.Join(dir, "exported.postman_collection.json")
		stdout, stderr, code := runCLI(t, "", "convert", "toml-to-json", "--input", inputPath, "--output", outPath)
		if code != 0 {
			t.Fatalf("toml-to-json --input --output failed (code=%d): %s", code, stderr)
		}
		if stdout != "" {
			t.Fatalf("expected empty stdout when --output is set, got %q", stdout)
		}
		data, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		var col map[string]any
		if err := json.Unmarshal(data, &col); err != nil {
			t.Fatal(err)
		}
		if col["info"].(map[string]any)["name"] != "my-api" {
			t.Fatalf("expected fallback name my-api from --input, got %v", col["info"])
		}

		// --force false refuses to overwrite existing file and preserves content
		origContent := `{"keep":true}`
		if err := os.WriteFile(outPath, []byte(origContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outPath, 0o600); err != nil {
			t.Fatal(err)
		}
		_, stderr, code = runCLI(t, unnamedTOML, "convert", "toml-to-json", "--output", outPath)
		if code != 1 {
			t.Fatalf("expected exit code 1 for existing file without --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "FILE_EXISTS")
		afterBytes, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBytes) != origContent {
			t.Fatalf("existing file was modified without --force: %q", string(afterBytes))
		}

		// --force true overwrites, preserves file mode, and uses --output stem (.postman_collection.json stripped)
		_, stderr, code = runCLI(t, unnamedTOML, "convert", "toml-to-json", "--output", outPath, "--force")
		if code != 0 {
			t.Fatalf("toml-to-json --force failed (code=%d): %s", code, stderr)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(outPath)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("expected preserved perm 0600, got %o", fi.Mode().Perm())
			}
		}
		overwrittenBytes, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		var overwritten map[string]any
		if err := json.Unmarshal(overwrittenBytes, &overwritten); err != nil {
			t.Fatal(err)
		}
		if overwritten["info"].(map[string]any)["name"] != "exported" {
			t.Fatalf("expected fallback name exported from --output, got %v", overwritten["info"])
		}

		// --name overrides fallback stem
		namedOut := filepath.Join(dir, "other.json")
		_, stderr, code = runCLI(t, "", "convert", "toml-to-json", "--input", inputPath, "--output", namedOut, "--name", "Custom Override")
		if code != 0 {
			t.Fatalf("toml-to-json --name failed (code=%d): %s", code, stderr)
		}
		namedBytes, err := os.ReadFile(namedOut)
		if err != nil {
			t.Fatal(err)
		}
		var namedCol map[string]any
		if err := json.Unmarshal(namedBytes, &namedCol); err != nil {
			t.Fatal(err)
		}
		if namedCol["info"].(map[string]any)["name"] != "Custom Override" {
			t.Fatalf("expected Custom Override, got %v", namedCol["info"])
		}

		// --source + --output Save As merge
		tomlOut, stderr, code := runCLI(t, "", "convert", "json-to-toml", "--source", testdataCol)
		if code != 0 {
			t.Fatalf("json-to-toml failed: %s", stderr)
		}
		saveAsPath := filepath.Join(dir, "save-as.postman_collection.json")
		editedTOML := strings.Replace(tomlOut, `name = "Httpbin Test Collection"`, `name = "Save As Copy"`, 1)
		_, stderr, code = runCLI(t, editedTOML, "convert", "toml-to-json", "--source", testdataCol, "--output", saveAsPath)
		if code != 0 {
			t.Fatalf("toml-to-json Save As failed (code=%d): %s", code, stderr)
		}
		saveAsBytes, err := os.ReadFile(saveAsPath)
		if err != nil {
			t.Fatal(err)
		}
		var saveAsCol map[string]any
		if err := json.Unmarshal(saveAsBytes, &saveAsCol); err != nil {
			t.Fatal(err)
		}
		if saveAsCol["info"].(map[string]any)["name"] != "Save As Copy" {
			t.Fatalf("expected Save As Copy, got %v", saveAsCol["info"])
		}
		if _, hasEvent := saveAsCol["event"]; !hasEvent {
			t.Fatal("expected collection event preserved in Save As output")
		}
	})

	t.Run("output error cases", func(t *testing.T) {
		dir := t.TempDir()
		minimalTOML := "[[request]]\nmethod = \"GET\"\nurl = \"https://example.com\"\n"

		// missing parent directory
		missingParentOut := filepath.Join(dir, "no-such-dir", "out.json")
		_, stderr, code := runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", missingParentOut)
		if code != 1 {
			t.Fatalf("expected exit code 1 for missing parent dir, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "WRITE_ERROR")

		// directory target with --force
		targetDir := filepath.Join(dir, "existing-dir")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", targetDir, "--force")
		if code != 1 {
			t.Fatalf("expected exit code 1 for directory target with --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "WRITE_ERROR")

		// directory target without --force
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", targetDir)
		if code != 1 {
			t.Fatalf("expected exit code 1 for directory target without --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "FILE_EXISTS")

		// missing --input file
		_, stderr, code = runCLI(t, "", "convert", "toml-to-json", "--input", filepath.Join(dir, "missing.toml"))
		if code != 1 {
			t.Fatalf("expected exit code 1 for missing --input, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "READ_ERROR")

		// empty TOML produces valid v2.1.0 collection with Untitled Collection
		emptyOut, stderr, code := runCLI(t, "", "convert", "toml-to-json")
		if code != 0 {
			t.Fatalf("empty toml-to-json failed (code=%d): %s", code, stderr)
		}
		var emptyCol map[string]any
		if err := json.Unmarshal([]byte(emptyOut), &emptyCol); err != nil {
			t.Fatalf("empty TOML output invalid JSON: %v", err)
		}
		if emptyCol["info"].(map[string]any)["name"] != "Untitled Collection" {
			t.Fatalf("expected Untitled Collection, got %v", emptyCol["info"])
		}
		if items, ok := emptyCol["item"].([]any); !ok || len(items) != 0 {
			t.Fatalf("expected empty item array, got %v", emptyCol["item"])
		}

		// dot-stem output names fall back to Untitled Collection
		if got := resolveCollectionDefaultName("", "", "..json", ""); got != "Untitled Collection" {
			t.Fatalf("resolveCollectionDefaultName(..json) = %q, want Untitled Collection", got)
		}
		if got := resolveCollectionDefaultName("", "", "...postman_collection.json", ""); got != "Untitled Collection" {
			t.Fatalf("resolveCollectionDefaultName(...postman_collection.json) = %q, want Untitled Collection", got)
		}

		// readLimited distinguishes input file from stdin
		if _, err := readLimited(strings.NewReader("12345"), 4, "input file"); err == nil || !strings.Contains(err.Error(), "input file") {
			t.Fatalf("expected input file error message, got %v", err)
		}

		// symlink handling
		symTarget := filepath.Join(dir, "sym-target.json")
		if err := os.WriteFile(symTarget, []byte(`{"orig":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		validLink := filepath.Join(dir, "valid-link.json")
		if err := os.Symlink(symTarget, validLink); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("skipping symlink test on Windows: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", validLink)
		if code != 1 {
			t.Fatalf("expected FILE_EXISTS for symlink without --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "FILE_EXISTS")
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", validLink, "--force")
		if code != 0 {
			t.Fatalf("expected --force to overwrite valid symlink target, got %d (stderr=%s)", code, stderr)
		}
		if linfo, err := os.Lstat(validLink); err != nil || linfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink to remain a symlink after --force, got %v / %v", linfo, err)
		}

		danglingLink := filepath.Join(dir, "dangling-link.json")
		if err := os.Symlink(filepath.Join(dir, "nonexistent.json"), danglingLink); err != nil {
			t.Fatalf("os.Symlink dangling failed: %v", err)
		}
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", danglingLink)
		if code != 1 {
			t.Fatalf("expected FILE_EXISTS for dangling symlink without --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "FILE_EXISTS")
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", danglingLink, "--force")
		if code != 1 {
			t.Fatalf("expected WRITE_ERROR for dangling symlink with --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "WRITE_ERROR")

		dirLink := filepath.Join(dir, "dir-link.json")
		if err := os.Symlink(targetDir, dirLink); err != nil {
			t.Fatalf("os.Symlink dir failed: %v", err)
		}
		_, stderr, code = runCLI(t, minimalTOML, "convert", "toml-to-json", "--output", dirLink, "--force")
		if code != 1 {
			t.Fatalf("expected WRITE_ERROR for symlink to directory with --force, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "WRITE_ERROR")
	})
}

func TestCLIRun(t *testing.T) {
	t.Run("argument errors", func(t *testing.T) {
		for _, args := range [][]string{
			{"run"},
			{"run", "--index", "-1"},
			{"run", "--unknown"},
		} {
			_, stderr, code := runCLI(t, "", args...)
			if code != 1 {
				t.Fatalf("args %v: exit code = %d, want 1", args, code)
			}
			assertErrorJSON(t, stderr, "INVALID_ARGS")
		}
	})

	t.Run("execute request against local httptest server", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer cli-secret-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("User-Agent") != "cli-test-agent" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path":  r.URL.Path,
				"query": r.URL.Query().Get("filter"),
			})
		}))
		defer srv.Close()

		dir := t.TempDir()
		envPath := filepath.Join(dir, "test.postman_environment.json")
		globalsPath := filepath.Join(dir, "test.postman_globals.json")

		if err := os.WriteFile(envPath, []byte(`{
  "name": "CLI Env",
  "values": [
    { "key": "base_url", "value": "`+srv.URL+`" },
    { "key": "api_token", "value": "cli-secret-token", "type": "secret" }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(globalsPath, []byte(`{
  "name": "CLI Globals",
  "values": [
    { "key": "ua", "value": "cli-test-agent" }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		tomlInput := `
[collection.auth]
type = "bearer"
token = "{{api_token}}"

[[request]]
name = "Get Item"
method = "GET"
url = "{{base_url}}/items/:id"

[request.path_variables]
id = "42"

[request.headers]
User-Agent = "{{ua}}"

[request.query]
filter = "open"
`
		stdout, stderr, code := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--env", envPath,
			"--globals", globalsPath,
			"--timeout", "5000",
		)
		if code != 0 {
			t.Fatalf("run failed (code=%d): %s", code, stderr)
		}

		var res struct {
			StatusCode int    `json:"status_code"`
			Body       string `json:"body"`
			Verbose    string `json:"verbose"`
			Request    struct {
				Method  string `json:"method"`
				URL     string `json:"url"`
				Headers []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"headers"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("invalid run JSON output: %v\n%s", err, stdout)
		}
		if res.StatusCode != 200 {
			t.Fatalf("status_code = %d, want 200 (body: %s)", res.StatusCode, res.Body)
		}
		if !strings.Contains(res.Body, `"/items/42"`) || !strings.Contains(res.Body, `"open"`) {
			t.Fatalf("unexpected response body:\n%s", res.Body)
		}
		if strings.Contains(stdout, "cli-secret-token") {
			t.Fatalf("secret leaked in stdout:\n%s", stdout)
		}
		if !strings.Contains(res.Verbose, "Bearer ********") {
			t.Fatalf("expected masked Authorization in verbose:\n%s", res.Verbose)
		}
	})

	t.Run("max-inline-body-bytes and response-body-dir flags", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("x", 100) + `"}`))
		}))
		defer srv.Close()

		outDir := filepath.Join(t.TempDir(), "bodies")
		tomlInput := "[[request]]\nname = \"FlagTest\"\nmethod = \"GET\"\nurl = \"" + srv.URL + "/big\"\n"

		stdout, stderr, code := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--max-inline-body-bytes", "32",
			"--response-body-dir", outDir,
		)
		if code != 0 {
			t.Fatalf("run failed (code=%d): %s", code, stderr)
		}
		var offloaded struct {
			Body     string `json:"body"`
			BodyFile string `json:"body_file"`
		}
		if err := json.Unmarshal([]byte(stdout), &offloaded); err != nil {
			t.Fatal(err)
		}
		if offloaded.Body != "" || offloaded.BodyFile == "" {
			t.Fatalf("expected offloaded response, got %+v", offloaded)
		}
		if filepath.Dir(offloaded.BodyFile) != outDir {
			t.Fatalf("expected file inside %q, got %q", outDir, offloaded.BodyFile)
		}

		stdout2, stderr2, code2 := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--max-inline-body-bytes", "0",
			"--response-body-dir", outDir,
		)
		if code2 != 0 {
			t.Fatalf("run unlimited failed (code=%d): %s", code2, stderr2)
		}
		var inlined struct {
			Body             string `json:"body"`
			BodyFile         string `json:"body_file"`
			VerboseBodyRange *struct {
				StartLine int `json:"start_line"`
				EndLine   int `json:"end_line"`
			} `json:"verbose_body_range"`
		}
		if err := json.Unmarshal([]byte(stdout2), &inlined); err != nil {
			t.Fatal(err)
		}
		if inlined.Body == "" || inlined.BodyFile != "" || inlined.VerboseBodyRange == nil {
			t.Fatalf("expected inline response when limit is 0, got %+v", inlined)
		}
	})

	t.Run("response-body-extra-extensions and cleanup flags", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>" + strings.Repeat("a", 64) + "</html>"))
		}))
		defer srv.Close()

		outDir := filepath.Join(t.TempDir(), "html-bodies")
		tomlInput := "[[request]]\nname = \"HtmlFlag\"\nmethod = \"GET\"\nurl = \"" + srv.URL + "/page\"\n"

		stdoutDefault, stderrDefault, codeDefault := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--max-inline-body-bytes", "16",
			"--response-body-dir", outDir,
		)
		if codeDefault != 0 {
			t.Fatalf("run default failed (code=%d): %s", codeDefault, stderrDefault)
		}
		var resDefault struct {
			BodyFile string `json:"body_file"`
		}
		if err := json.Unmarshal([]byte(stdoutDefault), &resDefault); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(resDefault.BodyFile, ".txt") {
			t.Fatalf("expected .txt fallback by default, got %q", resDefault.BodyFile)
		}

		stdoutExtra, stderrExtra, codeExtra := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--max-inline-body-bytes", "16",
			"--response-body-dir", outDir,
			"--response-body-cleanup",
			"--response-body-max-age-days", "7",
			"--response-body-max-files", "1",
			"--response-body-extra-extensions", ".html,.svg",
		)
		if codeExtra != 0 {
			t.Fatalf("run with extra extensions failed (code=%d): %s", codeExtra, stderrExtra)
		}
		var resExtra struct {
			BodyFile string `json:"body_file"`
		}
		if err := json.Unmarshal([]byte(stdoutExtra), &resExtra); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(resExtra.BodyFile, ".html") {
			t.Fatalf("expected .html with extra extensions, got %q", resExtra.BodyFile)
		}
		// max-files=1 により最初の .txt ファイルがクリーンアップされていること
		if _, err := os.Stat(resDefault.BodyFile); !os.IsNotExist(err) {
			t.Fatalf("expected previous file %q cleaned up with max-files=1", resDefault.BodyFile)
		}
	})

	t.Run("max-response-bytes flag aborts oversized response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("R", 4096)))
		}))
		defer srv.Close()

		outDir := filepath.Join(t.TempDir(), "limit-bodies")
		tomlInput := "[[request]]\nname = \"LimitFlag\"\nmethod = \"GET\"\nurl = \"" + srv.URL + "/over\"\n"

		_, stderr, code := runCLI(t, tomlInput, "run",
			"--index", "0",
			"--max-inline-body-bytes", "128",
			"--max-response-bytes", "1024",
			"--response-body-dir", outDir,
		)
		if code != 2 {
			t.Fatalf("expected exit code 2 on max-response-bytes exceeded, got %d (stderr=%s)", code, stderr)
		}
		assertErrorJSON(t, stderr, "EXEC_ERROR")
		if !strings.Contains(stderr, "maximum size limit") {
			t.Fatalf("expected size limit error message, got: %s", stderr)
		}
	})

	t.Run("readStdinLimited rejects input exceeding limit", func(t *testing.T) {
		okData, err := readStdinLimited(strings.NewReader("abc"), 3)
		if err != nil || string(okData) != "abc" {
			t.Fatalf("expected exact limit read succeed, got %q err=%v", string(okData), err)
		}
		if _, err := readStdinLimited(strings.NewReader("abcd"), 3); err == nil {
			t.Fatal("expected error when stdin exceeds limit")
		}
	})

	t.Run("disable-scripts and allow-external-files flags", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b := make([]byte, 1024)
			n, _ := r.Body.Read(b)
			_, _ = w.Write([]byte("body=" + string(b[:n]) + ",hdr=" + r.Header.Get("X-Pre")))
		}))
		defer srv.Close()

		outerDir := t.TempDir()
		baseDir := filepath.Join(outerDir, "work")
		if err := os.MkdirAll(baseDir, 0o700); err != nil {
			t.Fatal(err)
		}
		extFile := filepath.Join(outerDir, "ext.txt")
		if err := os.WriteFile(extFile, []byte("ext-data"), 0o600); err != nil {
			t.Fatal(err)
		}

		tomlScripted := `
[[request]]
method = "POST"
url = "` + srv.URL + `"

[request.body]
mode = "file"
src = "../ext.txt"

[request.scripts]
prerequest = '''
pm.request.headers.add({ key: "X-Pre", value: "ran" });
'''
`
		// allow-external-files なしではエラー
		_, stderr1, code1 := runCLI(t, tomlScripted, "run", "--index", "0", "--base-dir", baseDir, "--disable-scripts")
		if code1 != 2 || !strings.Contains(stderr1, "allow_external_files") {
			t.Fatalf("expected external file rejection, code=%d stderr=%s", code1, stderr1)
		}

		// allow-external-files + disable-scripts で実行するとボディ送信され、prerequest はスキップされる
		stdout2, stderr2, code2 := runCLI(t, tomlScripted, "run", "--index", "0", "--base-dir", baseDir, "--allow-external-files", "--disable-scripts")
		if code2 != 0 {
			t.Fatalf("expected success with flags, code=%d stderr=%s", code2, stderr2)
		}
		var res struct {
			Body     string   `json:"body"`
			Warnings []string `json:"warnings"`
		}
		if err := json.Unmarshal([]byte(stdout2), &res); err != nil {
			t.Fatal(err)
		}
		if res.Body != "body=ext-data,hdr=" {
			t.Fatalf("expected body=ext-data and empty hdr, got %q", res.Body)
		}
		if len(res.Warnings) == 0 {
			t.Fatalf("expected script skip warning, got none")
		}
	})

	t.Run("max-redirects flag", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/r1":
				http.Redirect(w, r, "/r2", http.StatusFound)
			case "/r2":
				http.Redirect(w, r, "/done", http.StatusFound)
			default:
				_, _ = w.Write([]byte("redirect-ok"))
			}
		}))
		defer srv.Close()

		tomlInput := "[[request]]\nmethod = \"GET\"\nurl = \"" + srv.URL + "/r1\"\n"

		_, stderr0, code0 := runCLI(t, tomlInput, "run", "--index", "0", "--max-redirects", "0")
		if code0 != 2 {
			t.Fatalf("expected exit code 2 when --max-redirects 0, got %d (stderr: %s)", code0, stderr0)
		}
		assertErrorJSON(t, stderr0, "EXEC_ERROR")

		_, stderrNeg, codeNeg := runCLI(t, tomlInput, "run", "--index", "0", "--max-redirects", "-1")
		if codeNeg != 2 {
			t.Fatalf("expected exit code 2 when --max-redirects -1, got %d (stderr: %s)", codeNeg, stderrNeg)
		}
		assertErrorJSON(t, stderrNeg, "EXEC_ERROR")

		stdout2, stderr2, code2 := runCLI(t, tomlInput, "run", "--index", "0", "--max-redirects", "2")
		if code2 != 0 {
			t.Fatalf("expected success with --max-redirects 2, got code=%d stderr=%s", code2, stderr2)
		}
		if !strings.Contains(stdout2, "redirect-ok") {
			t.Fatalf("unexpected body for --max-redirects 2:\n%s", stdout2)
		}

		stdout100, stderr100, code100 := runCLI(t, tomlInput, "run", "--index", "0", "--max-redirects", "100")
		if code100 != 0 {
			t.Fatalf("expected success with --max-redirects 100 (clamped to 50), got code=%d stderr=%s", code100, stderr100)
		}
		if !strings.Contains(stdout100, "hard limit (50)") {
			t.Fatalf("expected hard cap warning for --max-redirects 100:\n%s", stdout100)
		}
	})

	t.Run("execution errors", func(t *testing.T) {
		_, stderr, code := runCLI(t, "[[request]]\nurl = \"http://127.0.0.1:1\"", "run", "--index", "5")
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "EXEC_ERROR")

		_, stderr, code = runCLI(t, "invalid = [toml", "run", "--index", "0")
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "EXEC_ERROR")
	})
}

func TestCLICurl(t *testing.T) {
	t.Run("argument errors", func(t *testing.T) {
		for _, args := range [][]string{
			{"curl"},
			{"curl", "--index", "-1"},
			{"curl", "--unknown"},
		} {
			_, stderr, code := runCLI(t, "", args...)
			if code != 1 {
				t.Fatalf("args %v: exit code = %d, want 1", args, code)
			}
			assertErrorJSON(t, stderr, "INVALID_ARGS")
		}
	})

	t.Run("generate curl command with and without mask-secrets", func(t *testing.T) {
		dir := t.TempDir()
		envPath := filepath.Join(dir, "curl.postman_environment.json")
		if err := os.WriteFile(envPath, []byte(`{
  "name": "Curl Env",
  "values": [
    { "key": "api_token", "value": "curl-secret-val", "type": "secret" }
  ]
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		tomlInput := `
[collection.auth]
type = "bearer"
token = "{{api_token}}"

[[request]]
name = "Create User"
method = "POST"
url = "https://api.example.com/users"
body_type = "json"
body = '{"name":"alice"}'
`
		stdout, stderr, code := runCLI(t, tomlInput, "curl", "--index", "0", "--env", envPath)
		if code != 0 {
			t.Fatalf("curl failed (code=%d): %s", code, stderr)
		}
		if !strings.Contains(stdout, "curl") || !strings.Contains(stdout, "-X 'POST'") {
			t.Fatalf("unexpected curl output:\n%s", stdout)
		}
		if !strings.Contains(stdout, "Bearer curl-secret-val") {
			t.Fatalf("expected unmasked secret when --mask-secrets is omitted:\n%s", stdout)
		}

		maskedOut, stderr, code := runCLI(t, tomlInput, "curl", "--index", "0", "--env", envPath, "--mask-secrets", "--insecure")
		if code != 0 {
			t.Fatalf("curl --mask-secrets failed (code=%d): %s", code, stderr)
		}
		if !strings.Contains(maskedOut, "-k") {
			t.Fatalf("expected -k flag for --insecure:\n%s", maskedOut)
		}
		if strings.Contains(maskedOut, "curl-secret-val") || !strings.Contains(maskedOut, "Bearer ********") {
			t.Fatalf("expected masked secret in curl output:\n%s", maskedOut)
		}
	})

	t.Run("curl allow-side-effects flag", func(t *testing.T) {
		tomlInput := `
[[request]]
method = "GET"
url = "https://example.com/orig"

[request.scripts]
prerequest = '''
pm.request.url = "https://example.com/mutated";
'''
`
		outDefault, stderrDefault, codeDefault := runCLI(t, tomlInput, "curl", "--index", "0")
		if codeDefault != 0 {
			t.Fatalf("curl default failed: %s", stderrDefault)
		}
		if !strings.Contains(outDefault, "https://example.com/orig") || strings.Contains(outDefault, "mutated") {
			t.Fatalf("expected prerequest skipped by default in curl, got:\n%s", outDefault)
		}

		outSide, stderrSide, codeSide := runCLI(t, tomlInput, "curl", "--index", "0", "--allow-side-effects")
		if codeSide != 0 {
			t.Fatalf("curl --allow-side-effects failed: %s", stderrSide)
		}
		if !strings.Contains(outSide, "https://example.com/mutated") {
			t.Fatalf("expected prerequest applied with --allow-side-effects, got:\n%s", outSide)
		}
	})

	t.Run("curl --shell flag", func(t *testing.T) {
		tomlInput := "[[request]]\nmethod = \"GET\"\nurl = \"https://example.com/a'b\"\n"
		psOut, stderr, code := runCLI(t, tomlInput, "curl", "--index", "0", "--shell", "powershell")
		if code != 0 {
			t.Fatalf("curl --shell powershell failed: %s", stderr)
		}
		if !strings.HasPrefix(psOut, "curl.exe -g ") || !strings.Contains(psOut, "-- 'https://example.com/a''b'") {
			t.Fatalf("unexpected powershell curl output:\n%s", psOut)
		}

		_, errOut, errCode := runCLI(t, tomlInput, "curl", "--index", "0", "--shell", "cmd")
		if errCode != 2 {
			t.Fatalf("expected exit code 2 for unsupported shell, got %d", errCode)
		}
		assertErrorJSON(t, errOut, "CURL_ERROR")
	})

	t.Run("curl generation errors", func(t *testing.T) {
		_, stderr, code := runCLI(t, "[[request]]\nurl = \"https://example.com\"", "curl", "--index", "3")
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "CURL_ERROR")

		_, stderr, code = runCLI(t, "bad = [toml", "curl", "--index", "0")
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		assertErrorJSON(t, stderr, "CURL_ERROR")
	})
}

func TestCLIResponses(t *testing.T) {
	testdataCol := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")

	t.Run("argument errors", func(t *testing.T) {
		cases := []struct {
			args     []string
			wantCode string
		}{
			{[]string{"responses"}, "INVALID_ARGS"},
			{[]string{"responses", "unknown", "--source", testdataCol, "--index", "0"}, "UNKNOWN_COMMAND"},
			{[]string{"responses", "delete", "--name", "foo"}, "UNKNOWN_COMMAND"},
			{[]string{"responses", "list"}, "INVALID_ARGS"},
			{[]string{"responses", "list", "--source", testdataCol}, "INVALID_ARGS"},
			{[]string{"responses", "save", "--source", testdataCol, "--index", "-1"}, "INVALID_ARGS"},
		}
		for _, tc := range cases {
			_, stderr, code := runCLI(t, "", tc.args...)
			if code != 1 {
				t.Fatalf("args %v: exit code = %d, want 1", tc.args, code)
			}
			assertErrorJSON(t, stderr, tc.wantCode)
		}

		// JSON null は INVALID_ARGS として拒否される
		_, stderr, code := runCLI(t, "null", "responses", "save", "--source", testdataCol, "--index", "1", "--name", "NullBody")
		if code != 1 {
			t.Fatalf("null stdin exit code = %d, want 1", code)
		}
		assertErrorJSON(t, stderr, "INVALID_ARGS")
	})

	t.Run("list and save round trip", func(t *testing.T) {
		tmpCol := filepath.Join(t.TempDir(), "col.postman_collection.json")
		srcBytes, err := os.ReadFile(testdataCol)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmpCol, srcBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		// list
		stdout, stderr, code := runCLI(t, "", "responses", "list", "--source", tmpCol, "--id", "req-basics-get")
		if code != 0 {
			t.Fatalf("responses list failed (code=%d): %s", code, stderr)
		}
		var initial []map[string]any
		if err := json.Unmarshal([]byte(stdout), &initial); err != nil {
			t.Fatalf("invalid list JSON: %v\n%s", err, stdout)
		}
		if len(initial) != 1 || initial[0]["name"] != "200 OK Sample" {
			t.Fatalf("unexpected list result: %v", initial)
		}

		// save
		saveStdin := `{"status_code":200,"status_text":"200 OK","proto":"HTTP/1.1","duration_ms":33,"size_bytes":11,"content_type":"application/json","headers":[{"key":"Content-Type","value":"application/json"}],"body":"{\"ok\":true}","is_binary":false,"request":{"method":"GET","url":"https://httpbin.org/get","headers":[]}}`
		saveOut, stderr, code := runCLI(t, saveStdin, "responses", "save", "--source", tmpCol, "--id", "req-basics-get", "--name", "CLI Saved")
		if code != 0 {
			t.Fatalf("responses save failed (code=%d): %s", code, stderr)
		}
		var saved map[string]any
		if err := json.Unmarshal([]byte(saveOut), &saved); err != nil {
			t.Fatalf("invalid save JSON: %v\n%s", err, saveOut)
		}
		if saved["name"] != "CLI Saved" || saved["status_code"] != float64(200) {
			t.Fatalf("unexpected saved payload: %v", saved)
		}

		// list again via index=1 (req-basics-get) -> 2 items
		stdout2, stderr, code := runCLI(t, "", "responses", "list", "--source", tmpCol, "--index", "1")
		if code != 0 {
			t.Fatalf("responses list #2 failed (code=%d): %s", code, stderr)
		}
		var after []map[string]any
		if err := json.Unmarshal([]byte(stdout2), &after); err != nil {
			t.Fatal(err)
		}
		if len(after) != 2 || after[1]["name"] != "CLI Saved" {
			t.Fatalf("expected 2 saved responses after save, got: %v", after)
		}
	})
}
