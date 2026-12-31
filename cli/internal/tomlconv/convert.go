package tomlconv

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/postman"
)

const placeholderIDPrefix = "po-item-"

// JSONToTOML は collection.json ファイルを読み込み、TOML 文字列へ変換する。
func JSONToTOML(sourcePath string) (string, error) {
	raw, err := postman.LoadCollectionRaw(sourcePath)
	if err != nil {
		return "", err
	}
	doc := CollectionRawToDocument(raw)
	return EncodeTOML(doc), nil
}

// CollectionRawToDocument は正規化されたコレクションマップを TOML Document へ変換する。
func CollectionRawToDocument(raw map[string]any) *Document {
	doc := &Document{}

	if info, ok := postman.AsMap(raw["info"]); ok {
		doc.Collection.Name = postman.ExtractString(info["name"])
		doc.Collection.Description = postman.ExtractDescription(info["description"])
		doc.Collection.Version = postman.ExtractVersion(info["version"])
	}

	for _, v := range postman.NormalizeVariables(raw["variable"]) {
		doc.Collection.Variables = append(doc.Collection.Variables, KVEntry{
			Key:      v.Key,
			Value:    v.Value,
			Disabled: v.Disabled,
		})
	}
	if a := postman.NormalizeAuth(raw["auth"]); a != nil {
		doc.Collection.Auth = &Auth{Type: a.Type, Params: a.Params}
	}
	doc.Collection.Scripts = scriptsFromEvents(raw["event"])
	doc.Collection.ProtocolProfileBehavior = mapToProtocolProfileBehavior(postman.NormalizeProtocolProfileBehavior(raw["protocolProfileBehavior"]))

	if items, ok := postman.AsSlice(raw["item"]); ok {
		walkCollectionItems(items, nil, nil, doc)
	}

	return doc
}

func walkCollectionItems(items []any, folderParts []string, indexPath []int, doc *Document) {
	for i, elem := range items {
		m, ok := postman.AsMap(elem)
		if !ok {
			continue
		}
		curIdx := append(append([]int(nil), indexPath...), i)

		// item-group (フォルダ) 判定: item プロパティを持つ
		if subItems, isGroup := postman.AsSlice(m["item"]); isGroup {
			name := postman.ExtractString(m["name"])
			if name == "" {
				name = fmt.Sprintf("Folder %d", i+1)
			}
			nextParts := append(append([]string(nil), folderParts...), name)
			folderPath := JoinFolderPath(nextParts)

			fID := postman.ExtractString(m["id"])
			fDesc := postman.ExtractDescription(m["description"])
			fVars := postman.NormalizeVariables(m["variable"])
			fAuth := postman.NormalizeAuth(m["auth"])
			fPPB := mapToProtocolProfileBehavior(postman.NormalizeProtocolProfileBehavior(m["protocolProfileBehavior"]))
			fScripts := scriptsFromEvents(m["event"])

			if fID != "" || fDesc != "" || len(fVars) > 0 || fAuth != nil || fScripts != nil || fPPB != nil {
				folder := Folder{
					Path:                    folderPath,
					ID:                      fID,
					Description:             fDesc,
					Scripts:                 fScripts,
					ProtocolProfileBehavior: fPPB,
				}
				for _, v := range fVars {
					folder.Variables = append(folder.Variables, KVEntry{
						Key:      v.Key,
						Value:    v.Value,
						Disabled: v.Disabled,
					})
				}
				if fAuth != nil {
					folder.Auth = &Auth{Type: fAuth.Type, Params: fAuth.Params}
				}
				doc.Folders = append(doc.Folders, folder)
			}

			walkCollectionItems(subItems, nextParts, curIdx, doc)
			continue
		}

		// item (単一リクエスト)
		req := convertRawItemToRequest(m, folderParts, curIdx)
		doc.Requests = append(doc.Requests, req)
	}
}

