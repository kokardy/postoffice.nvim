package savedresp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
)

func TestListFromTestdataAndMatching(t *testing.T) {
	colPath := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")

	// ID による検索 (httpbin の 0 番目リクエスト id="req-basics-get")
	listByID, err := List(colPath, -1, "req-basics-get")
	if err != nil {
		t.Fatalf("List by ID failed: %v", err)
	}
	if len(listByID) != 1 {
		t.Fatalf("expected 1 saved response, got %d", len(listByID))
	}
	r := listByID[0]
	if r.Name != "200 OK Sample" || r.StatusCode != 200 || r.StatusText != "200 OK" {
		t.Fatalf("unexpected saved response metadata: %+v", r)
	}
	if r.ContentType != "application/json" || r.PreviewLanguage != "json" {
		t.Fatalf("unexpected content type / preview language: %+v", r)
	}
	if !strings.Contains(r.Body, `"env": "test"`) {
		t.Fatalf("unexpected body: %q", r.Body)
	}

	// index のみ指定 (itemID="" なら index=1 で取得できる)
	listByIdx, err := List(colPath, 1, "")
	if err != nil {
		t.Fatalf("List by index failed: %v", err)
	}
	if len(listByIdx) != 1 || listByIdx[0].Name != "200 OK Sample" {
		t.Fatalf("unexpected index result: %+v", listByIdx)
	}

	// 明示 ID が異なるアイテムに対して "po-item-1-0" は一致せずエラーになること（誤って index フォールバックしない）
	if _, err := List(colPath, 1, "po-item-1-0"); err == nil {
		t.Fatal("expected mismatch error when item has explicit id rather than placeholder po-item-1-0")
	}

	// 保存済みレスポンスが空のリクエスト (index=0: req-root-anything) では空スライスを返す
	emptyList, err := List(colPath, 0, "")
	if err != nil {
		t.Fatalf("List empty failed: %v", err)
	}
	if len(emptyList) != 0 {
		t.Fatalf("expected empty list, got %d", len(emptyList))
	}
}

func TestSaveNonDestructiveAndOriginalRequestNormalization(t *testing.T) {
	colJSON := `{
  "info": {
    "name": "SavedResp Collection",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "event": [
    { "listen": "test", "script": { "exec": ["console.log('keep')"] } }
  ],
  "item": [
    {
      "name": "Nested",
      "x_folder_meta": "keep-folder",
      "item": [
        {
          "id": "req-first",
          "name": "First",
          "request": { "method": "GET", "url": "https://example.com/1" }
        },
        {
          "name": "NoID Second",
          "x_item_meta": 999,
          "request": { "method": "POST", "url": "https://example.com/2" }
        }
      ]
    }
  ]
}`
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "col.postman_collection.json")
	if err := os.WriteFile(srcPath, []byte(colJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	input := SaveInput{
		Name:        "Created 201",
		StatusCode:  201,
		StatusText:  "201 Created",
		Proto:       "HTTP/1.1",
		DurationMS:  45,
		SizeBytes:   15,
		ContentType: "application/json",
		Headers: []httpexec.KV{
			{Key: "Content-Type", Value: "application/json"},
			{Key: "X-Req-Id", Value: "abc"},
		},
		Body:     `{"id":101}`,
		IsBinary: false,
		Timings: &httpexec.Timings{
			DNSMS:   2,
			TCPMS:   5,
			TLSMS:   10,
			TTFBMS:  25,
			TotalMS: 45,
		},
		Request: httpexec.RequestSummary{
			Method: "POST",
			URL:    "https://example.com/2?verbose=1",
			Headers: []httpexec.KV{
				{Key: "Accept", Value: "application/json"},
			},
			Body: `{"hello":"world"}`,
		},
	}

	// index=1 ("NoID Second") に保存
	saved, err := Save(srcPath, 1, "", input)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if saved.ID == "" || saved.Name != "Created 201" || saved.StatusCode != 201 || saved.StatusText != "201 Created" {
		t.Fatalf("unexpected saved result: %+v", saved)
	}
	if saved.DurationMS != 45 || saved.PreviewLanguage != "json" {
		t.Fatalf("unexpected duration/preview: %+v", saved)
	}
	if saved.Request.Method != "POST" || saved.Request.URL != "https://example.com/2?verbose=1" || saved.Request.Body != `{"hello":"world"}` {
		t.Fatalf("unexpected request summary: %+v", saved.Request)
	}

	// パーミッションが保持されていること
	info, err := os.Stat(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 preserved, got %v", info.Mode().Perm())
	}

	// 非破壊保存の確認 (collection event, folder x_folder_meta, item x_item_meta 等)
	rawBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawBytes, &root); err != nil {
		t.Fatal(err)
	}
	if _, ok := root["event"]; !ok {
		t.Fatal("lost collection event after Save")
	}
	folder := root["item"].([]any)[0].(map[string]any)
	if folder["x_folder_meta"] != "keep-folder" {
		t.Fatalf("lost x_folder_meta: %v", folder)
	}
	item1 := folder["item"].([]any)[1].(map[string]any)
	if item1["x_item_meta"] != float64(999) {
		t.Fatalf("lost x_item_meta: %v", item1)
	}

	// List で再取得しても一致すること
	listed, err := List(srcPath, 1, "")
	if err != nil {
		t.Fatalf("List after Save failed: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != saved.ID || listed[0].Body != `{"id":101}` {
		t.Fatalf("unexpected List after Save: %+v", listed)
	}
	if listed[0].Timings == nil || listed[0].Timings.TTFBMS != 25 {
		t.Fatalf("expected timings preserved, got %+v", listed[0].Timings)
	}

	// 2件目を ID なしリクエストに追記しても既存が残ること
	input.Name = "Second Save"
	if _, err := Save(srcPath, 1, "po-item-0-1", input); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}
	listed2, err := List(srcPath, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed2) != 2 || listed2[0].Name != "Created 201" || listed2[1].Name != "Second Save" {
		t.Fatalf("expected 2 appended responses, got %+v", listed2)
	}
}

