package tomlconv_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
	"pgregory.net/rapid"
)

type trackedReqMeta struct {
	trackID          int
	uniqueName       string
	hadExplicitID    bool
	explicitID       string
	xItemExt         string
	xReqExt          string
	seedRespCount    int
	hasDisabledEvent bool
	headerDescs      map[string]string
	queryDescs       map[string]string
}

type deletedReqRecord struct {
	uniqueName string
	explicitID string
	xItemExt   string
}

type lifecycleMachine struct {
	dir     string
	colPath string

	curDoc       *tomlconv.Document
	reqMetas     []trackedReqMeta
	deleted      []deletedReqRecord
	folderExts   map[string]string // folder name/path -> x_folder_ext
	dirty        bool
	seq          int
	nextTrackID  int
	editSeq      int
	slashFolder  string
	explicitCols []string
}

func (m *lifecycleMachine) Init(t *rapid.T) {
	dir, err := os.MkdirTemp("", "tomlconv-mbt-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})

	m.dir = dir
	m.colPath = filepath.Join(dir, "col.postman_collection.json")
	m.slashFolder = tomlconv.JoinFolderPath([]string{"Auth/OAuth"})
	m.explicitCols = []string{
		"",
		"Users",
		"Users/V2",
		m.slashFolder,
		"NewGroup/Sub",
	}

	origJSON := `{
  "info": {
    "_postman_id": "col-uuid-mbt",
    "name": "MBT Collection",
    "schema": "https://schema.getpostman.com/json/collection/v2.0.0/collection.json",
    "x_info_ext": 123
  },
  "x_root_ext": "keep-root",
  "event": [
    {
      "listen": "prerequest",
      "disabled": true,
      "script": { "exec": ["console.log('disabled-col')"] }
    },
    {
      "listen": "custom",
      "script": { "exec": ["console.log('custom-col')"] }
    }
  ],
  "variable": [
    { "key": "base_url", "value": "https://api.example.com" },
    { "key": "col_off", "value": "off", "disabled": true }
  ],
  "item": [
    {
      "id": "fld-users",
      "name": "Users",
      "x_folder_ext": "keep-users",
      "auth": {
        "type": "basic",
        "basic": { "username": "u", "password": "p" }
      },
      "item": [
        {
          "id": "req-1",
          "name": "Get User [#1]",
          "x_item_ext": "ext-req-1",
          "event": [
            {
              "listen": "test",
              "disabled": true,
              "script": { "exec": ["pm.test('off', () => {})"] }
            }
          ],
          "response": [
            { "name": "Seed 200", "code": 200, "body": "ok" }
          ],
          "request": {
            "x_req_ext": "r-ext-1",
            "method": "GET",
            "header": [
              { "key": "Accept", "value": "application/json", "description": "keep-hdr-desc" },
              { "key": "X-Off", "value": "off", "disabled": true }
            ],
            "url": {
              "raw": "https://api.example.com/v1/users/:id?page=1",
              "host": ["https://api.example.com"],
              "path": ["v1", "users", ":id"],
              "query": [
                { "key": "page", "value": "1", "description": "keep-q-desc" }
              ],
              "variable": [
                { "key": "id", "value": "10" }
              ]
            }
          }
        },
        {
          "id": "fld-users-v2",
          "name": "V2",
          "description": "V2 endpoints",
          "x_folder_ext": "keep-v2",
          "item": []
        }
      ]
    },
    {
      "name": "Seed NoID [#2]",
      "x_item_ext": "ext-noid",
      "response": [
        { "name": "Seed NoID 201", "code": 201, "body": "created" }
      ],
      "request": {
        "method": "POST",
        "url": "https://api.example.com/v1/items"
      }
    },
    {
      "id": "fld-auth-oauth",
      "name": "Auth/OAuth",
      "x_folder_ext": "keep-slash",
      "item": [
        {
          "id": "req-2",
          "name": "OAuth Token [#3]",
          "x_item_ext": "ext-req-2",
          "protocolProfileBehavior": {
            "followRedirects": false,
            "xCustomPPB": "keep-ppb"
          },
          "request": {
            "method": "POST",
            "url": "https://api.example.com/oauth/token"
          }
        }
      ]
    }
  ]
}
`
	if err := os.WriteFile(m.colPath, []byte(origJSON), 0o644); err != nil {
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

	m.curDoc = doc
	m.nextTrackID = 4
	m.folderExts = map[string]string{
		"Users":       "keep-users",
		"Users/V2":    "keep-v2",
		m.slashFolder: "keep-slash",
	}
	m.reqMetas = []trackedReqMeta{
		{
			trackID:          1,
			uniqueName:       "Get User [#1]",
			hadExplicitID:    true,
			explicitID:       "req-1",
			xItemExt:         "ext-req-1",
			xReqExt:          "r-ext-1",
			seedRespCount:    1,
			hasDisabledEvent: true,
			headerDescs:      map[string]string{"Accept": "keep-hdr-desc"},
			queryDescs:       map[string]string{"page": "keep-q-desc"},
		},
		{
			trackID:       2,
			uniqueName:    "Seed NoID [#2]",
			hadExplicitID: false,
			xItemExt:      "ext-noid",
			seedRespCount: 1,
		},
		{
			trackID:       3,
			uniqueName:    "OAuth Token [#3]",
			hadExplicitID: true,
			explicitID:    "req-2",
			xItemExt:      "ext-req-2",
		},
	}
}

func (m *lifecycleMachine) EditCollectionMeta(t *rapid.T) {
	m.editSeq++
	m.curDoc.Collection.Name = fmt.Sprintf("MBT Collection %d", m.editSeq)
	if rapid.Bool().Draw(t, "hasDesc") {
		m.curDoc.Collection.Description = fmt.Sprintf("Col desc %d", m.editSeq)
	} else {
		m.curDoc.Collection.Description = ""
	}

	m.curDoc.Collection.Variables = mutateKVList(t, m.curDoc.Collection.Variables, []string{"base_url", "col_off", "col_var_a", "col_var_b"}, m.editSeq)
	m.curDoc.Collection.Auth = drawAuthOrNil(t, false, m.editSeq)
	m.curDoc.Collection.Scripts = drawScriptsOrNil(t, m.editSeq)

	if rapid.Bool().Draw(t, "setColPPB") {
		follow := rapid.Bool().Draw(t, "colFollow")
		maxRedir := rapid.IntRange(0, 5).Draw(t, "colMaxRedir")
		m.curDoc.Collection.ProtocolProfileBehavior = &tomlconv.ProtocolProfileBehavior{
			FollowRedirects: &follow,
			MaxRedirects:    &maxRedir,
			DisabledSystemHeaders: map[string]bool{
				"user-agent": rapid.Bool().Draw(t, "colDisableUA"),
			},
		}
	} else {
		m.curDoc.Collection.ProtocolProfileBehavior = nil
	}
	m.dirty = true
}

func (m *lifecycleMachine) AddRequest(t *rapid.T) {
	id := ""
	hadExplicit := rapid.Bool().Draw(t, "explicitID")
	tid := m.nextTrackID
	m.nextTrackID++
	if hadExplicit {
		id = fmt.Sprintf("req-new-%d", tid)
	}
	name := fmt.Sprintf("New Req [#%d]", tid)
	folder := rapid.SampledFrom(m.explicitCols).Draw(t, "folder")
	method := rapid.SampledFrom([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}).Draw(t, "method")
	url := fmt.Sprintf("https://api.example.com/v1/res-%d", tid)

	m.curDoc.Requests = append(m.curDoc.Requests, tomlconv.Request{
		ID:     id,
		Name:   name,
		Folder: folder,
		Method: method,
		URL:    url,
	})
	m.reqMetas = append(m.reqMetas, trackedReqMeta{
		trackID:       tid,
		uniqueName:    name,
		hadExplicitID: hadExplicit,
		explicitID:    id,
	})
	m.dirty = true
}

func (m *lifecycleMachine) DeleteRequest(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "delIdx")
	meta := m.reqMetas[idx]
	m.deleted = append(m.deleted, deletedReqRecord{
		uniqueName: meta.uniqueName,
		explicitID: meta.explicitID,
		xItemExt:   meta.xItemExt,
	})
	m.curDoc.Requests = append(m.curDoc.Requests[:idx], m.curDoc.Requests[idx+1:]...)
	m.reqMetas = append(m.reqMetas[:idx], m.reqMetas[idx+1:]...)
	m.dirty = true
}

func (m *lifecycleMachine) MoveOrReorderRequest(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	if len(m.curDoc.Requests) >= 2 && rapid.Bool().Draw(t, "swap") {
		i := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "i")
		j := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "j")
		m.curDoc.Requests[i], m.curDoc.Requests[j] = m.curDoc.Requests[j], m.curDoc.Requests[i]
		m.reqMetas[i], m.reqMetas[j] = m.reqMetas[j], m.reqMetas[i]
	} else {
		idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "moveIdx")
		m.curDoc.Requests[idx].Folder = rapid.SampledFrom(m.explicitCols).Draw(t, "destFolder")
	}
	m.dirty = true
}