func convertRawItemToRequest(itemMap map[string]any, folderParts []string, curIdx []int) Request {
	reqID := postman.ExtractString(itemMap["id"])
	if reqID == "" {
		reqID = formatPlaceholderID(curIdx)
	}

	req := Request{
		ID:                      reqID,
		Name:                    postman.ExtractString(itemMap["name"]),
		Folder:                  JoinFolderPath(folderParts),
		Description:             postman.ExtractDescription(itemMap["description"]),
		Method:                  "GET",
		Scripts:                 scriptsFromEvents(itemMap["event"]),
		ProtocolProfileBehavior: mapToProtocolProfileBehavior(postman.NormalizeProtocolProfileBehavior(itemMap["protocolProfileBehavior"])),
	}

	rawReqVal := itemMap["request"]
	if reqURLStr, ok := rawReqVal.(string); ok {
		normURL := postman.NormalizeURL(reqURLStr)
		req.URL = normURL.BaseURL
		for _, q := range normURL.Query {
			req.Query = append(req.Query, KVEntry{Key: q.Key, Value: q.Value, Disabled: q.Disabled})
		}
		return req
	}

	reqMap, ok := postman.AsMap(rawReqVal)
	if !ok {
		return req
	}
	if req.ProtocolProfileBehavior == nil {
		req.ProtocolProfileBehavior = mapToProtocolProfileBehavior(postman.NormalizeProtocolProfileBehavior(reqMap["protocolProfileBehavior"]))
	}

	if m := postman.ExtractString(reqMap["method"]); m != "" {
		req.Method = strings.ToUpper(m)
	}
	if req.Description == "" {
		req.Description = postman.ExtractDescription(reqMap["description"])
	}

	normURL := postman.NormalizeURL(reqMap["url"])
	req.URL = normURL.BaseURL
	for _, q := range normURL.Query {
		req.Query = append(req.Query, KVEntry{Key: q.Key, Value: q.Value, Disabled: q.Disabled})
	}
	for _, pv := range normURL.PathVar {
		req.PathVariables = append(req.PathVariables, KVEntry{Key: pv.Key, Value: pv.Value, Disabled: pv.Disabled})
	}

	for _, h := range postman.NormalizeHeaders(reqMap["header"]) {
		req.Headers = append(req.Headers, KVEntry{Key: h.Key, Value: h.Value, Disabled: h.Disabled})
	}

	if a := postman.NormalizeAuth(reqMap["auth"]); a != nil {
		req.Auth = &Auth{Type: a.Type, Params: a.Params}
	}

	if nb := postman.NormalizeBody(reqMap["body"]); nb != nil && !nb.Disabled && nb.Mode != "" {
		req.HasBody = true
		body := &Body{
			Mode:      nb.Mode,
			Raw:       nb.Raw,
			Language:  nb.Language,
			Query:     nb.GraphQL.Query,
			Variables: nb.GraphQL.Variables,
			Src:       nb.FileSrc,
		}
		for _, u := range nb.URLEncoded {
			body.URLEncoded = append(body.URLEncoded, KVEntry{Key: u.Key, Value: u.Value, Disabled: u.Disabled})
		}
		for _, fd := range nb.FormData {
			body.FormData = append(body.FormData, FormField{
				Key:         fd.Key,
				Value:       fd.Value,
				File:        fd.Src,
				ContentType: fd.ContentType,
				Disabled:    fd.Disabled,
			})
		}
		req.Body = body
	}

	return req
}

type indexedItem struct {
	raw           map[string]any
	hadExplicitID bool
}

type indexedFolder struct {
	raw map[string]any
}

// ConvertOptions は TOML から Postman Collection JSON への変換オプションを表す。
type ConvertOptions struct {
	SourcePath  string
	DefaultName string
}