func TestListAndSaveErrors(t *testing.T) {
	colPath := filepath.Join("..", "..", "testdata", "httpbin.postman_collection.json")

	if _, err := List(filepath.Join(t.TempDir(), "missing.json"), 0, ""); err == nil {
		t.Fatal("expected error for missing file")
	}
	if _, err := List(colPath, -1, "non-existent-id"); err == nil {
		t.Fatal("expected error for missing id with index=-1")
	}
	if _, err := List(colPath, 999, ""); err == nil {
		t.Fatal("expected error for out of range index")
	}
}

func TestSavedRespPlaceholderDuplicateAndNoFallback(t *testing.T) {
	colJSON := `{
  "info": { "name": "Placeholder Dup", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" },
  "item": [
    {
      "name": "Folder",
      "item": [
        { "id": "dup-id", "name": "First Dup", "request": { "method": "GET", "url": "https://example.com/1" }, "response": [{"name":"R1","code":200,"body":"one"}] },
        { "name": "ID-less Item", "request": { "method": "GET", "url": "https://example.com/2" }, "response": [{"name":"R2","code":200,"body":"two"}] }
      ]
    },
    { "id": "dup-id", "name": "Second Dup", "request": { "method": "GET", "url": "https://example.com/3" }, "response": [{"name":"R3","code":200,"body":"three"}] }
  ]
}`
	path := filepath.Join(t.TempDir(), "col.postman_collection.json")
	if err := os.WriteFile(path, []byte(colJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// IDなしアイテムはプレースホルダ ID "po-item-0-1" で取得でき、index がズレていても誤一致しない
	res, err := List(path, 0, "po-item-0-1")
	if err != nil || len(res) != 1 || res[0].Name != "R2" {
		t.Fatalf("expected po-item-0-1 -> R2, got res=%+v err=%v", res, err)
	}
	// 重複 ID は index により一意に選択される
	dup2, err := List(path, 2, "dup-id")
	if err != nil || len(dup2) != 1 || dup2[0].Name != "R3" {
		t.Fatalf("expected dup-id at index 2 -> R3, got res=%+v err=%v", dup2, err)
	}
	// 不明な ID は index 指定があってもエラーにする
	if _, err := List(path, 1, "does-not-exist"); err == nil {
		t.Fatal("expected error for unknown id without falling back to index")
	}
}

func TestSavedRespUTF8512BoundaryAndMetadata(t *testing.T) {
	colJSON := `{
  "info": { "name": "Meta UTF8", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" },
  "item": [
    { "id": "req-1", "name": "One", "request": { "method": "GET", "url": "https://example.com/q?a=b%26c" } }
  ]
}`
	path := filepath.Join(t.TempDir(), "meta.postman_collection.json")
	if err := os.WriteFile(path, []byte(colJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// 512バイト境界を跨ぐマルチバイト文字 ("あ" は 3 バイト) を含めてもバイナリ誤判定されないこと
	utf8Body := strings.Repeat("a", 511) + "あい" + strings.Repeat("b", 20)
	input := SaveInput{
		Name:        "UTF8 H2",
		StatusCode:  200,
		StatusText:  "200 OK",
		Proto:       "HTTP/2.0",
		ContentType: "application/json",
		Body:        utf8Body,
		Request: httpexec.RequestSummary{
			Method: "GET",
			URL:    "https://example.com/q?a=b%26c&d=1",
		},
	}
	saved, err := Save(path, 0, "req-1", input)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if saved.IsBinary {
		t.Fatalf("expected IsBinary=false across 512-byte UTF-8 boundary")
	}
	if saved.Proto != "HTTP/2.0" {
		t.Fatalf("expected Proto HTTP/2.0, got %q", saved.Proto)
	}
	if saved.Request.URL != "https://example.com/q?a=b%26c&d=1" {
		t.Fatalf("expected url.raw preserved, got %q", saved.Request.URL)
	}

	listed, err := List(path, 0, "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].IsBinary || listed[0].Proto != "HTTP/2.0" || listed[0].Request.URL != "https://example.com/q?a=b%26c&d=1" {
		t.Fatalf("unexpected listed item: %+v", listed)
	}
}

func TestSavedRespSymlinkAndConcurrency(t *testing.T) {
	colJSON := `{
  "info": { "name": "Lock Symlink", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" },
  "item": [
    { "id": "req-1", "name": "One", "request": { "method": "GET", "url": "https://example.com/1" } }
  ]
}`
	dir := t.TempDir()
	realPath := filepath.Join(dir, "real.postman_collection.json")
	linkPath := filepath.Join(dir, "link.postman_collection.json")
	if err := os.WriteFile(realPath, []byte(colJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := Save(linkPath, 0, "req-1", SaveInput{
				Name:       strings.Repeat("R", idx+1),
				StatusCode: 200,
				Body:       "ok",
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Save error: %v", err)
	}

	// シンボリックリンクが通常ファイルに置換されず維持されていること
	linfo, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink to remain intact, got mode %v", linfo.Mode())
	}

	listed, err := List(realPath, 0, "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 8 {
		t.Fatalf("expected all 8 concurrent saves preserved, got %d", len(listed))
	}
}

func TestSaveMasksSensitiveHeadersAndEmitsWarning(t *testing.T) {
	colJSON := `{
  "info": { "name": "SecCol", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" },
  "item": [
    {
      "id": "req-sec",
      "name": "AuthReq",
      "request": { "method": "GET", "url": "https://example.com/auth" }
    }
  ]
}`
	dir := t.TempDir()
	colPath := filepath.Join(dir, "col.postman_collection.json")
	if err := os.WriteFile(colPath, []byte(colJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	saved, err := Save(colPath, 0, "req-sec", SaveInput{
		Name:       "WithSecrets",
		StatusCode: 200,
		StatusText: "200 OK",
		Headers: []httpexec.KV{
			{Key: "Content-Type", Value: "application/json"},
			{Key: "Set-Cookie", Value: "session=super-secret-cookie; HttpOnly"},
			{Key: "X-Auth-Token", Value: "resp-auth-tok"},
			{Key: "x-access-token", Value: "resp-access-tok"},
		},
		Body: `{"ok":true}`,
		Request: httpexec.RequestSummary{
			Method: "GET",
			URL:    "https://example.com/auth",
			Headers: []httpexec.KV{
				{Key: "authorization", Value: "Bearer raw-secret-jwt"},
				{Key: "Proxy-Authorization", Value: "Basic dXNlcjpwYXNz"},
				{Key: "Cookie", Value: "sid=secret-sid"},
				{Key: "X-API-Key", Value: "secret-api-key"},
				{Key: "api-key", Value: "legacy-api-key"},
				{Key: "X-Request-Id", Value: "req-123"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if len(saved.Warnings) == 0 || !strings.Contains(saved.Warnings[0], "Authorization") || !strings.Contains(saved.Warnings[0], "Set-Cookie") || !strings.Contains(saved.Warnings[0], "Api-Key") || !strings.Contains(saved.Warnings[0], "X-Access-Token") {
		t.Fatalf("expected warning mentioning masked sensitive headers, got: %v", saved.Warnings)
	}

	rawBytes, err := os.ReadFile(colPath)
	if err != nil {
		t.Fatal(err)
	}
	rawText := string(rawBytes)
	for _, secret := range []string{"super-secret-cookie", "resp-auth-tok", "resp-access-tok", "raw-secret-jwt", "dXNlcjpwYXNz", "secret-sid", "secret-api-key", "legacy-api-key"} {
		if strings.Contains(rawText, secret) {
			t.Fatalf("sensitive header value %q leaked into saved collection.json:\n%s", secret, rawText)
		}
	}
	if !strings.Contains(rawText, "application/json") || !strings.Contains(rawText, "req-123") {
		t.Fatalf("expected non-sensitive headers preserved in collection.json:\n%s", rawText)
	}

	// すでにマスク済みのヘッダ（各種認証スキーム含む）を再保存した場合はそのまま保持され警告を出さないこと
	digestMasked := `Digest username="alice", realm="r", nonce="n", uri="/", response="********"`
	awsMasked := `AWS4-HMAC-SHA256 Credential=AKIA/20260101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=********`
	oauthMasked := `OAuth oauth_consumer_key="ck", oauth_signature="********"`
	hawkMasked := `Hawk id="dh37fgj492je", ts="1353832234", nonce="j4h3g2", mac="********"`
	egMasked := `EG1-HMAC-SHA256 client_token=ct;access_token=at;timestamp=t;nonce=n;signature=********`

	savedAlreadyMasked, err := Save(colPath, 0, "req-sec", SaveInput{
		Name:       "AlreadyMasked",
		StatusCode: 200,
		Request: httpexec.RequestSummary{
			Method: "GET",
			URL:    "https://example.com/auth",
			Headers: []httpexec.KV{
				{Key: "Authorization", Value: "Bearer ********"},
				{Key: "Authorization", Value: "NTLM ********"},
				{Key: "Authorization", Value: "CustomToken ********"},
				{Key: "Authorization", Value: digestMasked},
				{Key: "Authorization", Value: awsMasked},
				{Key: "Authorization", Value: oauthMasked},
				{Key: "Authorization", Value: hawkMasked},
				{Key: "Authorization", Value: egMasked},
				{Key: "X-API-Key", Value: "********"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Save already-masked failed: %v", err)
	}
	if len(savedAlreadyMasked.Warnings) != 0 {
		t.Fatalf("expected no warning when sensitive headers are already masked, got: %v", savedAlreadyMasked.Warnings)
	}
	for i, wantVal := range []string{"Bearer ********", "NTLM ********", "CustomToken ********", digestMasked, awsMasked, oauthMasked, hawkMasked, egMasked, "********"} {
		if savedAlreadyMasked.Request.Headers[i].Value != wantVal {
			t.Fatalf("header[%d] should remain intact: got %q, want %q", i, savedAlreadyMasked.Request.Headers[i].Value, wantVal)
		}
	}
}

func TestNewUUIDv4FormatAndFailClosed(t *testing.T) {
	// NOTE: パッケージグローバル変数 randRead を差し替えるため t.Parallel() とは併用しないこと
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	u1, err := newUUIDv4()
	if err != nil {
		t.Fatalf("newUUIDv4 1 failed: %v", err)
	}
	u2, err := newUUIDv4()
	if err != nil {
		t.Fatalf("newUUIDv4 2 failed: %v", err)
	}
	if !uuidRe.MatchString(u1) || !uuidRe.MatchString(u2) || u1 == u2 {
		t.Fatalf("unexpected newUUIDv4 outputs: u1=%q u2=%q", u1, u2)
	}

	orig := randRead
	defer func() { randRead = orig }()

	colJSON := `{
  "info": { "name": "RandFailCol", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json" },
  "item": [
    {
      "id": "req-1",
      "name": "Get",
      "request": { "method": "GET", "url": "https://example.com" }
    }
  ]
}
`
	dir := t.TempDir()
	colPath := filepath.Join(dir, "col.postman_collection.json")
	if err := os.WriteFile(colPath, []byte(colJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		fn   func([]byte) (int, error)
	}{
		{
			name: "error",
			fn:   func([]byte) (int, error) { return 0, errors.New("mock entropy failure") },
		},
		{
			name: "short_read",
			fn:   func(b []byte) (int, error) { return len(b) - 1, nil },
		},
	} {
		randRead = tc.fn
		if got, err := newUUIDv4(); err == nil || got != "" {
			t.Fatalf("%s newUUIDv4: expected error, got got=%q err=%v", tc.name, got, err)
		}
		if _, err := Save(colPath, 0, "req-1", SaveInput{Name: "ShouldFail", StatusCode: 200}); err == nil {
			t.Fatalf("%s Save: expected error when randRead fails", tc.name)
		}

		// .lock ファイルや一時ファイルが残存せず collection.json が未変更であること
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if len(entries) != 1 || entries[0].Name() != "col.postman_collection.json" {
			t.Fatalf("%s: unexpected leftover files after failed Save: %+v", tc.name, entries)
		}
		after, readFileErr := os.ReadFile(colPath)
		if readFileErr != nil || string(after) != colJSON {
			t.Fatalf("%s: expected collection.json unchanged after failed Save", tc.name)
		}
	}
}
