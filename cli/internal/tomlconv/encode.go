package tomlconv

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// EncodeTOML は Document をフォーマット済み TOML テキストへシリアライズする。
func EncodeTOML(doc *Document) string {
	var b strings.Builder
	needBlank := false

	// [collection]
	hasColMeta := doc.Collection.Name != "" ||
		doc.Collection.Description != "" ||
		doc.Collection.Version != "" ||
		len(doc.Collection.Variables) > 0 ||
		(doc.Collection.Auth != nil && doc.Collection.Auth.Type != "") ||
		hasScripts(doc.Collection.Scripts)

	if hasColMeta {
		b.WriteString("[collection]\n")
		if doc.Collection.Name != "" {
			writeKV(&b, "name", doc.Collection.Name)
		}
		if doc.Collection.Description != "" {
			writeKV(&b, "description", doc.Collection.Description)
		}
		if doc.Collection.Version != "" {
			writeKV(&b, "version", doc.Collection.Version)
		}
		if len(doc.Collection.Variables) > 0 {
			b.WriteString("\n[collection.variables]\n")
			writeKVList(&b, doc.Collection.Variables)
		}
		if doc.Collection.Auth != nil && doc.Collection.Auth.Type != "" {
			b.WriteString("\n[collection.auth]\n")
			writeAuthFields(&b, doc.Collection.Auth)
		}
		writeScriptsSection(&b, "collection.scripts", doc.Collection.Scripts)
		needBlank = true
	}

	// [[folder]]
	for _, f := range doc.Folders {
		if needBlank {
			b.WriteString("\n")
		}
		b.WriteString("[[folder]]\n")
		writeKV(&b, "path", f.Path)
		if f.ID != "" {
			writeKV(&b, "id", f.ID)
		}
		if f.Description != "" {
			writeKV(&b, "description", f.Description)
		}
		if len(f.Variables) > 0 {
			b.WriteString("\n[folder.variables]\n")
			writeKVList(&b, f.Variables)
		}
		if f.Auth != nil && f.Auth.Type != "" {
			b.WriteString("\n[folder.auth]\n")
			writeAuthFields(&b, f.Auth)
		}
		writeScriptsSection(&b, "folder.scripts", f.Scripts)
		needBlank = true
	}

	// [[request]]
	for _, r := range doc.Requests {
		if needBlank {
			b.WriteString("\n")
		}
		b.WriteString("[[request]]\n")
		if r.ID != "" {
			writeKV(&b, "id", r.ID)
		}
		if r.Name != "" {
			writeKV(&b, "name", r.Name)
		}
		if r.Folder != "" {
			writeKV(&b, "folder", r.Folder)
		}
		if r.Description != "" {
			writeKV(&b, "description", r.Description)
		}
		method := r.Method
		if method == "" {
			method = "GET"
		}
		writeKV(&b, "method", method)
		writeKV(&b, "url", r.URL)

		// 簡潔記法のボディ (mode == "raw") は [[request]] 直下に出力
		if r.HasBody && r.Body != nil && r.Body.Mode == "raw" {
			if r.Body.Language != "" {
				writeKV(&b, "body_type", r.Body.Language)
			}
			writeMultilineOrString(&b, "body", r.Body.Raw)
		}

		if len(r.PathVariables) > 0 {
			b.WriteString("\n[request.path_variables]\n")
			writeKVList(&b, r.PathVariables)
		}
		if len(r.Headers) > 0 {
			b.WriteString("\n[request.headers]\n")
			writeKVList(&b, r.Headers)
		}
		if len(r.Query) > 0 {
			b.WriteString("\n[request.query]\n")
			writeKVList(&b, r.Query)
		}
		if r.Auth != nil && r.Auth.Type != "" {
			b.WriteString("\n[request.auth]\n")
			writeAuthFields(&b, r.Auth)
		}
		writeScriptsSection(&b, "request.scripts", r.Scripts)

		// サブテーブル記法のボディ
		if r.HasBody && r.Body != nil && r.Body.Mode != "raw" {
			b.WriteString("\n[request.body]\n")
			writeKV(&b, "mode", r.Body.Mode)
			switch r.Body.Mode {
			case "urlencoded":
				if len(r.Body.URLEncoded) > 0 {
					b.WriteString("\n[request.body.fields]\n")
					writeKVList(&b, r.Body.URLEncoded)
				}
			case "formdata":
				for _, fd := range r.Body.FormData {
					b.WriteString("\n[[request.body.fields]]\n")
					writeKV(&b, "key", fd.Key)
					if fd.File != "" {
						writeKV(&b, "file", fd.File)
					} else {
						writeKV(&b, "value", fd.Value)
					}
					if fd.ContentType != "" {
						writeKV(&b, "content_type", fd.ContentType)
					}
					if fd.Disabled {
						b.WriteString("disabled = true\n")
					}
				}
			case "graphql":
				writeMultilineOrString(&b, "query", r.Body.Query)
				if r.Body.Variables != "" {
					writeMultilineOrString(&b, "variables", r.Body.Variables)
				}
			case "file":
				writeKV(&b, "src", r.Body.Src)
			}
		}

		needBlank = true
	}

	return b.String()
}