// TOMLToJSONWithOptions は TOML テキストをパースし、オプションに従って v2.1.0 JSON を返す。
// opts.SourcePath が空の場合はスタンドアロン新規生成として動作する。
func TOMLToJSONWithOptions(tomlText string, opts ConvertOptions) ([]byte, error) {
	doc, err := ParseTOML(tomlText)
	if err != nil {
		return nil, err
	}
	var baseRaw map[string]any
	if opts.SourcePath != "" {
		baseRaw, err = postman.LoadCollectionRaw(opts.SourcePath)
		if err != nil {
			return nil, err
		}
	}

	merged := MergeDocumentIntoCollectionWithOptions(doc, baseRaw, opts.DefaultName)
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to serialize JSON: %w", err)
	}
	return append(out, '\n'), nil
}

// TOMLToJSON は TOML テキストをパースし、sourcePath の元 collection.json へ非破壊マージした v2.1.0 JSON を返す。
func TOMLToJSON(tomlText string, sourcePath string) ([]byte, error) {
	return TOMLToJSONWithOptions(tomlText, ConvertOptions{SourcePath: sourcePath})
}

// MergeDocumentIntoCollection は TOML Document を元 JSON マップへ非破壊マージする。
func MergeDocumentIntoCollection(doc *Document, baseRaw map[string]any) map[string]any {
	return MergeDocumentIntoCollectionWithOptions(doc, baseRaw, "")
}

// MergeDocumentIntoCollectionWithOptions は TOML Document を元 JSON マップへ非破壊マージする。
// baseRaw が nil の場合は新規コレクションを生成し、_postman_id は付与しない。
func MergeDocumentIntoCollectionWithOptions(doc *Document, baseRaw map[string]any, defaultName string) map[string]any {
	out := postman.DeepCopyMap(baseRaw)
	if out == nil {
		out = map[string]any{}
	}

	// 既存 item / folder の索引構築
	itemsByID := make(map[string]indexedItem)
	foldersByPath := make(map[string]indexedFolder)
	foldersByID := make(map[string]indexedFolder)
	if rawItems, ok := postman.AsSlice(baseRaw["item"]); ok {
		indexExistingTree(rawItems, nil, nil, itemsByID, foldersByPath, foldersByID)
	}

	// info 更新
	info, ok := postman.AsMap(out["info"])
	if !ok {
		info = map[string]any{}
	}
	if doc.Collection.Name != "" {
		info["name"] = doc.Collection.Name
	} else if baseRaw != nil {
		if postman.ExtractString(info["name"]) == "" {
			if defaultName != "" {
				info["name"] = defaultName
			} else {
				info["name"] = ""
			}
		}
	} else {
		if defaultName != "" {
			info["name"] = defaultName
		} else {
			info["name"] = "Untitled Collection"
		}
	}
	info["schema"] = postman.CollectionV21Schema
	updateDescriptionField(info, doc.Collection.Description)
	if doc.Collection.Version != "" {
		info["version"] = doc.Collection.Version
	}
	out["info"] = info

	// collection.variable 更新
	origVars := indexRawEntries(out["variable"])
	if len(doc.Collection.Variables) > 0 {
		out["variable"] = buildMergedVariables(doc.Collection.Variables, origVars)
	} else {
		delete(out, "variable")
	}

	// collection.auth 更新
	if doc.Collection.Auth != nil && doc.Collection.Auth.Type != "" {
		out["auth"] = postman.EncodeAuthV21(&postman.Auth{
			Type:   doc.Collection.Auth.Type,
			Params: doc.Collection.Auth.Params,
		})
	} else {
		delete(out, "auth")
	}

	// collection.protocolProfileBehavior 更新
	if mergedColPPB := postman.MergeProtocolProfileBehavior(out["protocolProfileBehavior"], ppbToPostmanMap(doc.Collection.ProtocolProfileBehavior)); len(mergedColPPB) > 0 {
		out["protocolProfileBehavior"] = mergedColPPB
	} else {
		delete(out, "protocolProfileBehavior")
	}

	// collection.event 更新
	mergeEventField(out, doc.Collection.Scripts)

	// [[folder]] メタデータマップ
	folderMetaByPath := make(map[string]Folder)
	for _, f := range doc.Folders {
		folderMetaByPath[f.Path] = f
	}

	// ツリー再構築
	rootTree := newFolderTreeNode("")
	for _, r := range doc.Requests {
		var orig *indexedItem
		if r.ID != "" {
			if found, ok := itemsByID[r.ID]; ok {
				orig = &found
			}
		}
		itemMap := buildMergedItem(r, orig)
		parts := SplitFolderPath(r.Folder)
		rootTree.insertItem(parts, itemMap)
	}

	// リクエストが空でも [[folder]] で明示されたフォルダがあれば保持する
	for _, f := range doc.Folders {
		parts := SplitFolderPath(f.Path)
		rootTree.ensureFolder(parts)
	}

	out["item"] = rootTree.toPostmanItems(nil, folderMetaByPath, foldersByPath, foldersByID)
	return out
}