func (m *lifecycleMachine) EditRequestBasic(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	m.editSeq++
	idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "reqIdx")
	meta := &m.reqMetas[idx]
	req := &m.curDoc.Requests[idx]

	newName := fmt.Sprintf("Edited-%d [#%d]", m.editSeq, meta.trackID)
	req.Name = newName
	meta.uniqueName = newName

	if rapid.Bool().Draw(t, "hasDesc") {
		req.Description = fmt.Sprintf("Req desc %d", m.editSeq)
	} else {
		req.Description = ""
	}
	req.Method = rapid.SampledFrom([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}).Draw(t, "method")
	req.URL = fmt.Sprintf("https://api.example.com/v2/items/:id/op-%d", m.editSeq)
	if rapid.Bool().Draw(t, "hasPathVar") {
		req.PathVariables = []tomlconv.KVEntry{
			{Key: "id", Value: fmt.Sprintf("id-%d", m.editSeq)},
		}
	} else {
		req.PathVariables = nil
	}
	m.dirty = true
}

func (m *lifecycleMachine) EditRequestKVAndToggleDisabled(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	m.editSeq++
	idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "reqIdx")
	req := &m.curDoc.Requests[idx]
	if rapid.Bool().Draw(t, "editHeaders") {
		req.Headers = mutateKVList(t, req.Headers, []string{"Accept", "X-Off", "X-Custom", "X-Trace"}, m.editSeq)
	} else {
		req.Query = mutateKVList(t, req.Query, []string{"page", "filter", "debug"}, m.editSeq)
	}
	m.dirty = true
}