func hasScripts(s *Scripts) bool {
	return s != nil && (s.PreRequest != "" || s.Test != "")
}

func writeScriptsSection(b *strings.Builder, section string, s *Scripts) {
	if !hasScripts(s) {
		return
	}
	b.WriteString("\n[" + section + "]\n")
	if s.PreRequest != "" {
		writeMultilineOrString(b, "prerequest", s.PreRequest)
	}
	if s.Test != "" {
		writeMultilineOrString(b, "test", s.Test)
	}
}

func writeAuthFields(b *strings.Builder, a *Auth) {
	writeKV(b, "type", a.Type)
	if len(a.Params) == 0 {
		return
	}
	keys := make([]string, 0, len(a.Params))
	for k := range a.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		writeKV(b, k, a.Params[k])
	}
}

func writeKVList(b *strings.Builder, entries []KVEntry) {
	for _, e := range entries {
		if e.Disabled {
			b.WriteString("# ")
		}
		writeKV(b, e.Key, e.Value)
	}
}

func writeKV(b *strings.Builder, key, val string) {
	b.WriteString(formatTOMLKey(key))
	b.WriteString(" = ")
	b.WriteString(strconv.Quote(val))
	b.WriteString("\n")
}

func writeMultilineOrString(b *strings.Builder, key, val string) {
	if strings.Contains(val, "\n") && !strings.Contains(val, "'''") && !strings.Contains(val, "\r") {
		b.WriteString(formatTOMLKey(key))
		b.WriteString(" = '''\n")
		b.WriteString(val)
		if !strings.HasSuffix(val, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("'''\n")
		return
	}
	writeKV(b, key, val)
}

func formatTOMLKey(k string) string {
	if isBareKey(k) {
		return k
	}
	return strconv.Quote(k)
}

func isBareKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// JoinFolderPath はフォルダ名スライスをエスケープ付き `/` 区切りパスへ結合する。
func JoinFolderPath(parts []string) string {
	escaped := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ReplaceAll(p, `\`, `\\`)
		p = strings.ReplaceAll(p, `/`, `\/`)
		escaped = append(escaped, p)
	}
	return strings.Join(escaped, "/")
}

// SplitFolderPath はエスケープされた `/` 区切りパスをフォルダ名スライスへ分割する。
func SplitFolderPath(path string) []string {
	if path == "" {
		return nil
	}
	var parts []string
	var cur strings.Builder
	escaped := false
	for i := 0; i < len(path); i++ {
		c := path[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '/' {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if escaped {
		cur.WriteByte('\\')
	}
	parts = append(parts, cur.String())
	// 空セグメントを除外
	filtered := parts[:0]
	for _, p := range parts {
		if p != "" {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

func formatPlaceholderID(indices []int) string {
	parts := make([]string, len(indices))
	for i, idx := range indices {
		parts[i] = fmt.Sprintf("%d", idx)
	}
	return "po-item-" + strings.Join(parts, "-")
}