func indexExistingTree(items []any, folderParts []string, indexPath []int, itemsByID map[string]indexedItem, foldersByPath map[string]indexedFolder, foldersByID map[string]indexedFolder) {
	for i, elem := range items {
		m, ok := postman.AsMap(elem)
		if !ok {
			continue
		}
		curIdx := append(append([]int(nil), indexPath...), i)

		if subItems, isGroup := postman.AsSlice(m["item"]); isGroup {
			name := postman.ExtractString(m["name"])
			if name == "" {
				name = fmt.Sprintf("Folder %d", i+1)
			}
			nextParts := append(append([]string(nil), folderParts...), name)
			fPath := JoinFolderPath(nextParts)
			foldersByPath[fPath] = indexedFolder{raw: m}
			if fID := postman.ExtractString(m["id"]); fID != "" {
				foldersByID[fID] = indexedFolder{raw: m}
			}
			indexExistingTree(subItems, nextParts, curIdx, itemsByID, foldersByPath, foldersByID)
			continue
		}

		explicitID := postman.ExtractString(m["id"])
		if explicitID != "" {
			itemsByID[explicitID] = indexedItem{raw: m, hadExplicitID: true}
		} else {
			phID := formatPlaceholderID(curIdx)
			itemsByID[phID] = indexedItem{raw: m, hadExplicitID: false}
		}
	}
}