func (m *lifecycleMachine) EditRequestAuthAndScripts(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	m.editSeq++
	idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "reqIdx")
	req := &m.curDoc.Requests[idx]
	req.Auth = drawAuthOrNil(t, true, m.editSeq)
	req.Scripts = drawScriptsOrNil(t, m.editSeq)
	m.dirty = true
}

func (m *lifecycleMachine) EditRequestBody(t *rapid.T) {
	if len(m.curDoc.Requests) == 0 {
		return
	}
	m.editSeq++
	idx := rapid.IntRange(0, len(m.curDoc.Requests)-1).Draw(t, "reqIdx")
	req := &m.curDoc.Requests[idx]
	modeChoice := rapid.IntRange(0, 5).Draw(t, "bodyMode")
	switch modeChoice {
	case 0:
		req.HasBody = false
		req.Body = nil
	case 1:
		rawText := fmt.Sprintf(`{"seq":%d}`, m.editSeq)
		if rapid.Bool().Draw(t, "multilineRaw") {
			rawText = fmt.Sprintf("{\n  \"seq\": %d\n}\n", m.editSeq)
		}
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode:     "raw",
			Language: "json",
			Raw:      rawText,
		}
	case 2:
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode: "urlencoded",
			URLEncoded: []tomlconv.KVEntry{
				{Key: "alpha", Value: fmt.Sprintf("a-%d", m.editSeq)},
				{Key: "beta_off", Value: "b-off", Disabled: true},
			},
		}
	case 3:
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode: "formdata",
			FormData: []tomlconv.FormField{
				{Key: "title", Value: fmt.Sprintf("t-%d", m.editSeq)},
				{Key: "upload", File: "./payload.bin", ContentType: "application/octet-stream"},
				{Key: "skipped", Value: "ignored", Disabled: true},
			},
		}
	case 4:
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode:      "graphql",
			Query:     fmt.Sprintf("query Q%d {\n  ping\n}\n", m.editSeq),
			Variables: fmt.Sprintf(`{"id":%d}`, m.editSeq),
		}
	case 5:
		req.HasBody = true
		req.Body = &tomlconv.Body{
			Mode: "file",
			Src:  fmt.Sprintf("./fixtures/body-%d.bin", m.editSeq),
		}
	}
	m.dirty = true
}

