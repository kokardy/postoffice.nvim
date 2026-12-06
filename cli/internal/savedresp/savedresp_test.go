package savedresp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
)

func TestListFromTestdataAndMatching(t *testing.T) {
	colPath := filepath.Join("..", "..", "..", "testdata", "httpbin.postman_collection.json")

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

	// index フォールバック (仮 ID "po-item-1-0" の場合でも index=1 で取得できる)
	listByIdx, err := List(colPath, 1, "po-item-1-0")
	if err != nil {
		t.Fatalf("List by index fallback failed: %v", err)
	}
	if len(listByIdx) != 1 || listByIdx[0].Name != "200 OK Sample" {
		t.Fatalf("unexpected index fallback result: %+v", listByIdx)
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
	if info.Mode().Perm() != 0o600 {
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
	colPath := filepath.Join("..", "..", "..", "testdata", "httpbin.postman_collection.json")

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