func buildMergedItem(r Request, orig *indexedItem) map[string]any {
	var itemMap map[string]any
	if orig != nil {
		itemMap = postman.DeepCopyMap(orig.raw)
	} else {
		itemMap = map[string]any{}
	}

	// id の維持ルール: 元から明示 id がある場合や仮 ID 以外が指定された場合は保持
	if r.ID != "" {
		if (orig != nil && orig.hadExplicitID) || !strings.HasPrefix(r.ID, placeholderIDPrefix) {
			itemMap["id"] = r.ID
		} else {
			delete(itemMap, "id")
		}
	} else {
		delete(itemMap, "id")
	}

	itemMap["name"] = r.Name
	updateDescriptionField(itemMap, r.Description)
	mergeEventField(itemMap, r.Scripts)

	// request オブジェクトの取得と更新
	var reqMap map[string]any
	if existingReq, ok := postman.AsMap(itemMap["request"]); ok {
		reqMap = existingReq
	} else {
		reqMap = map[string]any{}
	}

	method := r.Method
	if method == "" {
		method = "GET"
	}
	reqMap["method"] = method

	// URL の構築（元の query / path_variables の description 等を保持）
	var origQueriesRaw map[string]map[string]any
	var origPathVarsRaw map[string]map[string]any
	if oldURLMap, ok := postman.AsMap(reqMap["url"]); ok {
		origQueriesRaw = indexRawEntries(oldURLMap["query"])
		origPathVarsRaw = indexRawEntries(oldURLMap["variable"])
	}
	queries := make([]postman.QueryEntry, 0, len(r.Query))
	for _, q := range r.Query {
		queries = append(queries, postman.QueryEntry{
			Key:      q.Key,
			Value:    q.Value,
			Disabled: q.Disabled,
			Raw:      origQueriesRaw[q.Key],
		})
	}
	pathVars := make([]postman.VariableEntry, 0, len(r.PathVariables))
	for _, pv := range r.PathVariables {
		pathVars = append(pathVars, postman.VariableEntry{
			Key:   pv.Key,
			Value: pv.Value,
			Raw:   origPathVarsRaw[pv.Key],
		})
	}
	reqMap["url"] = postman.BuildPostmanURLObject(r.URL, queries, pathVars)

	// header 更新
	origHeadersRaw := indexHeaderRawEntries(reqMap["header"])
	if len(r.Headers) > 0 {
		hArr := make([]any, 0, len(r.Headers))
		for _, h := range r.Headers {
			hm := postman.DeepCopyMap(origHeadersRaw[h.Key])
			if hm == nil {
				hm = map[string]any{}
			}
			hm["key"] = h.Key
			hm["value"] = h.Value
			if h.Disabled {
				hm["disabled"] = true
			} else {
				delete(hm, "disabled")
			}
			hArr = append(hArr, hm)
		}
		reqMap["header"] = hArr
	} else {
		reqMap["header"] = []any{}
	}

	// auth 更新
	if r.Auth != nil && r.Auth.Type != "" {
		reqMap["auth"] = postman.EncodeAuthV21(&postman.Auth{
			Type:   r.Auth.Type,
			Params: r.Auth.Params,
		})
	} else {
		delete(reqMap, "auth")
	}

	// body 更新
	if r.HasBody && r.Body != nil {
		reqMap["body"] = buildPostmanBody(r.Body)
	} else {
		delete(reqMap, "body")
	}

	origItemPPB := itemMap["protocolProfileBehavior"]
	if origItemPPB == nil {
		origItemPPB = reqMap["protocolProfileBehavior"]
	}
	delete(reqMap, "protocolProfileBehavior")

	itemMap["request"] = reqMap

	if mergedItemPPB := postman.MergeProtocolProfileBehavior(origItemPPB, ppbToPostmanMap(r.ProtocolProfileBehavior)); len(mergedItemPPB) > 0 {
		itemMap["protocolProfileBehavior"] = mergedItemPPB
	} else {
		delete(itemMap, "protocolProfileBehavior")
	}
	return itemMap
}

func buildPostmanBody(b *Body) map[string]any {
	out := map[string]any{
		"mode": b.Mode,
	}
	switch b.Mode {
	case "raw":
		out["raw"] = b.Raw
		if b.Language != "" {
			out["options"] = map[string]any{
				"raw": map[string]any{
					"language": b.Language,
				},
			}
		}
	case "urlencoded":
		arr := make([]any, 0, len(b.URLEncoded))
		for _, u := range b.URLEncoded {
			um := map[string]any{
				"key":   u.Key,
				"value": u.Value,
				"type":  "text",
			}
			if u.Disabled {
				um["disabled"] = true
			}
			arr = append(arr, um)
		}
		out["urlencoded"] = arr
	case "formdata":
		arr := make([]any, 0, len(b.FormData))
		for _, fd := range b.FormData {
			fm := map[string]any{
				"key": fd.Key,
			}
			if fd.File != "" {
				fm["type"] = "file"
				fm["src"] = fd.File
			} else {
				fm["type"] = "text"
				fm["value"] = fd.Value
			}
			if fd.ContentType != "" {
				fm["contentType"] = fd.ContentType
			}
			if fd.Disabled {
				fm["disabled"] = true
			}
			arr = append(arr, fm)
		}
		out["formdata"] = arr
	case "graphql":
		out["graphql"] = map[string]any{
			"query":     b.Query,
			"variables": b.Variables,
		}
	case "file":
		out["file"] = map[string]any{
			"src": b.Src,
		}
	}
	return out
}