func (m *lifecycleMachine) EditFolderMeta(t *rapid.T) {
	if len(m.curDoc.Folders) == 0 {
		return
	}
	m.editSeq++
	idx := rapid.IntRange(0, len(m.curDoc.Folders)-1).Draw(t, "folderIdx")
	f := &m.curDoc.Folders[idx]
	f.Description = fmt.Sprintf("Folder desc %d", m.editSeq)
	f.Variables = mutateKVList(t, f.Variables, []string{"f_var", "f_off"}, m.editSeq)
	f.Auth = drawAuthOrNil(t, false, m.editSeq)
	f.Scripts = drawScriptsOrNil(t, m.editSeq)
	m.dirty = true
}

func (m *lifecycleMachine) SaveAndReopen(t *rapid.T) {
	tomlText := tomlconv.EncodeTOML(m.curDoc)
	// 自由記述コメントがデータとして誤混入しないことも合わせて検証
	tomlText = strings.Replace(tomlText, "[request.headers]\n", "[request.headers]\n# free note comment\n", 1)

	mergedBytes, err := tomlconv.TOMLToJSON(tomlText, m.colPath)
	if err != nil {
		t.Fatalf("TOMLToJSON failed: %v\nTOML:\n%s", err, tomlText)
	}
	if err := os.WriteFile(m.colPath, mergedBytes, 0o644); err != nil {
		t.Fatalf("WriteFile colPath failed: %v", err)
	}

	reopenedTOML, err := tomlconv.JSONToTOML(m.colPath)
	if err != nil {
		t.Fatalf("JSONToTOML failed: %v", err)
	}
	reopenedDoc, err := tomlconv.ParseTOML(reopenedTOML)
	if err != nil {
		t.Fatalf("ParseTOML(reopened) failed: %v\nTOML:\n%s", err, reopenedTOML)
	}

	// 2周目冪等性チェック: reopenedTOML -> TOMLToJSON -> CollectionRawToDocument -> EncodeTOML
	mergedBytes2, err := tomlconv.TOMLToJSON(reopenedTOML, m.colPath)
	if err != nil {
		t.Fatalf("second TOMLToJSON failed: %v", err)
	}
	var raw2 map[string]any
	if err := json.Unmarshal(mergedBytes2, &raw2); err != nil {
		t.Fatalf("unmarshal second JSON failed: %v", err)
	}
	reopenedTOML2 := tomlconv.EncodeTOML(tomlconv.CollectionRawToDocument(raw2))
	if reopenedTOML2 != reopenedTOML {
		t.Fatalf("second round-trip TOML not idempotent:\n--- first ---\n%s\n--- second ---\n%s", reopenedTOML, reopenedTOML2)
	}

	// ディスク JSON の非破壊性・ID追跡・削除整合性を厳密検証
	var diskRoot map[string]any
	if err := json.Unmarshal(mergedBytes, &diskRoot); err != nil {
		t.Fatalf("unmarshal merged JSON failed: %v", err)
	}
	m.verifyDiskJSON(t, diskRoot)

	// モデル側の追跡メタデータを reopenedDoc の順序へ再同期
	metaByName := make(map[string]trackedReqMeta, len(m.reqMetas))
	for _, rm := range m.reqMetas {
		metaByName[rm.uniqueName] = rm
	}
	if len(reopenedDoc.Requests) != len(m.reqMetas) {
		t.Fatalf("reopened request count mismatch: got=%d want=%d", len(reopenedDoc.Requests), len(m.reqMetas))
	}
	nextMetas := make([]trackedReqMeta, len(reopenedDoc.Requests))
	for i, rr := range reopenedDoc.Requests {
		rm, ok := metaByName[rr.Name]
		if !ok {
			t.Fatalf("reopened request %q missing from model", rr.Name)
		}
		if rm.hadExplicitID && rr.ID != rm.explicitID {
			t.Fatalf("explicit ID mismatch for %q: got=%q want=%q", rr.Name, rr.ID, rm.explicitID)
		}
		if !rm.hadExplicitID && !strings.HasPrefix(rr.ID, "po-item-") {
			t.Fatalf("ID-less request %q expected po-item-* placeholder in reopened TOML, got %q", rr.Name, rr.ID)
		}
		nextMetas[i] = rm
	}
	m.reqMetas = nextMetas
	m.curDoc = reopenedDoc
	m.deleted = nil
	m.dirty = false
}

