package savedresp_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/savedresp"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
	"pgregory.net/rapid"
)

type modelSavedResp struct {
	ID         string
	Name       string
	StatusCode int
	Body       string
}

type diskItemModel struct {
	trackID         int
	uniqueName      string
	explicitID      string
	diskTOMLID      string // explicitID または現在の po-item-...
	treePlaceholder string // 木構造位置に対応する po-item-...
	xTag            string
	responses       []modelSavedResp
}

type savedRespLifecycleMachine struct {
	dir     string
	colPath string

	openDoc        *tomlconv.Document
	items          []diskItemModel
	apiFolderAlive bool
	nextTrackID    int
	seq            int
}

func (m *savedRespLifecycleMachine) Init(t *rapid.T) {
	dir, err := os.MkdirTemp("", "savedresp-mbt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})

	m.dir = dir
	m.colPath = filepath.Join(dir, "col.postman_collection.json")

	origJSON := `{
  "info": {
    "name": "SavedResp Lifecycle MBT",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "x_root": "keep",
  "item": [
    {
      "id": "req-a",
      "name": "Alpha [#1]",
      "x_tag": "tag-a",
      "request": { "method": "GET", "url": "https://example.com/a" }
    },
    {
      "name": "API",
      "x_folder": "keep-api",
      "item": [
        {
          "id": "req-b",
          "name": "Beta [#2]",
          "x_tag": "tag-b",
          "request": { "method": "POST", "url": "https://example.com/b" },
          "response": [
            { "id": "seed-resp-1", "name": "Seed OK", "code": 200, "status": "OK", "body": "{\"seed\":true}" }
          ]
        },
        {
          "name": "NoID Req [#3]",
          "x_tag": "tag-noid",
          "request": { "method": "GET", "url": "https://example.com/noid" }
        }
      ]
    }
  ]
}
`
	if err := os.WriteFile(m.colPath, []byte(origJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	tomlText, err := tomlconv.JSONToTOML(m.colPath)
	if err != nil {
		t.Fatalf("initial JSONToTOML failed: %v", err)
	}
	doc, err := tomlconv.ParseTOML(tomlText)
	if err != nil {
		t.Fatalf("initial ParseTOML failed: %v", err)
	}

	m.openDoc = doc
	m.apiFolderAlive = true
	m.nextTrackID = 4
	m.items = []diskItemModel{
		{
			trackID:         1,
			uniqueName:      "Alpha [#1]",
			explicitID:      "req-a",
			diskTOMLID:      "req-a",
			treePlaceholder: "po-item-0",
			xTag:            "tag-a",
		},
		{
			trackID:         2,
			uniqueName:      "Beta [#2]",
			explicitID:      "req-b",
			diskTOMLID:      "req-b",
			treePlaceholder: "po-item-1-0",
			xTag:            "tag-b",
			responses: []modelSavedResp{
				{
					ID:         "seed-resp-1",
					Name:       "Seed OK",
					StatusCode: 200,
					Body:       `{"seed":true}`,
				},
			},
		},
		{
			trackID:         3,
			uniqueName:      "NoID Req [#3]",
			explicitID:      "",
			diskTOMLID:      "po-item-1-1",
			treePlaceholder: "po-item-1-1",
			xTag:            "tag-noid",
		},
	}
}

func (m *savedRespLifecycleMachine) drawSaveInput(t *rapid.T) savedresp.SaveInput {
	m.seq++
	code := rapid.SampledFrom([]int{200, 201, 400, 404, 500}).Draw(t, "statusCode")
	return savedresp.SaveInput{
		Name:        fmt.Sprintf("Saved #%d", m.seq),
		StatusCode:  code,
		StatusText:  fmt.Sprintf("%d Status", code),
		Proto:       "HTTP/1.1",
		DurationMS:  int64(10 + m.seq),
		SizeBytes:   18,
		ContentType: "application/json",
		Headers: []httpexec.KV{
			{Key: "Content-Type", Value: "application/json"},
		},
		Body: fmt.Sprintf(`{"seq":%d}`, m.seq),
		Request: httpexec.RequestSummary{
			Method: "GET",
			URL:    fmt.Sprintf("https://example.com/run/%d", m.seq),
		},
	}
}

func (m *savedRespLifecycleMachine) SaveResponseByID(t *rapid.T) {
	idx := rapid.IntRange(0, len(m.items)-1).Draw(t, "itemIdx")
	target := &m.items[idx]
	input := m.drawSaveInput(t)

	saved, err := savedresp.Save(m.colPath, -1, target.diskTOMLID, input)
	if err != nil {
		t.Fatalf("Save by ID (%q) failed: %v", target.diskTOMLID, err)
	}
	target.responses = append(target.responses, modelSavedResp{
		ID:         saved.ID,
		Name:       saved.Name,
		StatusCode: saved.StatusCode,
		Body:       saved.Body,
	})
}

func (m *savedRespLifecycleMachine) SaveResponseByIndex(t *rapid.T) {
	idx := rapid.IntRange(0, len(m.items)-1).Draw(t, "itemIdx")
	target := &m.items[idx]
	input := m.drawSaveInput(t)

	saved, err := savedresp.Save(m.colPath, idx, "", input)
	if err != nil {
		t.Fatalf("Save by index (%d) failed: %v", idx, err)
	}
	target.responses = append(target.responses, modelSavedResp{
		ID:         saved.ID,
		Name:       saved.Name,
		StatusCode: saved.StatusCode,
		Body:       saved.Body,
	})
}

func (m *savedRespLifecycleMachine) TOMLEditAndWrite(t *rapid.T) {
	m.seq++

	// openDoc のメタデータを追跡する（Name -> oldItem）
	itemByName := make(map[string]diskItemModel, len(m.items))
	for _, it := range m.items {
		itemByName[it.uniqueName] = it
	}

	op := rapid.IntRange(0, 4).Draw(t, "editOp")
	switch op {
	case 0: // 名前・URL・ヘッダ変更
		if len(m.openDoc.Requests) > 0 {
			i := rapid.IntRange(0, len(m.openDoc.Requests)-1).Draw(t, "editIdx")
			oldName := m.openDoc.Requests[i].Name
			it := itemByName[oldName]
			newName := fmt.Sprintf("Edited-%d [#%d]", m.seq, it.trackID)
			delete(itemByName, oldName)
			it.uniqueName = newName
			itemByName[newName] = it

			m.openDoc.Requests[i].Name = newName
			m.openDoc.Requests[i].URL = fmt.Sprintf("https://example.com/edited/%d", m.seq)
			m.openDoc.Requests[i].Headers = []tomlconv.KVEntry{
				{Key: "X-Edit", Value: fmt.Sprintf("%d", m.seq)},
			}
		}
	case 1: // フォルダ移動
		if len(m.openDoc.Requests) > 0 {
			i := rapid.IntRange(0, len(m.openDoc.Requests)-1).Draw(t, "moveIdx")
			dest := rapid.SampledFrom([]string{"", "API", "API/V2", "Other"}).Draw(t, "destFolder")
			m.openDoc.Requests[i].Folder = dest
		}
	case 2: // 並べ替え
		if len(m.openDoc.Requests) >= 2 {
			i := rapid.IntRange(0, len(m.openDoc.Requests)-1).Draw(t, "swapI")
			j := rapid.IntRange(0, len(m.openDoc.Requests)-1).Draw(t, "swapJ")
			m.openDoc.Requests[i], m.openDoc.Requests[j] = m.openDoc.Requests[j], m.openDoc.Requests[i]
		}
	case 3: // 新規リクエスト追加（明示 ID または ID なし）
		tid := m.nextTrackID
		m.nextTrackID++
		explicitID := ""
		if rapid.Bool().Draw(t, "newExplicit") {
			explicitID = fmt.Sprintf("req-new-%d", tid)
		}
		name := fmt.Sprintf("New [#%d]", tid)
		folder := rapid.SampledFrom([]string{"", "API", "API/V2", "Other"}).Draw(t, "newFolder")
		m.openDoc.Requests = append(m.openDoc.Requests, tomlconv.Request{
			ID:     explicitID,
			Name:   name,
			Folder: folder,
			Method: "GET",
			URL:    fmt.Sprintf("https://example.com/new/%d", tid),
		})
		itemByName[name] = diskItemModel{
			trackID:    tid,
			uniqueName: name,
			explicitID: explicitID,
		}
	case 4: // 既存リクエスト削除（最低 1 件残す）
		if len(m.openDoc.Requests) > 1 {
			i := rapid.IntRange(0, len(m.openDoc.Requests)-1).Draw(t, "delIdx")
			delName := m.openDoc.Requests[i].Name
			delete(itemByName, delName)
			m.openDoc.Requests = append(m.openDoc.Requests[:i], m.openDoc.Requests[i+1:]...)
		}
	}

	tomlText := tomlconv.EncodeTOML(m.openDoc)
	mergedBytes, err := tomlconv.TOMLToJSON(tomlText, m.colPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v", err)
	}
	if err := os.WriteFile(m.colPath, mergedBytes, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	reopenedTOML, err := tomlconv.JSONToTOML(m.colPath)
	if err != nil {
		t.Fatalf("JSONToTOML failed: %v", err)
	}
	reopenedDoc, err := tomlconv.ParseTOML(reopenedTOML)
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}

	// ディスク JSON のツリー順を走査して新 po-item-... と responses を同期
	var root map[string]any
	if err := json.Unmarshal(mergedBytes, &root); err != nil {
		t.Fatalf("Unmarshal merged JSON failed: %v", err)
	}
	diskSeq := collectDiskItems(root)
	if len(diskSeq) != len(reopenedDoc.Requests) {
		t.Fatalf("disk item count (%d) != reopened requests (%d)", len(diskSeq), len(reopenedDoc.Requests))
	}

	nextItems := make([]diskItemModel, len(diskSeq))
	for i, di := range diskSeq {
		prev, ok := itemByName[di.name]
		if !ok {
			t.Fatalf("disk item %q missing from model map", di.name)
		}
		if prev.explicitID != "" && di.explicitID != prev.explicitID {
			t.Fatalf("explicitID mismatch for %q: got=%q want=%q", di.name, di.explicitID, prev.explicitID)
		}
		if prev.explicitID == "" && di.explicitID != "" {
			t.Fatalf("ID-less item %q unexpectedly gained id %q", di.name, di.explicitID)
		}
		diskTOMLID := prev.explicitID
		if diskTOMLID == "" {
			diskTOMLID = di.placeholderID
		}
		prev.diskTOMLID = diskTOMLID
		prev.treePlaceholder = di.placeholderID
		nextItems[i] = prev
	}

	m.items = nextItems
	m.openDoc = reopenedDoc
	m.apiFolderAlive = m.apiFolderAlive && (findFolderByName(root["item"], "API") != nil)
}

func (m *savedRespLifecycleMachine) CheckErrorGuards(t *rapid.T) {
	if _, err := savedresp.List(m.colPath, -1, "non-existent-id"); err == nil {
		t.Fatal("expected error for non-existent-id")
	}
	if _, err := savedresp.List(m.colPath, len(m.items), ""); err == nil {
		t.Fatalf("expected error for out-of-range index %d", len(m.items))
	}
	for idx, it := range m.items {
		if it.explicitID != "" {
			if _, err := savedresp.List(m.colPath, idx, it.treePlaceholder); err == nil {
				t.Fatalf("expected error when querying explicit-ID item %q by placeholder %q", it.explicitID, it.treePlaceholder)
			}
			break
		}
	}
}

func (m *savedRespLifecycleMachine) Check(t *rapid.T) {
	info, err := os.Stat(m.colPath)
	if err != nil {
		t.Fatalf("stat colPath failed: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 preserved, got %v", info.Mode().Perm())
	}

	rawBytes, err := os.ReadFile(m.colPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawBytes, &root); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}
	if root["x_root"] != "keep" {
		t.Fatalf("lost x_root: %v", root["x_root"])
	}

	diskItems := collectDiskItems(root)
	if len(diskItems) != len(m.items) {
		t.Fatalf("disk item count mismatch: got=%d want=%d", len(diskItems), len(m.items))
	}
	if m.apiFolderAlive {
		apiFolder := findFolderByName(root["item"], "API")
		if apiFolder == nil {
			t.Fatalf("expected API folder to remain alive on disk")
		}
		if apiFolder["x_folder"] != "keep-api" {
			t.Fatalf("API folder lost x_folder: %v", apiFolder["x_folder"])
		}
	}

	for idx, it := range m.items {
		di := diskItems[idx]
		if di.name != it.uniqueName {
			t.Fatalf("disk item[%d] name mismatch: got=%q want=%q", idx, di.name, it.uniqueName)
		}
		if it.xTag != "" && di.xTag != it.xTag {
			t.Fatalf("disk item[%d] (%q) lost x_tag: got=%q want=%q", idx, it.uniqueName, di.xTag, it.xTag)
		}
		if it.explicitID == "" && di.hasIDKey {
			t.Fatalf("ID-less item %q leaked id key into JSON", it.uniqueName)
		}

		byIdx, err := savedresp.List(m.colPath, idx, "")
		if err != nil {
			t.Fatalf("List(idx=%d) failed: %v", idx, err)
		}
		assertSavedRespSliceEqual(t, fmt.Sprintf("List(idx=%d)", idx), byIdx, it.responses)

		byID, err := savedresp.List(m.colPath, -1, it.diskTOMLID)
		if err != nil {
			t.Fatalf("List(id=%q) failed: %v", it.diskTOMLID, err)
		}
		assertSavedRespSliceEqual(t, fmt.Sprintf("List(id=%q)", it.diskTOMLID), byID, it.responses)
	}
}

type diskLeafInfo struct {
	name          string
	explicitID    string
	hasIDKey      bool
	placeholderID string
	xTag          string
}

func collectDiskItems(root map[string]any) []diskLeafInfo {
	var out []diskLeafInfo
	var walk func([]any, []int)
	walk = func(list []any, indexPath []int) {
		for i, elem := range list {
			im, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			curIdx := append(append([]int(nil), indexPath...), i)
			if sub, isGroup := postman.AsSlice(im["item"]); isGroup {
				walk(sub, curIdx)
				continue
			}
			_, hasIDKey := im["id"]
			out = append(out, diskLeafInfo{
				name:          postman.ExtractString(im["name"]),
				explicitID:    postman.ExtractString(im["id"]),
				hasIDKey:      hasIDKey,
				placeholderID: formatPlaceholder(curIdx),
				xTag:          postman.ExtractString(im["x_tag"]),
			})
		}
	}
	if items, ok := postman.AsSlice(root["item"]); ok {
		walk(items, nil)
	}
	return out
}

func findFolderByName(itemsRaw any, target string) map[string]any {
	items, ok := postman.AsSlice(itemsRaw)
	if !ok {
		return nil
	}
	for _, elem := range items {
		m, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		if sub, isGroup := postman.AsSlice(m["item"]); isGroup {
			if postman.ExtractString(m["name"]) == target {
				return m
			}
			if found := findFolderByName(sub, target); found != nil {
				return found
			}
		}
	}
	return nil
}

func formatPlaceholder(indices []int) string {
	parts := make([]string, len(indices))
	for i, idx := range indices {
		parts[i] = strconv.Itoa(idx)
	}
	return "po-item-" + strings.Join(parts, "-")
}

func assertSavedRespSliceEqual(t *rapid.T, label string, got []savedresp.SavedResponse, want []modelSavedResp) {
	if len(got) != len(want) {
		t.Fatalf("%s response count mismatch: got=%d want=%d", label, len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Name != want[i].Name || got[i].StatusCode != want[i].StatusCode || got[i].Body != want[i].Body {
			t.Fatalf("%s response[%d] mismatch:\ngot:  %+v\nwant: %+v", label, i, got[i], want[i])
		}
	}
}

func TestSavedResponseAndTOMLEditLifecycle_MBT(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &savedRespLifecycleMachine{}
		m.Init(t)
		actions := map[string]func(*rapid.T){
			"SaveResponseByID":    m.SaveResponseByID,
			"SaveResponseByIndex": m.SaveResponseByIndex,
			"TOMLEditAndWrite":    m.TOMLEditAndWrite,
			"CheckErrorGuards":    m.CheckErrorGuards,
		}
		actionNames := []string{
			"SaveResponseByID",
			"SaveResponseByIndex",
			"TOMLEditAndWrite",
			"CheckErrorGuards",
		}
		steps := rapid.IntRange(1, 16).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			act := rapid.SampledFrom(actionNames).Draw(t, fmt.Sprintf("action_%d", i))
			actions[act](t)
			m.Check(t)
		}
	})
}