func scriptsFromEvents(v any) *Scripts {
	pre, test := postman.NormalizeEvents(v)
	if pre == "" && test == "" {
		return nil
	}
	return &Scripts{
		PreRequest: pre,
		Test:       test,
	}
}

func mergeEventField(obj map[string]any, s *Scripts) {
	var pre, test string
	if s != nil {
		pre = s.PreRequest
		test = s.Test
	}
	if pre == "" && test == "" {
		if _, hasOrig := obj["event"]; !hasOrig {
			return
		}
	}
	merged := postman.MergeEvents(obj["event"], pre, test)
	if len(merged) > 0 {
		obj["event"] = merged
	} else {
		delete(obj, "event")
	}
}

func updateDescriptionField(obj map[string]any, desc string) {
	if desc == "" {
		delete(obj, "description")
		return
	}
	if oldDesc, ok := postman.AsMap(obj["description"]); ok {
		oldDesc["content"] = desc
		obj["description"] = oldDesc
		return
	}
	obj["description"] = desc
}

func indexRawEntries(v any) map[string]map[string]any {
	res := make(map[string]map[string]any)
	arr, ok := postman.AsSlice(v)
	if !ok {
		return res
	}
	for _, elem := range arr {
		m, ok := postman.AsMap(elem)
		if !ok {
			continue
		}
		k := postman.ExtractString(m["key"])
		if k != "" {
			if _, exists := res[k]; !exists {
				res[k] = m
			}
		}
	}
	return res
}

func indexHeaderRawEntries(v any) map[string]map[string]any {
	res := make(map[string]map[string]any)
	for _, h := range postman.NormalizeHeaders(v) {
		if h.Raw != nil {
			if _, exists := res[h.Key]; !exists {
				res[h.Key] = h.Raw
			}
		}
	}
	return res
}

func buildMergedVariables(entries []KVEntry, orig map[string]map[string]any) []any {
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		vm := postman.DeepCopyMap(orig[e.Key])
		if vm == nil {
			vm = map[string]any{}
		}
		vm["key"] = e.Key
		vm["value"] = e.Value
		if e.Disabled {
			vm["disabled"] = true
		} else {
			delete(vm, "disabled")
		}
		out = append(out, vm)
	}
	return out
}