func (m *lifecycleMachine) verifyDiskJSON(t *rapid.T, root map[string]any) {
	if root["x_root_ext"] != "keep-root" {
		t.Fatalf("lost x_root_ext: %v", root["x_root_ext"])
	}
	info, ok := root["info"].(map[string]any)
	if !ok {
		t.Fatalf("missing info object")
	}
	if info["_postman_id"] != "col-uuid-mbt" || info["x_info_ext"] != float64(123) {
		t.Fatalf("lost info metadata: %v", info)
	}
	if info["schema"] != postman.CollectionV21Schema {
		t.Fatalf("expected schema %q, got %v", postman.CollectionV21Schema, info["schema"])
	}

	colEvents, _ := root["event"].([]any)
	var hasDisabledCol, hasCustomCol bool
	for _, ev := range colEvents {
		em, ok := ev.(map[string]any)
		if !ok {
			continue
		}
		if em["listen"] == "prerequest" && em["disabled"] == true {
			hasDisabledCol = true
		}
		if em["listen"] == "custom" {
			hasCustomCol = true
		}
	}
	if !hasDisabledCol || !hasCustomCol {
		t.Fatalf("lost collection disabled/custom events: %v", colEvents)
	}

	diskItems := make(map[string]map[string]any)
	diskFolders := make(map[string]map[string]any)
	var allNames []string
	var allIDs []string
	var allItemExts []string

	var walk func([]any, []string)
	walk = func(list []any, folderParts []string) {
		for _, elem := range list {
			im, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			if sub, isGroup := im["item"].([]any); isGroup {
				name := postman.ExtractString(im["name"])
				nextParts := append(append([]string(nil), folderParts...), name)
				fPath := tomlconv.JoinFolderPath(nextParts)
				diskFolders[fPath] = im
				walk(sub, nextParts)
				continue
			}
			name := postman.ExtractString(im["name"])
			diskItems[name] = im
			allNames = append(allNames, name)
			if id := postman.ExtractString(im["id"]); id != "" {
				allIDs = append(allIDs, id)
			}
			if ext := postman.ExtractString(im["x_item_ext"]); ext != "" {
				allItemExts = append(allItemExts, ext)
			}
		}
	}
	if rootItems, ok := root["item"].([]any); ok {
		walk(rootItems, nil)
	}

	for fPath, wantExt := range m.folderExts {
		if fm, exists := diskFolders[fPath]; exists {
			if fm["x_folder_ext"] != wantExt {
				t.Fatalf("folder %q lost x_folder_ext: got=%v want=%q", fPath, fm["x_folder_ext"], wantExt)
			}
		}
	}

	if len(diskItems) != len(m.reqMetas) {
		t.Fatalf("disk item count mismatch: got=%d want=%d", len(diskItems), len(m.reqMetas))
	}

	metaReqByName := make(map[string]tomlconv.Request, len(m.curDoc.Requests))
	for _, r := range m.curDoc.Requests {
		metaReqByName[r.Name] = r
	}

	for _, rm := range m.reqMetas {
		im, ok := diskItems[rm.uniqueName]
		if !ok {
			t.Fatalf("surviving item %q missing from disk JSON", rm.uniqueName)
		}
		if rm.xItemExt != "" && im["x_item_ext"] != rm.xItemExt {
			t.Fatalf("item %q x_item_ext mismatch: got=%v want=%q", rm.uniqueName, im["x_item_ext"], rm.xItemExt)
		}
		if rm.hadExplicitID {
			if im["id"] != rm.explicitID {
				t.Fatalf("item %q id mismatch: got=%v want=%q", rm.uniqueName, im["id"], rm.explicitID)
			}
		} else {
			if _, hasID := im["id"]; hasID {
				t.Fatalf("ID-less item %q leaked id into JSON: %v", rm.uniqueName, im["id"])
			}
		}
		resps, _ := im["response"].([]any)
		if len(resps) != rm.seedRespCount {
			t.Fatalf("item %q response count mismatch: got=%d want=%d", rm.uniqueName, len(resps), rm.seedRespCount)
		}
		if rm.hasDisabledEvent {
			evs, _ := im["event"].([]any)
			found := false
			for _, ev := range evs {
				if em, ok := ev.(map[string]any); ok && em["disabled"] == true {
					found = true
				}
			}
			if !found {
				t.Fatalf("item %q lost disabled event: %v", rm.uniqueName, evs)
			}
		}
		reqObj, _ := im["request"].(map[string]any)
		if rm.xReqExt != "" && reqObj["x_req_ext"] != rm.xReqExt {
			t.Fatalf("item %q lost request.x_req_ext: got=%v want=%q", rm.uniqueName, reqObj["x_req_ext"], rm.xReqExt)
		}

		curReq := metaReqByName[rm.uniqueName]
		for hdrKey, wantDesc := range rm.headerDescs {
			stillHas := false
			for _, h := range curReq.Headers {
				if h.Key == hdrKey {
					stillHas = true
					break
				}
			}
			if stillHas {
				hdrs, _ := reqObj["header"].([]any)
				foundDesc := false
				for _, hRaw := range hdrs {
					if hm, ok := hRaw.(map[string]any); ok && hm["key"] == hdrKey && hm["description"] == wantDesc {
						foundDesc = true
					}
				}
				if !foundDesc {
					t.Fatalf("item %q lost header %q description %q: %v", rm.uniqueName, hdrKey, wantDesc, hdrs)
				}
			}
		}
		for qKey, wantDesc := range rm.queryDescs {
			stillHas := false
			for _, q := range curReq.Query {
				if q.Key == qKey {
					stillHas = true
					break
				}
			}
			if stillHas {
				urlObj, _ := reqObj["url"].(map[string]any)
				qs, _ := urlObj["query"].([]any)
				foundDesc := false
				for _, qRaw := range qs {
					if qm, ok := qRaw.(map[string]any); ok && qm["key"] == qKey && qm["description"] == wantDesc {
						foundDesc = true
					}
				}
				if !foundDesc {
					t.Fatalf("item %q lost query %q description %q: %v", rm.uniqueName, qKey, wantDesc, qs)
				}
			}
		}
	}

	for _, del := range m.deleted {
		for _, n := range allNames {
			if n == del.uniqueName {
				t.Fatalf("deleted item %q reappeared on disk", del.uniqueName)
			}
		}
		if del.explicitID != "" {
			for _, id := range allIDs {
				if id == del.explicitID {
					t.Fatalf("deleted item explicitID %q reappeared on disk", del.explicitID)
				}
			}
		}
		if del.xItemExt != "" {
			for _, ext := range allItemExts {
				if ext == del.xItemExt {
					t.Fatalf("deleted item x_item_ext %q reappeared on disk", del.xItemExt)
				}
			}
		}
	}
}

func (m *lifecycleMachine) Check(t *rapid.T) {
	encoded := tomlconv.EncodeTOML(m.curDoc)
	parsed, err := tomlconv.ParseTOML(encoded)
	if err != nil {
		t.Fatalf("EncodeTOML -> ParseTOML failed: %v\nTOML:\n%s", err, encoded)
	}
	if len(parsed.Requests) != len(m.curDoc.Requests) {
		t.Fatalf("request count mismatch after TOML round-trip: got=%d want=%d", len(parsed.Requests), len(m.curDoc.Requests))
	}
	for i := range m.curDoc.Requests {
		want := m.curDoc.Requests[i]
		got := parsed.Requests[i]
		if got.ID != want.ID || got.Name != want.Name || got.Folder != want.Folder || got.Method != want.Method || got.URL != want.URL {
			t.Fatalf("request %d basic mismatch:\ngot:  %+v\nwant: %+v", i, got, want)
		}
		if !equalAuth(got.Auth, want.Auth) {
			t.Fatalf("request %d auth mismatch:\ngot:  %+v\nwant: %+v", i, got.Auth, want.Auth)
		}
		wantMode, gotMode := "", ""
		if want.HasBody && want.Body != nil {
			wantMode = want.Body.Mode
		}
		if got.HasBody && got.Body != nil {
			gotMode = got.Body.Mode
		}
		if gotMode != wantMode {
			t.Fatalf("request %d body mode mismatch: got=%q want=%q", i, gotMode, wantMode)
		}
		if !equalKVSet(got.Headers, want.Headers) {
			t.Fatalf("request %d headers mismatch:\ngot:  %+v\nwant: %+v", i, got.Headers, want.Headers)
		}
		if !equalKVSet(got.Query, want.Query) {
			t.Fatalf("request %d query mismatch:\ngot:  %+v\nwant: %+v", i, got.Query, want.Query)
		}
	}
}