func ppbToPostmanMap(ppb *ProtocolProfileBehavior) map[string]any {
	if isEmptyPPB(ppb) {
		return nil
	}
	out := make(map[string]any)
	for k, v := range ppb.Extra {
		out[k] = postman.DeepCopyValue(v)
	}
	if ppb.FollowRedirects != nil {
		out["followRedirects"] = *ppb.FollowRedirects
	}
	if ppb.MaxRedirects != nil {
		out["maxRedirects"] = *ppb.MaxRedirects
	}
	if ppb.FollowOriginalHttpMethod != nil {
		out["followOriginalHttpMethod"] = *ppb.FollowOriginalHttpMethod
	}
	if ppb.FollowAuthorizationHeader != nil {
		out["followAuthorizationHeader"] = *ppb.FollowAuthorizationHeader
	}
	if ppb.DisableBodyPruning != nil {
		out["disableBodyPruning"] = *ppb.DisableBodyPruning
	}
	if ppb.StrictSSL != nil {
		out["strictSSL"] = *ppb.StrictSSL
	}
	if len(ppb.DisabledSystemHeaders) > 0 {
		dsh := make(map[string]any, len(ppb.DisabledSystemHeaders))
		for k, v := range ppb.DisabledSystemHeaders {
			dsh[k] = v
		}
		out["disabledSystemHeaders"] = dsh
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// folderTreeNode は [[request]] と [[folder]] から item-group 階層を再構築するための中間ツリー。
type folderTreeNode struct {
	name     string
	items    []any // 子要素 (item または構築前の子フォルダ位置プレースホルダ)
	children map[string]*folderTreeNode
	order    []string
	entries  []treeEntry
}

type treeEntry struct {
	isFolder   bool
	folderName string
	item       map[string]any
}

func newFolderTreeNode(name string) *folderTreeNode {
	return &folderTreeNode{
		name:     name,
		children: make(map[string]*folderTreeNode),
	}
}

func (n *folderTreeNode) getOrCreateChild(name string) *folderTreeNode {
	if child, ok := n.children[name]; ok {
		return child
	}
	child := newFolderTreeNode(name)
	n.children[name] = child
	n.order = append(n.order, name)
	n.entries = append(n.entries, treeEntry{isFolder: true, folderName: name})
	return child
}

func (n *folderTreeNode) insertItem(folderParts []string, item map[string]any) {
	if len(folderParts) == 0 {
		n.entries = append(n.entries, treeEntry{isFolder: false, item: item})
		return
	}
	child := n.getOrCreateChild(folderParts[0])
	child.insertItem(folderParts[1:], item)
}

func (n *folderTreeNode) ensureFolder(folderParts []string) {
	if len(folderParts) == 0 {
		return
	}
	child := n.getOrCreateChild(folderParts[0])
	child.ensureFolder(folderParts[1:])
}

func (n *folderTreeNode) toPostmanItems(prefixParts []string, metaByPath map[string]Folder, origByPath map[string]indexedFolder, origByID map[string]indexedFolder) []any {
	out := make([]any, 0, len(n.entries))
	for _, ent := range n.entries {
		if !ent.isFolder {
			out = append(out, ent.item)
			continue
		}
		child := n.children[ent.folderName]
		nextParts := append(append([]string(nil), prefixParts...), ent.folderName)
		fPath := JoinFolderPath(nextParts)

		var fm *Folder
		if found, ok := metaByPath[fPath]; ok {
			cp := found
			fm = &cp
		}

		var origMap map[string]any
		if fm != nil && fm.ID != "" {
			if found, ok := origByID[fm.ID]; ok {
				origMap = postman.DeepCopyMap(found.raw)
			}
		}
		if origMap == nil {
			if found, ok := origByPath[fPath]; ok {
				origMap = postman.DeepCopyMap(found.raw)
			}
		}
		if origMap == nil {
			origMap = map[string]any{}
		}

		origMap["name"] = ent.folderName
		if fm != nil {
			if fm.ID != "" {
				origMap["id"] = fm.ID
			}
			updateDescriptionField(origMap, fm.Description)

			origVars := indexRawEntries(origMap["variable"])
			if len(fm.Variables) > 0 {
				origMap["variable"] = buildMergedVariables(fm.Variables, origVars)
			} else {
				delete(origMap, "variable")
			}

			if fm.Auth != nil && fm.Auth.Type != "" {
				origMap["auth"] = postman.EncodeAuthV21(&postman.Auth{
					Type:   fm.Auth.Type,
					Params: fm.Auth.Params,
				})
			} else {
				delete(origMap, "auth")
			}

			mergeEventField(origMap, fm.Scripts)
		}

		var fPPB *ProtocolProfileBehavior
		if fm != nil {
			fPPB = fm.ProtocolProfileBehavior
		}
		if mergedFolderPPB := postman.MergeProtocolProfileBehavior(origMap["protocolProfileBehavior"], ppbToPostmanMap(fPPB)); len(mergedFolderPPB) > 0 {
			origMap["protocolProfileBehavior"] = mergedFolderPPB
		} else {
			delete(origMap, "protocolProfileBehavior")
		}

		origMap["item"] = child.toPostmanItems(nextParts, metaByPath, origByPath, origByID)
		out = append(out, origMap)
	}
	return out
}