func mutateKVList(t *rapid.T, cur []tomlconv.KVEntry, keyPool []string, seq int) []tomlconv.KVEntry {
	out := append([]tomlconv.KVEntry(nil), cur...)
	op := rapid.IntRange(0, 3).Draw(t, "kvOp")
	targetKey := rapid.SampledFrom(keyPool).Draw(t, "kvKey")

	findIdx := func(k string) int {
		for i, e := range out {
			if e.Key == k {
				return i
			}
		}
		return -1
	}

	switch op {
	case 0: // add or update active
		val := fmt.Sprintf("val-%d", seq)
		if idx := findIdx(targetKey); idx >= 0 {
			out[idx].Value = val
			out[idx].Disabled = false
		} else {
			out = append(out, tomlconv.KVEntry{Key: targetKey, Value: val})
		}
	case 1: // toggle disabled
		if idx := findIdx(targetKey); idx >= 0 {
			out[idx].Disabled = !out[idx].Disabled
		} else {
			out = append(out, tomlconv.KVEntry{Key: targetKey, Value: fmt.Sprintf("off-%d", seq), Disabled: true})
		}
	case 2: // delete
		if idx := findIdx(targetKey); idx >= 0 {
			out = append(out[:idx], out[idx+1:]...)
		}
	case 3: // clear or no-op
		if len(out) > 2 {
			out = out[:1]
		}
	}
	return normalizeActiveFirstKV(out)
}

func normalizeActiveFirstKV(entries []tomlconv.KVEntry) []tomlconv.KVEntry {
	var active []tomlconv.KVEntry
	var disabled []tomlconv.KVEntry
	for _, e := range entries {
		if e.Disabled {
			disabled = append(disabled, e)
		} else {
			active = append(active, e)
		}
	}
	return append(active, disabled...)
}

func drawAuthOrNil(t *rapid.T, allowAdvanced bool, seq int) *tomlconv.Auth {
	choices := []string{"none", "noauth", "bearer", "basic", "apikey"}
	if allowAdvanced {
		choices = append(choices, "awsv4")
	}
	kind := rapid.SampledFrom(choices).Draw(t, "authType")
	switch kind {
	case "none":
		return nil
	case "noauth":
		return &tomlconv.Auth{Type: "noauth"}
	case "bearer":
		return &tomlconv.Auth{
			Type:   "bearer",
			Params: map[string]string{"token": fmt.Sprintf("tok-%d", seq)},
		}
	case "basic":
		return &tomlconv.Auth{
			Type:   "basic",
			Params: map[string]string{"username": "u", "password": fmt.Sprintf("p-%d", seq)},
		}
	case "apikey":
		return &tomlconv.Auth{
			Type:   "apikey",
			Params: map[string]string{"key": "X-API-Key", "value": fmt.Sprintf("k-%d", seq), "in": "header"},
		}
	case "awsv4":
		return &tomlconv.Auth{
			Type:   "awsv4",
			Params: map[string]string{"accessKey": "AKIA", "secretKey": fmt.Sprintf("sk-%d", seq)},
		}
	default:
		return nil
	}
}

func drawScriptsOrNil(t *rapid.T, seq int) *tomlconv.Scripts {
	kind := rapid.IntRange(0, 3).Draw(t, "scriptKind")
	switch kind {
	case 0:
		return nil
	case 1:
		return &tomlconv.Scripts{
			PreRequest: fmt.Sprintf("console.log('pre-%d');", seq),
		}
	case 2:
		return &tomlconv.Scripts{
			Test: fmt.Sprintf("pm.test('ok-%d', function() {\n  pm.expect(true).to.be.true;\n});\n", seq),
		}
	default:
		return &tomlconv.Scripts{
			PreRequest: fmt.Sprintf("pm.variables.set('n', '%d');\n", seq),
			Test:       fmt.Sprintf("console.log('post-%d');", seq),
		}
	}
}

func equalAuth(a, b *tomlconv.Auth) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Type != b.Type {
		return false
	}
	if len(a.Params) == 0 && len(b.Params) == 0 {
		return true
	}
	return reflect.DeepEqual(a.Params, b.Params)
}

func equalKVSet(a, b []tomlconv.KVEntry) bool {
	toMap := func(list []tomlconv.KVEntry) map[string]tomlconv.KVEntry {
		m := make(map[string]tomlconv.KVEntry, len(list))
		for _, e := range list {
			prefix := "1:"
			if e.Disabled {
				prefix = "0:"
			}
			m[prefix+e.Key] = e
		}
		return m
	}
	return reflect.DeepEqual(toMap(a), toMap(b))
}

func TestCollectionEditLifecycle_MBT(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &lifecycleMachine{}
		m.Init(t)
		actions := map[string]func(*rapid.T){
			"EditCollectionMeta":             m.EditCollectionMeta,
			"AddRequest":                     m.AddRequest,
			"DeleteRequest":                  m.DeleteRequest,
			"MoveOrReorderRequest":           m.MoveOrReorderRequest,
			"EditRequestBasic":               m.EditRequestBasic,
			"EditRequestKVAndToggleDisabled": m.EditRequestKVAndToggleDisabled,
			"EditRequestAuthAndScripts":      m.EditRequestAuthAndScripts,
			"EditRequestBody":                m.EditRequestBody,
			"EditFolderMeta":                 m.EditFolderMeta,
			"SaveAndReopen":                  m.SaveAndReopen,
		}
		actionNames := []string{
			"EditCollectionMeta",
			"AddRequest",
			"DeleteRequest",
			"MoveOrReorderRequest",
			"EditRequestBasic",
			"EditRequestKVAndToggleDisabled",
			"EditRequestAuthAndScripts",
			"EditRequestBody",
			"EditFolderMeta",
			"SaveAndReopen",
		}
		steps := rapid.IntRange(1, 20).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			act := rapid.SampledFrom(actionNames).Draw(t, fmt.Sprintf("action_%d", i))
			actions[act](t)
			m.Check(t)
		}
		if m.dirty {
			m.SaveAndReopen(t)
			m.Check(t)
		}
	})
}
